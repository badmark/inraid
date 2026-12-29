package array

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"inraid/internal/parity"
)

// OpType identifies a long-running array operation.
type OpType string

const (
	OpParityCheck OpType = "check"    // verify parity, report mismatches
	OpParitySync  OpType = "sync"     // verify + repair parity
	OpRebuild     OpType = "rebuild"  // rebuild a disk from another
	OpClear       OpType = "clear"    // clear a disk's parity slot
)

// OpState is the operation lifecycle state.
type OpState string

const (
	OpRunning  OpState = "RUNNING"
	OpPaused   OpState = "PAUSED"
	OpDone     OpState = "DONE"
	OpFailed   OpState = "FAILED"
	OpCanceled OpState = "CANCELED"
)

// Operation is a running or finished array operation.
type Operation struct {
	Type      OpType  `json:"type"`
	State     OpState `json:"state"`
	Slot      int     `json:"slot"`      // target disk for rebuild/clear
	Progress  float64 `json:"progress"`  // 0..100
	SpeedMBs  float64 `json:"speedMBs"`  // MB/s
	Mismatches int64  `json:"mismatches"`
	Started   int64   `json:"started"`   // unix ts
	Elapsed   int64   `json:"elapsed"`   // seconds
	Error     string  `json:"error,omitempty"`

	mu       sync.Mutex
	cancel   chan struct{}
	paused   chan struct{}
}

// Progress reports cumulative progress.
func (o *Operation) setProgress(p float64) {
	o.mu.Lock()
	o.Progress = p
	o.Elapsed = time.Now().Unix() - o.Started
	o.mu.Unlock()
}

// Array operations engine. Only one operation runs at a time.
type opEngine struct {
	mu  sync.Mutex
	cur *Operation
}

// StartOperation launches a parity check, sync, or rebuild.
func (a *Array) StartOperation(kind OpType, slot int) error {
	a.op.mu.Lock()
	if a.op.cur != nil && a.op.cur.State == OpRunning {
		a.op.mu.Unlock()
		return fmt.Errorf("operation already running: %s", a.op.cur.Type)
	}
	op := &Operation{
		Type:    kind,
		State:   OpRunning,
		Slot:    slot,
		Started: time.Now().Unix(),
		cancel:  make(chan struct{}),
		paused:  make(chan struct{}, 1),
	}
	a.op.cur = op
	a.op.mu.Unlock()

	go a.runOperation(op)
	return nil
}

// CurrentOperation returns the active/last operation.
func (a *Array) CurrentOperation() *Operation {
	a.op.mu.Lock()
	defer a.op.mu.Unlock()
	return a.op.cur
}

// CancelOperation stops the running operation.
func (a *Array) CancelOperation() {
	a.op.mu.Lock()
	cur := a.op.cur
	a.op.mu.Unlock()
	if cur != nil && cur.State == OpRunning {
		close(cur.cancel)
	}
}

func (a *Array) runOperation(op *Operation) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok && e == errCancel {
				op.mu.Lock()
				op.State = OpCanceled
				op.mu.Unlock()
			}
		}
	}()
	a.RefreshStats()
	var err error
	switch op.Type {
	case OpParityCheck, OpParitySync:
		err = a.runParityPass(op)
	case OpRebuild:
		err = a.runRebuild(op)
	case OpClear:
		err = a.runClear(op)
	default:
		err = fmt.Errorf("unknown operation %q", op.Type)
	}
	op.mu.Lock()
	if err != nil {
		if op.State == OpCanceled {
			op.State = OpCanceled
		} else {
			op.State = OpFailed
			op.Error = err.Error()
		}
	} else {
		op.State = OpDone
		op.Progress = 100
	}
	op.mu.Unlock()
	if op.Type == OpParitySync && op.State == OpDone {
		a.ParityLastSync()
	}
}

func (a *Array) runParityPass(op *Operation) error {
	a.mu.RLock()
	var dataDev []*parity.Device
	var par *parity.Device
	pd := a.disks[0]
	if pd == nil || pd.Device == "" {
		a.mu.RUnlock()
		return fmt.Errorf("no parity disk assigned")
	}
	par, err := parity.Open(pd.Device, op.Type == OpParitySync)
	a.mu.RUnlock()
	if err != nil {
		return err
	}
	defer par.Close()

	for slot := 1; slot <= MaxDisks; slot++ {
		a.mu.RLock()
		d := a.disks[slot]
		a.mu.RUnlock()
		if d == nil || d.Device == "" || d.Status != StatusMounted {
			continue
		}
		dev, err := parity.Open(d.Device, false)
		if err != nil {
			continue
		}
		dataDev = append(dataDev, dev)
	}
	defer func() {
		for _, d := range dataDev {
			d.Close()
		}
	}()
	if len(dataDev) == 0 {
		return fmt.Errorf("no mounted data disks")
	}

	last := time.Now()
	var lastBytes int64
	fn := func(done, total int64) {
		select {
		case <-op.cancel:
			panic(errCancel)
		default:
		}
		op.setProgress(float64(done) * 100 / float64(total))
		now := time.Now()
		if now.Sub(last) > 2e9 { // 2s
			mb := float64(done-lastBytes) / 1e6 / now.Sub(last).Seconds()
			op.mu.Lock()
			op.SpeedMBs = mb
			op.Mismatches = 0 // updated below by result
			op.mu.Unlock()
			last = now
			lastBytes = done
		}
	}
	if op.Type == OpParityCheck {
		res, err := parity.Check(par, dataDev, fn)
		if res != nil {
			op.mu.Lock()
			op.Mismatches = res.Mismatches
			op.mu.Unlock()
		}
		return err
	}
	res, err := parity.Sync(par, dataDev, fn)
	if res != nil {
		op.mu.Lock()
		op.Mismatches = res.Mismatches
		op.mu.Unlock()
	}
	return err
}

