package userfs

import (
	"os"
	"path/filepath"
	"testing"
)

func setupBackends(t *testing.T) (b1, b2 string) {
	t.Helper()
	b1 = t.TempDir()
	b2 = t.TempDir()

	if err := os.WriteFile(filepath.Join(b1, "a.txt"), []byte("from-disk1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b1, "shared.txt"), []byte("disk1-version"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(b1, "dir1"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(b2, "b.txt"), []byte("from-disk2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b2, "shared.txt"), []byte("disk2-version"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b2, "c.txt"), []byte("only-disk2"), 0o644); err != nil {
		t.Fatal(err)
	}
	return b1, b2
}

func TestUnionMount(t *testing.T) {
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("/dev/fuse not available, skipping FUSE mount test")
	}

	b1, b2 := setupBackends(t)
	mpt := filepath.Join(t.TempDir(), "mnt")

	srv, err := Mount(mpt, []string{b1, b2, filepath.Join(t.TempDir(), "missing")})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	t.Cleanup(func() { Unmount(srv) })

	// Merged readdir: union of both backends, deduped.
	entries, err := os.ReadDir(mpt)
	if err != nil {
		t.Fatalf("ReadDir mpt: %v", err)
	}
	got := map[string]bool{}
	for _, e := range entries {
		got[e.Name()] = true
	}
	for _, name := range []string{"a.txt", "b.txt", "shared.txt", "c.txt", "dir1"} {
		if !got[name] {
			t.Errorf("merged readdir missing %q (got %v)", name, got)
		}
	}

	// Content comes from the right (highest-priority) backend.
	data, err := os.ReadFile(filepath.Join(mpt, "shared.txt"))
	if err != nil {
		t.Fatalf("ReadFile shared.txt: %v", err)
	}
	if string(data) != "disk1-version" {
		t.Errorf("shared.txt = %q, want disk1-version (priority backend wins)", data)
	}
	data, err = os.ReadFile(filepath.Join(mpt, "b.txt"))
	if err != nil {
		t.Fatalf("ReadFile b.txt: %v", err)
	}
	if string(data) != "from-disk2" {
		t.Errorf("b.txt = %q, want from-disk2", data)
	}

	// Create goes to the first backend with space (b1).
	f, err := os.Create(filepath.Join(mpt, "new.txt"))
	if err != nil {
		t.Fatalf("Create new.txt: %v", err)
	}
	if _, err := f.WriteString("hello"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	f.Close()

	if _, err := os.Stat(filepath.Join(b1, "new.txt")); err != nil {
		t.Errorf("new.txt not created in first backend b1: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b2, "new.txt")); err == nil {
		t.Errorf("new.txt unexpectedly created in b2 too")
	}
	data, err = os.ReadFile(filepath.Join(b1, "new.txt"))
	if err != nil || string(data) != "hello" {
		t.Errorf("b1/new.txt content = %q (err %v), want hello", data, err)
	}

	// Unlink removes from every backend that has it.
	if err := os.WriteFile(filepath.Join(b1, "dup.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b2, "dup.txt"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mpt, "dup.txt")); err != nil {
		t.Fatalf("dup.txt not visible through union: %v", err)
	}
	if err := os.Remove(filepath.Join(mpt, "dup.txt")); err != nil {
		t.Fatalf("Remove dup.txt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b1, "dup.txt")); !os.IsNotExist(err) {
		t.Errorf("dup.txt still in b1 after unlink (err %v)", err)
	}
	if _, err := os.Stat(filepath.Join(b2, "dup.txt")); !os.IsNotExist(err) {
		t.Errorf("dup.txt still in b2 after unlink (err %v)", err)
	}
}