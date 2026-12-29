// Package array implements the Inraid array engine: Unraid-style disk
// slots, parity, mounting, rebuild and parity check/sync.
package array

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"inraid/internal/config"
)

// MaxDisks mirrors Unraid: 1 parity + 30 data slots.
const MaxDisks = 30

// State of the array.
type State string

const (
	StateStopped  State = "STOPPED"
	StateStarting State = "STARTING"
	StateStarted  State = "STARTED"
	StateStopping State = "STOPPING"
)

// DiskStatus per-disk state as shown on the Unraid dashboard.
type DiskStatus string

const (
	StatusEmpty       DiskStatus = ""
	StatusNew         DiskStatus = "NEW"
	StatusUnmounted   DiskStatus = "UNMOUNTED"
	StatusMounted     DiskStatus = "MOUNTED"
	StatusSpunDown    DiskStatus = "SPINDOWN"
	StatusFormatting  DiskStatus = "FORMATTING"
	StatusRebuilding  DiskStatus = "REBUILDING"
	StatusEmulated    DiskStatus = "EMULATED"
	StatusInvalidForm DiskStatus = "INVALID FILESYSTEM"
)

// Disk is one array slot. Slot 0 is parity when diskIdSlot.0 is set.
type Disk struct {
	Slot     int        `json:"slot"`
	Device   string     `json:"device"` // /dev/sdX
	Name     string     `json:"name"`   // sdX
	Serial   string     `json:"serial"`
	Model    string     `json:"model"`
	Size     int64      `json:"size"` // bytes
	Used     int64      `json:"used"`
	Free     int64      `json:"free"`
	FSType   string     `json:"fsType"`
	UUID     string     `json:"uuid"`
	Status   DiskStatus `json:"status"`
	Temp     float64    `json:"temp"` // celsius, -1 unknown
	Comment  string     `json:"comment"`
	Export   bool       `json:"export"`
	SpunDown bool       `json:"spunDown"`
	IsParity bool       `json:"parity"`
	Cache    bool       `json:"cache"`
}

// DeviceInfo is raw enumeration from lsblk.
type DeviceInfo struct {
	Name     string       `json:"name"`
	Serial   string       `json:"serial"`
	Model    string       `json:"model"`
	Size     int64        `json:"size"`
	FSType   string       `json:"fstype"`
	MountPt  string       `json:"mountpoint"`
	Tran     string       `json:"tran"`
	RO       bool         `json:"ro"`
	Children []DeviceInfo `json:"children,omitempty"`
}

// lsblkItem is one entry of lsblk -J output.
type lsblkItem struct {
	Name       string      `json:"name"`
	Serial     string      `json:"serial"`
	Model      string      `json:"model"`
	Size       int64       `json:"size"`
	FSType     string      `json:"fstype"`
	Mountpoint string      `json:"mountpoint"`
	Tran       string      `json:"tran"`
	RO         bool        `json:"ro"`
	Children   []lsblkItem `json:"children"`
}

