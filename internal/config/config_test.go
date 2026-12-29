package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests run against real Unraid 7.0.1 config files captured from a
// live array (hostname BayFive) in testdata/.

func TestLoadDiskCfg(t *testing.T) {
	f, err := Load("testdata/disk.cfg")
	if err != nil {
		t.Fatal(err)
	}
	// Real Unraid 7 writes quoted values; they must be stripped.
	if v := f.Get("startArray", ""); v != "yes" {
		t.Errorf("startArray = %q, want yes", v)
	}
	if v := f.Get("defaultFsType", ""); v != "xfs" {
		t.Errorf("defaultFsType = %q, want xfs", v)
	}
	if !f.Bool("startArray", false) {
		t.Error("Bool(startArray) = false, want true")
	}
	if f.Get("noSuchKey", "dflt") != "dflt" {
		t.Error("Get fallback broken")
	}
	// Live array: diskIdSlot.N can be "-" for every slot.
	for slot := 0; slot <= 4; slot++ {
		key := "diskIdSlot." + itoa(slot)
		if v := f.Get(key, ""); v != "-" {
			t.Errorf("%s = %q, want -", key, v)
		}
	}
	if got := f.NumberedKeys("diskIdSlot"); len(got) == 0 {
		t.Error("NumberedKeys(diskIdSlot) empty")
	}
}

func TestLoadDockerCfgUppercase(t *testing.T) {
	f, err := Load("testdata/docker.cfg")
	if err != nil {
		t.Fatal(err)
	}
	// Real Unraid docker.cfg uses UPPERCASE keys.
	if v := f.Get("DOCKER_ENABLED", ""); v != "yes" {
		t.Errorf("DOCKER_ENABLED = %q, want yes", v)
	}
	if !f.Bool("DOCKER_ENABLED", false) {
		t.Error("Bool(DOCKER_ENABLED) = false, want true")
	}
}

func TestLoadShareCfgLegacy(t *testing.T) {
	f, err := Load("testdata/share.cfg")
	if err != nil {
		t.Fatal(err)
	}
	if v := f.Get("shareDisk", ""); v != "auto" {
		t.Errorf("shareDisk = %q, want auto", v)
	}
	if v := f.Get("shareSMBEnabled", ""); v != "yes" {
		t.Errorf("shareSMBEnabled = %q, want yes", v)
	}
}

func TestPerShareCfg(t *testing.T) {
	f, err := Load("testdata/shares/Movies.cfg")
	if err != nil {
		t.Fatal(err)
	}
	if v := f.Get("shareComment", ""); v != "Movies storage" {
		t.Errorf("shareComment = %q, want 'Movies storage'", v)
	}
	if v := f.Get("shareExport", ""); v != "e" {
		t.Errorf("shareExport = %q, want e", v)
	}
	if v := f.Get("shareUseCache", ""); v != "no" {
		t.Errorf("shareUseCache = %q, want no", v)
	}
}

func TestSetDelSaveRoundtrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.cfg")
	// Seed with an Unraid-style file (comment header + quoted value).
	os.WriteFile(path, []byte("# Generated settings:\nfoo=\"bar\"\nnum=42\n"), 0644)

	f, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.Get("foo", "") != "bar" || f.Int("num", 0) != 42 {
		t.Fatalf("unexpected parse: foo=%q num=%d", f.Get("foo", ""), f.Int("num", 0))
	}
	f.Set("foo", "baz")
	f.Set("newkey", "hello world")
	f.Del("num")
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	// Save quotes only values containing whitespace (Unraid-compatible).
	if !strings.Contains(out, "foo=baz\n") {
		t.Errorf("saved file missing foo=baz:\n%s", out)
	}
	if !strings.Contains(out, `newkey="hello world"`) {
		t.Errorf("saved file missing newkey:\n%s", out)
	}
	if strings.Contains(out, "num=") {
		t.Errorf("deleted key num still present:\n%s", out)
	}
	if !strings.HasPrefix(out, "# Generated settings:") {
		t.Errorf("saved file lost Unraid header:\n%s", out)
	}

	// Reload and verify.
	f2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if f2.Get("foo", "") != "baz" || !f2.Has("newkey") || f2.Has("num") {
		t.Errorf("roundtrip mismatch: foo=%q has newkey=%v has num=%v", f2.Get("foo", ""), f2.Has("newkey"), f2.Has("num"))
	}
}

func TestLoadDirMissingFile(t *testing.T) {
	// LoadDir on a missing file must yield an empty file, not an error,
	// so first-boot config creation works.
	dir := t.TempDir()
	f, err := LoadDir(dir, "brandnew")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Keys()) != 0 {
		t.Errorf("expected empty file, got %v", f.Keys())
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