var errCancel = fmt.Errorf("canceled")

func (a *Array) runRebuild(op *Operation) error {
	a.mu.RLock()
	target := a.disks[op.Slot]
	a.mu.RUnlock()
	if target == nil || target.Device == "" {
		return fmt.Errorf("no device in slot %d", op.Slot)
	}

	// Fast path: a disk that was never part of the array (NEW, or empty
	// with no filesystem) first gets a raw copy of the largest mounted
	// data disk, so the expensive parity pass has something to work with.
	if target.Status == StatusNew || (target.Status == StatusUnmounted && target.FSType == "") {
		a.mu.RLock()
		var src *Disk
		for slot := 1; slot <= MaxDisks; slot++ {
			d := a.disks[slot]
			if d == nil || d == target || d.Device == "" || d.Status != StatusMounted {
				continue
			}
			if src == nil || d.Size > src.Size {
				src = d
			}
		}
		a.mu.RUnlock()
		if src != nil {
			cmd := exec.Command("dd", "if="+src.Device, "of="+target.Device, "bs=1M", "conv=sync,noerror")
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("copy: %v: %s", err, tail(string(out)))
			}
		}
	}
	op.setProgress(25)

	// Parity reconstruction — Unraid's rebuild algorithm:
	//   target = XOR(all other mounted data disks + parity disk)
	// which recovers the target's original contents exactly.
	a.mu.RLock()
	par := a.disks[0]
	var srcs []*Disk
	for slot := 1; slot <= MaxDisks; slot++ {
		d := a.disks[slot]
		if d == nil || d == target || d.Device == "" || d.Status != StatusMounted {
			continue
		}
		srcs = append(srcs, d)
	}
	a.mu.RUnlock()
	if par == nil || par.Device == "" {
		return fmt.Errorf("no parity disk assigned")
	}
	pdev, err := parity.Open(par.Device, true)
	if err != nil {
		return err
	}
	defer pdev.Close()
	tdev, err := parity.Open(target.Device, true)
	if err != nil {
		return err
	}
	defer tdev.Close()

	var devs []*parity.Device
	for _, d := range srcs {
		dev, err := parity.Open(d.Device, false)
		if err != nil {
			continue
		}
		devs = append(devs, dev)
	}
	// The parity disk is itself a source for the XOR.
	devs = append(devs, pdev)

	fn := func(done, total int64) {
		op.setProgress(25 + float64(done)*75/float64(total))
	}
	if _, err := parity.Reconstruct(tdev, devs, fn); err != nil {
		return err
	}
	for _, d := range devs {
		if d != pdev {
			d.Close()
		}
	}

	// Bring the rebuilt disk back online.
	fstype := target.FSType
	if fstype == "" {
		fstype = "xfs"
	}
	mpt := fmt.Sprintf("/mnt/disk%d", op.Slot)
	os.MkdirAll(mpt, 0755)
	if a.mounter != nil && !mounted(mpt) {
		if err := a.mounter.Mount(target.Device, mpt, fstype); err == nil {
			target.FSType = fstype
		}
	}
	target.Status = StatusMounted
	return nil
}

func (a *Array) runClear(op *Operation) error {
	a.mu.RLock()
	d := a.disks[op.Slot]
	a.mu.RUnlock()
	if d == nil || d.Device == "" {
		return fmt.Errorf("no device in slot %d", op.Slot)
	}
	// Zero the first and last 1MB so the disk reads as empty/new.
	zero := make([]byte, 1<<20)
	fh, err := os.OpenFile(d.Device, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer fh.Close()
	fh.WriteAt(zero, 0)
	st, _ := fh.Stat()
	if st.Size() > 1<<20 {
		fh.WriteAt(zero, st.Size()-(1<<20))
	}
	op.setProgress(100)
	return nil
}

func tail(s string) string {
	if len(s) > 300 {
		return s[len(s)-300:]
	}
	return s
}

// fmt io import guard
var _ = io.EOF