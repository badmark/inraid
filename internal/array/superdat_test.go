package array

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLoadSuperReal runs against the real super.dat captured from the live
// Unraid 7.0.1 array on BayFive (6x ST18000NM000J, 5 active + 1 empty slot).
func TestLoadSuperReal(t *testing.T) {
	dir := t.TempDir()
	b, err := os.ReadFile("testdata/super.dat")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "super.dat"), b, 0644)

	sup, err := LoadSuper(dir)
	if err != nil {
		t.Fatal(err)
	}
	if sup.NumDisks != 6 {
		t.Errorf("NumDisks = %d, want 6", sup.NumDisks)
	}
	if sup.Label != "0951-1666-40B6-B230970371C8" {
		t.Errorf("Label = %q", sup.Label)
	}
	// Slot 5 is empty on the live array and must be skipped.
	if len(sup.Disks) != 5 {
		t.Fatalf("Disks = %d, want 5 (empty slot skipped)", len(sup.Disks))
	}

	want := map[int]string{
		0: "ZR50TYMQ", // parity (sdg)
		1: "ZR51ALMK",
		2: "ZR5C3XA3",
		3: "ZR5385BS",
		4: "ZR51AAVC",
	}
	for _, d := range sup.Disks {
		w, ok := want[d.Slot]
		if !ok {
			t.Errorf("unexpected slot %d (%s)", d.Slot, d.Name)
			continue
		}
		if d.Serial() != w {
			t.Errorf("slot %d serial = %q, want %q", d.Slot, d.Serial(), w)
		}
		if d.State != 7 {
			t.Errorf("slot %d state = %d, want 7 (active)", d.Slot, d.State)
		}
	}
}

func TestLoadSuperMissing(t *testing.T) {
	dir := t.TempDir()
	sup, err := LoadSuper(dir)
	if err != nil {
		t.Fatal(err)
	}
	if sup == nil || len(sup.Disks) != 0 {
		t.Error("missing super.dat should yield empty Super, not error")
	}
}

func TestLoadSuperBadMagic(t *testing.T) {
	dir := t.TempDir()
	b := make([]byte, 4096)
	b[0] = 'X'
	os.WriteFile(filepath.Join(dir, "super.dat"), b, 0644)
	if _, err := LoadSuper(dir); err == nil {
		t.Error("expected error for bad magic")
	}
}

func TestLoadSuperTooShort(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "super.dat"), make([]byte, 100), 0644)
	if _, err := LoadSuper(dir); err == nil {
		t.Error("expected error for short file")
	}
}
