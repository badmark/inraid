// Package flash handles USB flash device info, config backup and restore
// (the Unraid Flash page).
package flash

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Info describes the boot flash device.
type Info struct {
	Device  string `json:"device"`
	Size    int64  `json:"size"`
	Used    int64  `json:"used"`
	Free    int64  `json:"free"`
	Label   string `json:"label"`
	Version string `json:"version"`
	Serial  string `json:"serial"`
}

// Get inspects the flash: the mount containing cfgDir is the USB stick.
func Get(cfgDir, version string) (*Info, error) {
	// Resolve the backing block device of cfgDir via /proc/mounts longest-prefix.
	best := ""
	bestLen := 0
	mounts, err := os.ReadFile("/proc/mounts")
	if err == nil {
		for _, line := range strings.Split(string(mounts), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			mpt := f[1]
			if strings.HasPrefix(cfgDir, mpt) && len(mpt) > bestLen && mpt != "/" {
				best, bestLen = mpt, len(mpt)
			}
		}
	}
	info := &Info{Device: best, Version: version}
	// Find the whole disk device for the partition (e.g. /dev/sdb1 -> /dev/sdb).
	dev := best
	if best != "" {
		// Stat the mountpoint to get the device via /proc/self/mountinfo is complex;
		// use findmnt as fallback.
		out, err := exec.Command("findmnt", "-n", "-o", "SOURCE", "--target", best).Output()
		if err == nil {
			dev = strings.TrimSpace(string(out))
		}
		// Strip partition digits: sdb1 -> sdb, nvme0n1p1 -> nvme0n1.
		base := filepath.Base(dev)
		stripped := strings.TrimRight(base, "0123456789")
		if stripped != "" && stripped != base {
			dir := filepath.Dir(dev)
			if stripped == strings.TrimRight(base, "p") {
				dir = filepath.Dir(dev)
			}
			info.Device = filepath.Join(dir, stripped)
		} else {
			info.Device = dev
		}
	}
	if info.Device != "" {
		st := syscall.Statfs_t{}
		if err := syscall.Statfs(best, &st); err == nil {
			bs := st.Frsize
			info.Size = int64(st.Blocks) * int64(bs)
			info.Free = int64(st.Bfree) * int64(bs)
			info.Used = info.Size - info.Free
		}
		// Label + serial from lsblk.
		out, err := exec.Command("lsblk", "-o", "NAME,LABEL,SERIAL", "-n", info.Device).Output()
		if err == nil {
			f := strings.Fields(string(out))
			if len(f) >= 2 {
				info.Label = f[1]
			}
			if len(f) >= 3 {
				info.Serial = f[2]
			}
		}
	}
	return info, nil
}

// Backup writes a gzipped tar of cfgDir to w.
func Backup(cfgDir string, w io.Writer) error {
	gz := gzip.NewWriter(w)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()
	return filepath.Walk(cfgDir, func(path string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(cfgDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		hdr := &tar.Header{
			Name:    rel,
			Mode:    int64(fi.Mode()),
			Size:    fi.Size(),
			ModTime: fi.ModTime(),
		}
		if fi.IsDir() {
			hdr.Typeflag = tar.TypeDir
			hdr.Size = 0
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err == nil {
				hdr.Typeflag = tar.TypeSymlink
				hdr.Linkname = target
				hdr.Size = 0
			}
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if fi.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(tw, f)
			return err
		}
		return nil
	})
}

// Restore extracts a gzipped tar from r into cfgDir, replacing contents.
func Restore(cfgDir string, r io.Reader) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("not a gzip tar: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		target := filepath.Join(cfgDir, hdr.Name)
		// Guard against traversal.
		if !strings.HasPrefix(filepath.Clean(target), filepath.Clean(cfgDir)) {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(target, 0755)
		case tar.TypeReg:
			os.MkdirAll(filepath.Dir(target), 0755)
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode))
			if err != nil {
				return err
			}
			io.Copy(f, tr)
			f.Close()
		case tar.TypeSymlink:
			os.MkdirAll(filepath.Dir(target), 0755)
			os.Remove(target)
			os.Symlink(hdr.Linkname, target)
		}
	}
	return nil
}