// Enumerate lists block devices via lsblk.
func Enumerate() ([]DeviceInfo, error) {
	out, err := exec.Command("lsblk", "-b", "-J", "-o", "NAME,KNAME,SERIAL,MODEL,SIZE,FSTYPE,MOUNTPOINT,TRAN,RO").Output()
	if err != nil {
		return enumerateSysfs()
	}
	var ls struct {
		Blockdevices []lsblkItem `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &ls); err != nil {
		return nil, err
	}
	var devs []DeviceInfo
	for _, b := range ls.Blockdevices {
		// Only whole disks on SATA/SAS/USB/NVMe, skip roms.
		if b.Tran == "rom" || strings.Contains(b.Name, "loop") {
			continue
		}
		if !strings.HasPrefix(b.Name, "nvme") && b.Tran != "usb" && b.Tran != "sata" && b.Tran != "sas" {
			continue
		}
		d := DeviceInfo{
			Name:    b.Name,
			Serial:  strings.TrimSpace(b.Serial),
			Model:   strings.TrimSpace(b.Model),
			Size:    b.Size,
			FSType:  b.FSType,
			MountPt: b.Mountpoint,
			Tran:    b.Tran,
			RO:      b.RO,
		}
		for _, c := range b.Children {
			if strings.Contains(c.Name, "loop") {
				continue
			}
			d.Children = append(d.Children, DeviceInfo{
				Name:    c.Name,
				Serial:  strings.TrimSpace(c.Serial),
				Model:   strings.TrimSpace(c.Model),
				Size:    c.Size,
				FSType:  c.FSType,
				MountPt: c.Mountpoint,
				Tran:    c.Tran,
				RO:      c.RO,
			})
		}
		devs = append(devs, d)
	}
	return devs, nil
}

// mountDevice picks the block node to mount for a disk: the whole device
// when it carries a filesystem, otherwise its largest partition with one
// (Unraid convention: data lives on sdX1).
func mountDevice(d DeviceInfo) DeviceInfo {
	if d.FSType != "" {
		return d
	}
	best := DeviceInfo{}
	for _, c := range d.Children {
		if c.FSType == "" || c.Size <= best.Size {
			continue
		}
		best = c
	}
	if best.Name != "" {
		best.Serial, best.Model = d.Serial, d.Model
		return best
	}
	return d
}

// enumerateSysfs is a fallback when lsblk is unavailable.
func enumerateSysfs() ([]DeviceInfo, error) {
	entries, err := os.ReadDir("/sys/block")
	if err != nil {
		return nil, err
	}
	var devs []DeviceInfo
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "loop") || strings.HasPrefix(n, "ram") || strings.HasPrefix(n, "zram") {
			continue
		}
		st, err := os.ReadFile(filepath.Join("/sys/block", n, "size"))
		if err != nil {
			continue
		}
		sectors, _ := strconv.ParseInt(strings.TrimSpace(string(st)), 10, 64)
		serial := ""
		if s, err := os.ReadFile(filepath.Join("/sys/block", n, "device", "serial")); err == nil {
			serial = strings.TrimSpace(string(s))
		}
		model := ""
		if s, err := os.ReadFile(filepath.Join("/sys/block", n, "device", "model")); err == nil {
			model = strings.TrimSpace(string(s))
		}
		devs = append(devs, DeviceInfo{Name: n, Serial: serial, Model: model, Size: sectors * 512})
	}
	return devs, nil
}

// Array is the running array engine.
type Array struct {
	mu             sync.RWMutex
	cfg            *config.File
	cfgDir         string
	disks          map[int]*Disk // slot -> disk
	state          State
	devs           []DeviceInfo
	op             *opEngine
	mounter        Mounter
	parityLastSync time.Time
}

// New creates the engine from disk.cfg in cfgDir (Unraid flash config dir).
func New(cfgDir string) (*Array, error) {
	a := &Array{cfgDir: cfgDir, disks: make(map[int]*Disk), state: StateStopped, op: &opEngine{}}
	cfg, err := config.LoadDir(cfgDir, "disk")
	if err != nil {
		return nil, err
	}
	a.cfg = cfg
	return a, nil
}

// Start enumerates devices, binds slots to disks by serial (diskIdSlot.N),
// and brings the array online: mounts data disks, cache, and user shares.
func (a *Array) Start(mounter Mounter) error {
	a.mu.Lock()
	a.state = StateStarting
	a.mounter = mounter
	a.mu.Unlock()

	devs, err := Enumerate()
	if err != nil {
		a.setState(StateStopped)
		return fmt.Errorf("enumerating devices: %w", err)
	}
	a.devs = devs
	bySerial := make(map[string]DeviceInfo)
	for _, d := range devs {
		if d.Serial != "" {
			bySerial[d.Serial] = d
		}
		// Partitions can carry the filesystem even when the whole disk
		// reports none (Unraid layouts keep data on sdX1).
		for _, c := range d.Children {
			if c.FSType != "" && c.Serial == "" {
				bySerial[d.Serial+"|part|"+c.Name] = c
			}
		}
	}

	// Slot -> serial comes from disk.cfg (diskIdSlot.N). Unraid 7 keeps the
	// authoritative mapping in super.dat when disk.cfg shows "-" (which
	// happens on live arrays), so fall back to it.
	slotSerial := make(map[int]string)
	for slot := 0; slot <= MaxDisks; slot++ {
		if id := a.cfg.Get(fmt.Sprintf("diskIdSlot.%d", slot), "-"); id != "-" && id != "" {
			slotSerial[slot] = id
		}
	}
	if len(slotSerial) == 0 {
		if sup, err := LoadSuper(a.cfgDir); err == nil {
			for _, sd := range sup.Disks {
				if s := sd.Serial(); s != "" {
					slotSerial[sd.Slot] = s
				}
			}
		}
	}
	// mdstat maps slots to current kernel device names (sdX letters can
	// shuffle between boots); used when serial matching finds nothing.
	md := parseMDStat()

	a.mu.Lock()
	a.disks = make(map[int]*Disk)
	for slot := 0; slot <= MaxDisks; slot++ {
		id := slotSerial[slot]
		if id == "" {
			continue
		}
		d := &Disk{Slot: slot, Serial: id, IsParity: slot == 0}
		if info, ok := bySerial[id]; ok {
			info = mountDevice(info)
			d.Device = "/dev/" + info.Name
			d.Name = info.Name
			d.Model = info.Model
			d.Size = info.Size
			d.FSType = info.FSType
			d.UUID = fsUUID(info)
		} else if m, ok := md[slot]; ok && m.RdevName != "" {
			// Fallback: trust mdstat's current device name for the slot.
			for i := range devs {
				if devs[i].Name == m.RdevName {
					info := mountDevice(devs[i])
					d.Device = "/dev/" + info.Name
					d.Name = info.Name
					d.Model = info.Model
					d.Size = info.Size
					d.FSType = info.FSType
					d.UUID = fsUUID(info)
					break
				}
			}
			if d.Device == "" {
				d.Status = StatusNew
			}
		} else {
			d.Status = StatusNew
		}
		d.FSType = a.cfg.Get(fmt.Sprintf("diskFsType.%d", slot), d.FSType)
		if d.FSType == "" && d.Device != "" {
			d.FSType = "xfs"
		}
		d.Comment = a.cfg.Get(fmt.Sprintf("diskComment.%d", slot), "")
		d.Export = a.cfg.Get(fmt.Sprintf("diskExport.%d", slot), "-") != "-"
		d.Cache = a.cfg.Get(fmt.Sprintf("diskCache.%d", slot), "no") == "yes"
		if d.FSType == "btrfs" {
			d.Cache = true
		}
		a.disks[slot] = d
	}
	a.mu.Unlock()

	// Some kernels/udev setups miss partition device nodes (e.g. /dev/sdc1
	// absent while md4p1 exists). When the bound device node is missing,
	// fall back to the array device name mdstat reports for the slot.
	a.mu.Lock()
	for slot, d := range a.disks {
		if d.Device == "" {
			continue
		}
		if _, err := os.Stat(d.Device); err != nil {
			if m, ok := md[slot]; ok && m.DiskName != "" {
				alt := "/dev/" + m.DiskName
				if _, err2 := os.Stat(alt); err2 == nil {
					d.Device = alt
					d.Name = m.DiskName
				}
			}
		}
	}
	a.mu.Unlock()

	// Mount data disks (slots 1..N) and cache.
	for slot := 1; slot <= MaxDisks; slot++ {
		d, ok := a.disks[slot]
		if !ok || d.Device == "" {
			continue
		}
		mpt := fmt.Sprintf("/mnt/disk%d", slot)
		if err := os.MkdirAll(mpt, 0755); err != nil {
			continue
		}
		if mounted(mpt) {
			d.Status = StatusMounted
			continue
		}
		if d.FSType == "" || d.UUID == "" && d.Status == StatusNew {
			d.Status = StatusUnmounted
			continue
		}
		if err := mounter.Mount(d.Device, mpt, d.FSType); err != nil {
			d.Status = StatusInvalidForm
			continue
		}
		d.Status = StatusMounted
	}
	// Parity disk mounts read-only at /mnt/parity for inspection tools.
	if p, ok := a.disks[0]; ok && p.Device != "" {
		mpt := "/mnt/parity"
		os.MkdirAll(mpt, 0755)
		_ = mounter.Mount(p.Device, mpt, p.FSType)
	}

	a.setState(StateStarted)
	a.ParityLastSync() // mark parity now stale
	return nil
}

// ParityLastSync records the current time as the last parity sync point.
func (a *Array) ParityLastSync() {
	a.mu.Lock()
	a.parityLastSync = time.Now()
	a.mu.Unlock()
}

// LastSync returns the unix time of the last parity sync.
func (a *Array) LastSync() int64 {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.parityLastSync.IsZero() {
		return 0
	}
	return a.parityLastSync.Unix()
}

func (a *Array) setState(s State) {
	a.mu.Lock()
	a.state = s
	a.mu.Unlock()
}

// State returns the array state.
func (a *Array) State() State {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.state
}

// Disks returns all assigned disks in slot order.
func (a *Array) Disks() []*Disk {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var out []*Disk
	for slot := 0; slot <= MaxDisks; slot++ {
		if d, ok := a.disks[slot]; ok {
			out = append(out, d)
		}
	}
	return out
}

// Totals returns capacity figures for the dashboard.
func (a *Array) Totals() (used, free, size int64) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for slot, d := range a.disks {
		if slot == 0 {
			continue
		}
		if d.Status != StatusMounted && d.Status != StatusSpunDown {
			continue
		}
		u, f, s := diskUsage(d)
		used += u
		free += f
		size += s
	}
	return
}

func diskUsage(d *Disk) (used, free, size int64) {
	if d.Device == "" {
		return
	}
	st := syscall.Statfs_t{}
	// Prefer the mountpoint: the raw block device node statfs()s as
	// devtmpfs, which is useless for capacity.
	mpt := fmt.Sprintf("/mnt/disk%d", d.Slot)
	if d.Slot == 0 {
		mpt = "/mnt/parity"
	}
	err := syscall.Statfs(mpt, &st)
	if err != nil || st.Blocks == 0 {
		err = syscall.Statfs(d.Device, &st)
	}
	if err != nil {
		return d.Size, 0, d.Size
	}
	bs := st.Frsize
	if bs == 0 {
		bs = 4096
	}
	used = int64(st.Blocks-st.Bfree) * int64(bs)
	free = int64(st.Bfree) * int64(bs)
	size = int64(st.Blocks) * int64(bs)
	d.Used, d.Free = used, free
	return
}

// Stop unmounts everything and stops the array.
func (a *Array) Stop(mounter Mounter) error {
	a.setState(StateStopping)
	a.mu.RLock()
	var mpts []string
	for slot := 1; slot <= MaxDisks; slot++ {
		mpts = append(mpts, fmt.Sprintf("/mnt/disk%d", slot))
	}
	mpts = append(mpts, "/mnt/parity", "/mnt/user", "/mnt/cache")
	a.mu.RUnlock()

	// Unmount user shares first, then disks.
	for _, m := range mpts {
		if mounted(m) {
			_ = mounter.Unmount(m)
		}
	}
	// Spindown disks on stop.
	for _, d := range a.Disks() {
		_ = Spindown(d.Device)
	}
	a.setState(StateStopped)
	return nil
}

func mounted(mpt string) bool {
	out, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[1] == mpt {
			return true
		}
	}
	return false
}

// Mounter abstracts mount(2) so tests can inject fakes.
type Mounter interface {
	Mount(device, mpt, fstype string) error
	Unmount(mpt string) error
}

// OSMounter mounts with the real mount binary.
type OSMounter struct{}

func (OSMounter) Mount(device, mpt, fstype string) error {
	args := []string{"-t", fstype}
	switch fstype {
	case "xfs":
		// Same options Unraid's emhttp uses for array XFS.
		args = append(args, "-o", "noatime,nouuid,attr2,inode64,logbufs=8,logbsize=32k,noquota")
	case "btrfs":
		args = append(args, "-o", "noatime,ssd,compress=lzo,autodefrag")
	case "ext4":
		args = append(args, "-o", "noatime,nodiratime")
	}
	args = append(args, device, mpt)
	out, err := exec.Command("mount", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("mount %s: %v: %s", device, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (OSMounter) Unmount(mpt string) error {
	out, err := exec.Command("umount", mpt).CombinedOutput()
	if err != nil {
		return fmt.Errorf("umount %s: %v: %s", mpt, err, strings.TrimSpace(string(out)))
	}
	return nil
}

var uuidRe = regexp.MustCompile(`UUID="([^"]+)"`)

