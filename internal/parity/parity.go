// Package parity implements the Unraid-style block parity engine:
// XOR of all data disks yields the parity disk, enabling single-disk
// failure recovery and on-the-fly reconstruction.
package parity

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// ChunkSize is the XOR granularity (1 MiB).
const ChunkSize = 1 << 20

// Device wraps an open block device for parity work.
type Device struct {
	Path string
	fh   *os.File
	size int64
}

// Open opens a block device read-write (parity) or read-only (data).
func Open(path string, rw bool) (*Device, error) {
	flag := os.O_RDONLY
	if rw {
		flag = os.O_RDWR
	}
	fh, err := os.OpenFile(path, flag, 0)
	if err != nil {
		return nil, err
	}
	size, err := blockSize(fh)
	if err != nil {
		fh.Close()
		return nil, err
	}
	return &Device{Path: path, fh: fh, size: size}, nil
}

// blockSize returns the block device size via BLKGETSIZE64, falling back
// to stat (some kernels report 0 for block device nodes).
const blkgetsize64 = 0x80081272 // ioctl _IOR(0x12, 114, u64)

func blockSize(fh *os.File) (int64, error) {
	var n uint64
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fh.Fd(), blkgetsize64, uintptr(unsafe.Pointer(&n)))
	if errno == 0 && n > 0 {
		return int64(n), nil
	}
	st, err := fh.Stat()
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// Close releases the device.
func (d *Device) Close() error { return d.fh.Close() }

// Size returns the device size in bytes.
func (d *Device) Size() int64 { return d.size }

// ReadAt reads len(buf) at offset.
func (d *Device) ReadAt(buf []byte, off int64) (int, error) { return d.fh.ReadAt(buf, off) }

// WriteAt writes len(buf) at offset.
func (d *Device) WriteAt(buf []byte, off int64) (int, error) { return d.fh.WriteAt(buf, off) }

// Result of a parity pass.
type Result struct {
	Blocks     int64
	Mismatches int64
	Bytes      int64
}

// Check XORs all data devices against the parity device and counts
// mismatched blocks without writing. progress receives bytes done.
func Check(parity *Device, data []*Device, progress func(done, total int64)) (*Result, error) {
	return pass(parity, data, false, progress)
}

// Sync XORs all data devices and writes the result to parity, repairing
// any mismatched blocks.
func Sync(parity *Device, data []*Device, progress func(done, total int64)) (*Result, error) {
	return pass(parity, data, true, progress)
}

func pass(parity *Device, data []*Device, write bool, progress func(done, total int64)) (*Result, error) {
	if parity == nil {
		return nil, fmt.Errorf("no parity device")
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("no data devices")
	}
	size := parity.Size()
	for _, d := range data {
		if d.Size() > size {
			size = d.Size()
		}
	}
	res := &Result{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var done atomic.Int64

	// Parallel XOR across chunks: one worker per core, capped at 4.
	workers := runtime.NumCPU()
	if workers > 4 {
		workers = 4
	}
	if workers < 1 {
		workers = 1
	}
	chunks := (size + ChunkSize - 1) / ChunkSize
	chunkCh := make(chan int64, workers*2)
	doneCh := make(chan struct{})
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([][]byte, len(data))
			for i := range local {
				local[i] = make([]byte, ChunkSize)
			}
			lpb := make([]byte, ChunkSize)
			for off := range chunkCh {
				xor := make([]byte, ChunkSize)
				for i, d := range data {
					n, err := d.ReadAt(local[i], off)
					if err != nil && err != io.EOF {
						continue
					}
					for j := 0; j < n; j++ {
						xor[j] ^= local[i][j]
					}
				}
				// Compare against current parity.
				pn, _ := parity.ReadAt(lpb, off)
				diff := pn != ChunkSize
				for j := 0; j < pn; j++ {
					if lpb[j] != xor[j] {
						diff = true
						break
					}
				}
				mu.Lock()
				if diff {
					res.Mismatches++
				}
				res.Blocks++
				mu.Unlock()
				if write && diff {
					parity.WriteAt(xor, off)
				}
				done.Add(ChunkSize)
				if progress != nil {
					progress(done.Load(), size)
				}
			}
		}()
	}
	go func() {
		for c := int64(0); c < chunks; c++ {
			chunkCh <- c * ChunkSize
		}
		close(chunkCh)
		wg.Wait()
		close(doneCh)
	}()
	<-doneCh
	res.Bytes = chunks * ChunkSize
	return res, nil
}

// Reconstruct XORs every device in data (the surviving array members,
// including the parity disk when rebuilding a data disk) and writes the
// result to the write device. Rebuilding disk N therefore passes
// write = disk N and data = all other disks + parity, which recovers the
// original contents of N (Unraid's rebuild algorithm).
func Reconstruct(write *Device, data []*Device, progress func(done, total int64)) (*Result, error) {
	if write == nil {
		return nil, fmt.Errorf("no write device")
	}
	size := write.Size()
	for _, d := range data {
		if d.Size() > size {
			size = d.Size()
		}
	}
	res := &Result{}
	chunks := (size + ChunkSize - 1) / ChunkSize
	for c := int64(0); c < chunks; c++ {
		off := c * ChunkSize
		xor := make([]byte, ChunkSize)
		n := int64(ChunkSize)
		if off+n > size {
			n = size - off
		}
		buf := make([]byte, n)
		for _, d := range data {
			if int64(off) >= d.Size() {
				continue
			}
			rn, err := d.ReadAt(buf, off)
			if err != nil && err != io.EOF {
				continue
			}
			for j := 0; j < rn; j++ {
				xor[j] ^= buf[j]
			}
		}
		if _, err := write.WriteAt(xor, off); err != nil {
			return res, err
		}
		res.Blocks++
		if progress != nil {
			progress((c+1)*ChunkSize, size)
		}
	}
	return res, nil
}