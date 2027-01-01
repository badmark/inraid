package plugins

import (
	"crypto/md5"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestEngine builds an engine rooted in a temp dir with its own registry.
func newTestEngine(t *testing.T) *Engine {
	t.Helper()
	root := t.TempDir()
	e := New(root)
	e.LogDir = filepath.Join(root, "varlog-plugins")
	e.TmpDir = filepath.Join(root, "tmppplugins")
	os.MkdirAll(e.PluginsDir(), 0o770)
	os.MkdirAll(e.LogDir, 0o755)
	return e
}

const testPLG = `<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE PLUGIN [
<!ENTITY name "testplug">
<!ENTITY author "badmark">
<!ENTITY version "2.1.0">
<!ENTITY pluginURL "https://example.com/testplug.plg">
]>
<PLUGIN name="&name;" author="&author;" version="&version;" min="6.11" launch="Settings/TestPlug" pluginURL="&pluginURL;">
  <ICON>https://example.com/icon.png</ICON>
  <CHANGES>
    v2.1.0: thing fixed &amp; more
  </CHANGES>
  <FILE Name="/tmp/testplug-bin" Mode="755" Run="&name;-run">
    <INLINE>#!/bin/sh
echo testplug installed
</INLINE>
  </FILE>
  <FILE Name="/tmp/testplug-data.txt" Mode="644">
    <INLINE>hello &lt;world&gt;</INLINE>
  </FILE>
  <FILE Method="remove" Name="/tmp/testplug-bin" Run="rm -f"/>
</PLUGIN>
`

func TestExpandEntities(t *testing.T) {
	out := expandEntities(testPLG)
	if strings.Contains(out, "<!DOCTYPE") {
		t.Fatal("doctype not stripped")
	}
	if !strings.Contains(out, `name="testplug"`) {
		t.Fatalf("entity not expanded: %s", out[:200])
	}
	// Predefined entities must survive for the XML parser.
	if !strings.Contains(out, "&amp;") || !strings.Contains(out, "&lt;") {
		t.Fatal("predefined entities were touched")
	}
}

func TestParse(t *testing.T) {
	p, err := ParseBytes([]byte(testPLG))
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "testplug" || p.Author != "badmark" || p.Version != "2.1.0" {
		t.Fatalf("bad header: %+v", p)
	}
	if p.Launch != "Settings/TestPlug" {
		t.Fatalf("bad launch: %q", p.Launch)
	}
	if len(p.Files) != 3 {
		t.Fatalf("want 3 files, got %d", len(p.Files))
	}
	if p.Files[0].Run != "testplug-run" {
		t.Fatalf("entity in Run attr not expanded: %q", p.Files[0].Run)
	}
	if !strings.Contains(p.Files[1].Inline, "hello <world>") {
		t.Fatalf("inline content wrong: %q", p.Files[1].Inline)
	}
}

func TestInstallInline(t *testing.T) {
	e := newTestEngine(t)
	// The plg runs "testplug-run <file>"; provide it on PATH.
	os.WriteFile("/tmp/testplug-run", []byte("#!/bin/sh\nexit 0\n"), 0o755)
	t.Setenv("PATH", "/tmp:"+os.Getenv("PATH"))
	plgPath := filepath.Join(e.Boot, "testplug.plg")
	os.WriteFile(plgPath, []byte(testPLG), 0o644)

	// Point the INLINE Run command somewhere harmless.
	info, err := e.Install(plgPath, false)
	if err != nil {
		t.Fatal(err)
	}
	if info.File != "testplug.plg" || !info.Installed {
		t.Fatalf("bad info: %+v", info)
	}
	// Registered: symlink in LogDir pointing at the plugins-dir copy.
	link := filepath.Join(e.LogDir, "testplug.plg")
	tgt, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(tgt) != "testplug.plg" || filepath.Dir(tgt) != e.PluginsDir() {
		t.Fatalf("bad symlink target: %s", tgt)
	}
	if _, err := os.Stat(filepath.Join(e.PluginsDir(), "testplug.plg")); err != nil {
		t.Fatalf("plg not copied to plugins dir: %v", err)
	}
	// Data file created with inline content.
	b, err := os.ReadFile("/tmp/testplug-data.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "hello <world>\n" {
		t.Fatalf("bad data file: %q", b)
	}
	os.Remove("/tmp/testplug-data.txt")

	// Re-installing the same version is a no-op error, like Unraid.
	if _, err := e.Install(plgPath, false); err == nil || !strings.Contains(err.Error(), "not reinstalling") {
		t.Fatalf("expected same-version skip, got %v", err)
	}
}

func TestInstallURLWithHash(t *testing.T) {
	payload := []byte("plugin-payload-12345")
	sum := md5.Sum(payload)
	md5hex := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/payload.bin":
			w.Write(payload)
		case "/urlplug.plg":
			w.Write([]byte(`<?xml version="1.0"?>
<!DOCTYPE PLUGIN [
<!ENTITY name "urlplug">
<!ENTITY version "1.0.0">
]>
<PLUGIN name="&name;" author="t" version="&version;">
  <FILE Name="/tmp/urlplug-payload.bin" Mode="644">
    <URL>http://PLACEHOLDER/payload.bin</URL>
    <MD5>` + md5hex + `</MD5>
  </FILE>
</PLUGIN>
`))
		}
	}))
	defer srv.Close()

	e := newTestEngine(t)
	plgPath := filepath.Join(e.Boot, "urlplug.plg")
	plgDoc := []byte(`<?xml version="1.0"?>
<!DOCTYPE PLUGIN [
<!ENTITY name "urlplug">
<!ENTITY version "1.0.0">
]>
<PLUGIN name="&name;" author="t" version="&version;">
  <FILE Name="/tmp/urlplug-payload.bin" Mode="644">
    <URL>` + srv.URL + `/payload.bin</URL>
    <MD5>` + md5hex + `</MD5>
  </FILE>
</PLUGIN>
`)
	os.WriteFile(plgPath, plgDoc, 0o644)

	info, err := e.Install(plgPath, false)
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "1.0.0" {
		t.Fatalf("bad version: %q", info.Version)
	}
	b, err := os.ReadFile("/tmp/urlplug-payload.bin")
	if err != nil || string(b) != string(payload) {
		t.Fatalf("payload mismatch: %q %v", b, err)
	}
	os.Remove("/tmp/urlplug-payload.bin")
}

