package array

import (
	"os"
	"strconv"
	"strings"
)

// mdStatInfo is one disk line parsed out of Unraid's extended
// /proc/mdstat (diskNumber.N / diskId.N / rdevName.N / rdevStatus.N).
type mdStatInfo struct {
	Slot     int
	DiskID   string // MODEL_SERIAL
	RdevName string // current kernel device name (e.g. sdg), "" if missing
	DiskName string // array device name (e.g. md1p1), "" if not yet assembled
	State    string // DISK_OK, DISK_FAULTY, ...
}

// parseMDStat reads Unraid's extended /proc/mdstat. Returns slot -> info.
// A missing or unreadable file yields an empty map (not an error).
func parseMDStat() map[int]*mdStatInfo {
	out := map[int]*mdStatInfo{}
	b, err := os.ReadFile("/proc/mdstat")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key, val := line[:eq], strings.TrimSpace(line[eq+1:])
		// Keys look like diskNumber.0, diskId.2, rdevName.3, rdevStatus.1.
		dot := strings.LastIndexByte(key, '.')
		if dot < 0 {
			continue
		}
		n, err := strconv.Atoi(key[dot+1:])
		if err != nil {
			continue
		}
		info := out[n]
		if info == nil {
			info = &mdStatInfo{Slot: n}
			out[n] = info
		}
		switch {
		case strings.HasPrefix(key, "diskId."):
			info.DiskID = val
		case strings.HasPrefix(key, "diskName."):
			info.DiskName = val
		case strings.HasPrefix(key, "rdevName."):
			info.RdevName = val
		case strings.HasPrefix(key, "rdevStatus."):
			info.State = val
		}
	}
	return out
}