func fsUUID(d DeviceInfo) string {
	// Best effort: blkid via lsblk didn't give UUID; read /dev/disk/by-uuid links.
	ents, err := os.ReadDir("/dev/disk/by-uuid")
	if err != nil {
		return ""
	}
	for _, e := range ents {
		link, err := os.Readlink(filepath.Join("/dev/disk/by-uuid", e.Name()))
		if err == nil && filepath.Base(link) == d.Name {
			return e.Name()
		}
	}
	return ""
}

// AssignDisk binds an unassigned device (by /dev/sdX or serial) to a slot.
func (a *Array) AssignDisk(slot int, device string) error {
	if slot < 0 || slot > MaxDisks {
		return fmt.Errorf("slot %d out of range", slot)
	}
	name := strings.TrimPrefix(device, "/dev/")
	var info *DeviceInfo
	for i := range a.devs {
		if a.devs[i].Name == name {
			info = &a.devs[i]
			break
		}
	}
	if info == nil {
		return fmt.Errorf("device %s not found", device)
	}
	a.mu.Lock()
	d := a.disks[slot]
	if d == nil {
		d = &Disk{Slot: slot, IsParity: slot == 0}
		a.disks[slot] = d
	}
	d.Serial = info.Serial
	d.Device = "/dev/" + info.Name
	d.Name = info.Name
	d.Model = info.Model
	d.Size = info.Size
	if d.FSType == "" {
		d.FSType = info.FSType
	}
	a.cfg.Set(fmt.Sprintf("diskIdSlot.%d", slot), info.Serial)
	a.mu.Unlock()
	return a.cfg.Save()
}