func TestInstallFailureMovesToError(t *testing.T) {
	e := newTestEngine(t)
	// Like Unraid's boot flow, the .plg lives in the plugins dir.
	plgPath := filepath.Join(e.PluginsDir(), "badplug.plg")
	os.WriteFile(plgPath, []byte(`<?xml version="1.0"?>
<PLUGIN name="badplug" author="t" version="1.0.0">
  <FILE Name="/tmp/badplug-marker" Run="false">
    <INLINE>#!/bin/sh
exit 1
</INLINE>
  </FILE>
</PLUGIN>
`), 0o644)

	_, err := e.Install(plgPath, false)
	if err == nil {
		t.Fatal("expected install failure")
	}
	if _, err := os.Stat(filepath.Join(e.ErrorDir(), "badplug.plg")); err != nil {
		t.Fatalf("plg not moved to plugins-error: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(e.LogDir, "badplug.plg")); err == nil {
		t.Fatal("failed install should not be registered")
	}
}

func TestBootSweep(t *testing.T) {
	e := newTestEngine(t)
	plgPath := filepath.Join(e.PluginsDir(), "sweepplug.plg")
	os.WriteFile(plgPath, []byte(`<?xml version="1.0"?>
<PLUGIN name="sweepplug" author="t" version="3.0.0">
  <FILE Name="/tmp/sweepplug-ok" Mode="644">
    <INLINE>swept</INLINE>
  </FILE>
</PLUGIN>
`), 0o644)

	results := e.BootSweep()
	if len(results) != 1 || results[0].Action != "installed" {
		t.Fatalf("bad sweep results: %+v", results)
	}
	if _, err := os.Readlink(filepath.Join(e.LogDir, "sweepplug.plg")); err != nil {
		t.Fatalf("not registered after sweep: %v", err)
	}
	// Second sweep skips already-registered plugins.
	results = e.BootSweep()
	if len(results) != 1 || results[0].Action != "skipped" {
		t.Fatalf("expected skip on second sweep: %+v", results)
	}
	os.Remove("/tmp/sweepplug-ok")
}

func TestRemove(t *testing.T) {
	e := newTestEngine(t)
	target := filepath.Join(e.Boot, "remplug-target")
	os.WriteFile(target, []byte("x"), 0o644)
	plgPath := filepath.Join(e.PluginsDir(), "remplug.plg")
	os.WriteFile(plgPath, []byte(`<?xml version="1.0"?>
<PLUGIN name="remplug" author="t" version="1.0.0">
  <FILE Name="/tmp/remplug-target" Mode="644">
    <INLINE>x</INLINE>
  </FILE>
  <FILE Method="remove" Name="/tmp/remplug-target" Run="rm -f">
    <INLINE>#!/bin/sh
exit 0
</INLINE>
  </FILE>
</PLUGIN>
`), 0o644)
	// The install method creates the target; overwrite with our own marker.
	os.WriteFile("/tmp/remplug-target", []byte("installed-by-plugin"), 0o644)

	if _, err := e.Install(plgPath, false); err != nil {
		t.Fatal(err)
	}
	if err := e.Remove("remplug.plg"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("/tmp/remplug-target"); !os.IsNotExist(err) {
		t.Fatalf("remove method did not delete target: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(e.LogDir, "remplug.plg")); err == nil {
		t.Fatal("symlink still present after remove")
	}
	if _, err := os.Stat(filepath.Join(e.RemovedDir(), "remplug.plg")); err != nil {
		t.Fatalf("plg not moved to plugins-removed: %v", err)
	}
}

func TestVersionCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"6.11", "7.0.1", -1},
		{"7.0.1", "6.11", 1},
		{"7.0.1", "7.0.1", 0},
		{"6.12.6", "6.12", 1},
		{"6.11", "6.11.0", 0},
	}
	for _, c := range cases {
		if got := versionCompare(c.a, c.b); got != c.want {
			t.Errorf("versionCompare(%q,%q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}