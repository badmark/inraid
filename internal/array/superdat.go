package array

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// super.dat is Unraid's array superblock: a 4 KiB file at
// <config>/super.dat describing every array member. On Unraid 7 the
// authoritative slot->disk mapping lives here (disk.cfg's diskIdSlot.N
// can be "-" on a live array), so Inraid reads it as a fallback.
//
// Layout (verified against Unraid 7.0.1, md metadata 2.9.33):
//
//	@0   u32 magic 0xb92b4efc ("fc 4e 2b b9" on disk, little-endian)
//	@40  u32 numDisks
//	@64  32 bytes array label
//	@128 entries, 128 bytes each, one per disk:
//	      +8   u32 slot
//	      +12  u32 state (7 = active)
//	      +16  u32 flags
//	      +20  u32 device id
//	      +24  64 bytes "MODEL_SERIAL", NUL-padded
const superMagic = 0xb92b4efc

// SuperDisk is one member recorded in super.dat.
type SuperDisk struct {
	Slot  int
	State uint32
	Name  string // MODEL_SERIAL as stored by Unraid
}

// Serial extracts the disk serial from the MODEL_SERIAL name.
func (s SuperDisk) Serial() string {
	if i := strings.LastIndex(s.Name, "_"); i >= 0 {
		return s.Name[i+1:]
	}
	return s.Name
}

// Super is a parsed super.dat.
type Super struct {
	Label    string
	NumDisks int
	Disks    []SuperDisk
}

// LoadSuper parses <cfgDir>/super.dat. A missing file yields a zero Super
// (not an error) so engines can treat it as optional.
func LoadSuper(cfgDir string) (*Super, error) {
	b, err := os.ReadFile(filepath.Join(cfgDir, "super.dat"))
	if err != nil {
		if os.IsNotExist(err) {
			return &Super{}, nil
		}
		return nil, err
	}
	if len(b) < 128+6*128 {
		return nil, fmt.Errorf("super.dat too short: %d bytes", len(b))
	}
	if binary.LittleEndian.Uint32(b[0:4]) != superMagic {
		return nil, fmt.Errorf("super.dat: bad magic %x", binary.LittleEndian.Uint32(b[0:4]))
	}
	sup := &Super{
		NumDisks: int(binary.LittleEndian.Uint32(b[40:44])),
		Label:    strings.TrimRight(string(b[64:96]), "\x00 "),
	}
	for i := 0; i < sup.NumDisks && 128+(i+1)*128 <= len(b); i++ {
		e := b[128+i*128:]
		name := strings.TrimRight(string(e[24:88]), "\x00")
		if name == "" {
			continue // empty/disabled slot
		}
		sup.Disks = append(sup.Disks, SuperDisk{
			Slot:  int(binary.LittleEndian.Uint32(e[8:12])),
			State: binary.LittleEndian.Uint32(e[12:16]),
			Name:  name,
		})
	}
	return sup, nil
}