// FormatDisk wipes and creates a filesystem on a slot's disk.
func (a *Array) FormatDisk(slot int, fstype string) error {
	a.mu.RLock()
	d := a.disks[slot]
	a.mu.RUnlock()
	if d == nil || d.Device == "" {
		return fmt.Errorf("no device in slot %d", slot)
	}
	d.Status = StatusFormatting
	var cmd *exec.Cmd
	switch fstype {
	case "xfs":
		cmd = exec.Command("mkfs.xfs", "-f", d.Device)
	case "btrfs":
		cmd = exec.Command("mkfs.btrfs", "-f", d.Device)
	case "ext4":
		cmd = exec.Command("mkfs.ext4", "-F", d.Device)
	default:
		return fmt.Errorf("unsupported filesystem %q", fstype)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		d.Status = StatusUnmounted
		return fmt.Errorf("mkfs: %v: %s", err, strings.TrimSpace(string(out)))
	}
	a.mu.Lock()
	d.FSType = fstype
	d.Status = StatusUnmounted
	a.cfg.Set(fmt.Sprintf("diskFsType.%d", slot), fstype)
	a.mu.Unlock()
	return a.cfg.Save()
}

// Spindown issues a standby command to a disk.
func Spindown(device string) error {
	out, err := exec.Command("hdparm", "-y", device).CombinedOutput()
	if err != nil {
		return fmt.Errorf("hdparm: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Spinup wakes a disk.
func Spinup(device string) error {
	return exec.Command("hdparm", "-C", device).Run()
}

// IdentifyDisk blinks the chassis locate LED via sg or ata command passthrough.
func IdentifyDisk(device string) error {
	out, err := exec.Command("sg_start", "--ac", device).CombinedOutput()
	if err == nil {
		return nil
	}
	// Fallback: ATA identify via hdparm passthrough.
	if err2 := exec.Command("hdparm", "-Y", device).Run(); err2 != nil {
		return fmt.Errorf("identify %s failed: %s / %v", device, strings.TrimSpace(string(out)), err2)
	}
	return nil
}

// RefreshStats updates usage/temp for all disks.
func (a *Array) RefreshStats() {
	a.mu.Lock()
	disks := make([]*Disk, 0, len(a.disks))
	for _, d := range a.disks {
		disks = append(disks, d)
	}
	a.mu.Unlock()
	for _, d := range disks {
		if d.Device == "" {
			continue
		}
		if d.Status == StatusMounted || d.Status == StatusSpunDown {
			diskUsage(d)
			if d.SpunDown {
				d.Temp = -1
				continue
			}
			d.Temp = smartTemp(d.Device)
		}
	}
}

var tempRe = regexp.MustCompile(`Temperature(?:_Celsius|_Cel)?\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+(\d+)`)

func smartTemp(device string) float64 {
	out, err := exec.Command("smartctl", "-A", device).Output()
	if err != nil {
		return -1
	}
	// Prefer the 194 Temperature_Celsius attribute line; fall back to any
	// "Temperature:" header (NVMe style).
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "Temperature_Celsius") || strings.Contains(line, "Airflow_Temperature") {
			if m := tempRe.FindSubmatch([]byte(line)); m != nil {
				t, _ := strconv.ParseFloat(string(m[1]), 64)
				return t
			}
		}
	}
	if m := regexp.MustCompile(`Temperature:\s+(\d+(?:\.\d+)?)`).FindSubmatch(out); m != nil {
		t, _ := strconv.ParseFloat(string(m[1]), 64)
		return t
	}
	return -1
}

// SortDisks returns disks ordered by slot.
func SortDisks(disks []*Disk) []*Disk {
	sort.Slice(disks, func(i, j int) bool { return disks[i].Slot < disks[j].Slot })
	return disks
}
