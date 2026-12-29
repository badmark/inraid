package parity

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

// mkDev creates a sized file filled with random bytes and opens it.
func mkDev(t *testing.T, dir, name string, size int64) *Device {
	t.Helper()
	p := filepath.Join(dir, name)
	b := make([]byte, size)
	rand.Read(b)
	if err := os.WriteFile(p, b, 0644); err != nil {
		t.Fatal(err)
	}
	d, err := Open(p, true)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func readAll(t *testing.T, d *Device) []byte {
	t.Helper()
	b := make([]byte, d.Size())
	if _, err := d.ReadAt(b, 0); err != nil && len(b) > 0 {
		t.Fatal(err)
	}
	return b
}

// size chosen to straddle the 1 MiB chunk boundary.
const testSize = 2*ChunkSize + 12345

func TestSyncAndCheck(t *testing.T) {
	dir := t.TempDir()
	d1 := mkDev(t, dir, "disk1", testSize)
	d2 := mkDev(t, dir, "disk2", testSize)
	d3 := mkDev(t, dir, "disk3", testSize)
	par := mkDev(t, dir, "parity", testSize)
	defer func() { d1.Close(); d2.Close(); d3.Close(); par.Close() }()

	data := []*Device{d1, d2, d3}

	// Sync writes XOR(d1,d2,d3) to parity.
	if _, err := Sync(par, data, nil); err != nil {
		t.Fatal(err)
	}
	want := make([]byte, testSize)
	for _, d := range data {
		b := readAll(t, d)
		for i := range want {
			want[i] ^= b[i]
		}
	}
	got := readAll(t, par)
	for i := range want {
		if want[i] != got[i] {
			t.Fatalf("parity mismatch at byte %d", i)
		}
	}

	// A clean array checks with zero mismatches.
	res, err := Check(par, data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Mismatches != 0 {
		t.Errorf("clean array: %d mismatches, want 0", res.Mismatches)
	}

	// Corrupting one data disk shows up as mismatched chunks.
	bad := readAll(t, d2)
	bad[ChunkSize+100] ^= 0xff
	os.WriteFile(filepath.Join(dir, "disk2"), bad, 0644)
	d2b, _ := Open(filepath.Join(dir, "disk2"), false)
	defer d2b.Close()
	res, err = Check(par, []*Device{d1, d2b, d3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Mismatches != 1 {
		t.Errorf("corrupted disk2: %d mismatches, want 1", res.Mismatches)
	}
}

func TestReconstruct(t *testing.T) {
	dir := t.TempDir()
	d2 := mkDev(t, dir, "disk2", testSize)
	orig := readAll(t, d2)
	d1 := mkDev(t, dir, "disk1", testSize)
	d3 := mkDev(t, dir, "disk3", testSize)
	par := mkDev(t, dir, "parity", testSize)
	var d2dead *Device
	defer func() { d1.Close(); d3.Close(); par.Close(); d2.Close(); d2dead.Close() }()

	// Build parity with the real disk2 contents.
	if _, err := Sync(par, []*Device{d1, d2, d3}, nil); err != nil {
		t.Fatal(err)
	}

	// disk2 "fails": zeroed, as after a drive failure.
	os.WriteFile(filepath.Join(dir, "disk2"), make([]byte, testSize), 0644)
	d2dead, _ = Open(filepath.Join(dir, "disk2"), true)

	// Rebuild disk2 from disk1 + disk3 + parity.
	if _, err := Reconstruct(d2dead, []*Device{d1, d3, par}, nil); err != nil {
		t.Fatal(err)
	}
	got := readAll(t, d2dead)
	for i := range orig {
		if orig[i] != got[i] {
			t.Fatalf("rebuild mismatch at byte %d", i)
		}
	}
}