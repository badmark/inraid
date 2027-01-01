// Package plugins implements Inraid's Unraid-compatible plugin engine.
//
// It parses Unraid .plg files (XML with a DOCTYPE internal subset of custom
// entities), executes their FILE elements with the same semantics as Unraid's
// /usr/local/sbin/plugin script, and maintains the plugin registry:
//
//	/boot/config/plugins/<name>.plg     installed plugin definitions
//	/boot/config/plugins-error/         plugins whose install failed
//	/boot/config/plugins-removed/       plugins that were removed
//	/var/log/plugins/<name>.plg         symlink registry (tmpfs on Unraid,
//	                                    recreated by the boot sweep each boot)
//
// At boot, inraidd sweeps /boot/config/plugins/*.plg and installs any plugin
// that is not already registered — mirroring Unraid's rc.local, which runs
// `plugin install /boot/config/plugins/*.plg` on every boot.
package plugins

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Engine operates on an Unraid-style config tree.
type Engine struct {
	// Boot is the config root, e.g. /boot/config.
	Boot string
	// LogDir is the symlink registry dir, /var/log/plugins on Unraid.
	LogDir string
	// TmpDir holds downloaded plugin files pending check/update, like
	// Unraid's /tmp/plugins.
	TmpDir string
	// OSVersion is the Unraid-version string used for min/max gating.
	// Empty means no gating (the clone is not Unraid).
	OSVersion string
}

// New builds an engine rooted at cfgDir (/boot/config).
func New(cfgDir string) *Engine {
	return &Engine{
		Boot:   cfgDir,
		LogDir: "/var/log/plugins",
		TmpDir: "/tmp/plugins",
	}
}

// Paths.
func (e *Engine) PluginsDir() string { return filepath.Join(e.Boot, "plugins") }
func (e *Engine) ErrorDir() string   { return filepath.Join(e.Boot, "plugins-error") }
func (e *Engine) RemovedDir() string { return filepath.Join(e.Boot, "plugins-removed") }

// PLG is a parsed .plg file.
type PLG struct {
	XMLName   xml.Name `xml:"PLUGIN"`
	Name      string   `xml:"name,attr"`
	Author    string   `xml:"author,attr"`
	Version   string   `xml:"version,attr"`
	Min       string   `xml:"min,attr"`
	Max       string   `xml:"max,attr"`
	Launch    string   `xml:"launch,attr"`
	PluginURL string   `xml:"pluginURL,attr"`
	NoInstall string   `xml:"noInstall,attr"`
	Unraid    string   `xml:"Unraid,attr"`
	Changes   string   `xml:"CHANGES"`
	Files     []File   `xml:"FILE"`
}

// File is a FILE element of a .plg.
type File struct {
	Name   string `xml:"Name,attr"`
	Run    string `xml:"Run,attr"`
	Method string `xml:"Method,attr"`
	Mode   string `xml:"Mode,attr"`
	Min    string `xml:"Min,attr"`
	Max    string `xml:"Max,attr"`
	Type   string `xml:"Type,attr"`
	URL    string `xml:"URL"`
	MD5    string `xml:"MD5"`
	SHA256 string `xml:"SHA256"`
	Local  string `xml:"LOCAL"`
	Inline string `xml:"INLINE"`
}

// Info is the GUI/API view of a plugin.
type Info struct {
	File      string `json:"file"`      // basename, e.g. "gpustat.plg"
	Name      string `json:"name"`      // PLUGIN name attribute
	Author    string `json:"author"`
	Version   string `json:"version"`
	Min       string `json:"min,omitempty"`
	Launch    string `json:"launch,omitempty"`
	PluginURL string `json:"pluginURL,omitempty"`
	Changes   string `json:"changes,omitempty"`
	Installed bool   `json:"installed"` // registered in /var/log/plugins
	InError   bool   `json:"inError"`   // sitting in plugins-error/
	Path      string `json:"path,omitempty"`     // installed .plg location
	LinkTarget string `json:"linkTarget,omitempty"` // symlink target if registered
}

var entityRe = regexp.MustCompile(`(?s)<!ENTITY\s+([\w.\-]+)\s+"([^"]*)"\s*>`)

// Parse reads a .plg file, expanding DOCTYPE internal-subset entities the
// way libxml/simplexml does on Unraid, then unmarshals the PLUGIN element.
func Parse(path string) (*PLG, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	doc := expandEntities(string(raw))
	var p PLG
	if err := xml.Unmarshal([]byte(doc), &p); err != nil {
		return nil, fmt.Errorf("xml parse error: %w", err)
	}
	if p.XMLName.Local == "" {
		return nil, fmt.Errorf("not a plugin file (no PLUGIN element)")
	}
	return &p, nil
}

// ParseBytes parses .plg content from memory.
func ParseBytes(raw []byte) (*PLG, error) {
	doc := expandEntities(string(raw))
	var p PLG
	if err := xml.Unmarshal([]byte(doc), &p); err != nil {
		return nil, fmt.Errorf("xml parse error: %w", err)
	}
	if p.XMLName.Local == "" {
		return nil, fmt.Errorf("not a plugin file (no PLUGIN element)")
	}
	return &p, nil
}

// expandEntities extracts <!ENTITY name "value"> declarations from the DOCTYPE
// internal subset, strips the DOCTYPE (encoding/xml does not expand DTD
// entities), and substitutes &name; occurrences recursively. Predefined XML
// entities (&amp; &lt; &gt; &quot; &apos;) are left untouched for the parser.
func expandEntities(s string) string {
	entities := map[string]string{}
	for _, m := range entityRe.FindAllStringSubmatch(s, -1) {
		entities[m[1]] = m[2]
	}
	if len(entities) == 0 {
		return s
	}
	s = stripDoctype(s)
	for i := 0; i < 16; i++ {
		changed := false
		for k, v := range entities {
			if ns := strings.ReplaceAll(s, "&"+k+";", v); ns != s {
				s = ns
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return s
}

// stripDoctype removes the <!DOCTYPE ...> declaration, honoring a bracketed
// internal subset (which may contain '>' characters).
func stripDoctype(s string) string {
	i := strings.Index(s, "<!DOCTYPE")
	if i < 0 {
		return s
	}
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '[':
			depth++
		case ']':
			if depth > 0 {
				depth--
			}
		case '>':
			if depth == 0 {
				return s[:i] + strings.TrimLeft(s[j+1:], " \t\r\n")
			}
		}
	}
	return s[:i]
}

// List returns every plugin definition found in the plugins dir and the error
// dir, annotated with registry state.
func (e *Engine) List() ([]Info, error) {
	var out []Info
	seen := map[string]bool{}
	for _, dir := range []string{e.PluginsDir(), e.ErrorDir()} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".plg") {
				continue
			}
			path := filepath.Join(dir, ent.Name())
			info := Info{File: ent.Name(), Path: path, InError: dir == e.ErrorDir()}
			if p, err := Parse(path); err == nil {
				info.Name = p.Name
				info.Author = p.Author
				info.Version = p.Version
				info.Min = p.Min
				info.Launch = p.Launch
				info.PluginURL = p.PluginURL
				info.Changes = strings.TrimSpace(p.Changes)
			}
			if tgt, err := os.Readlink(filepath.Join(e.LogDir, ent.Name())); err == nil {
				info.Installed = true
				info.LinkTarget = tgt
			}
			out = append(out, info)
			seen[ent.Name()] = true
		}
	}
	// Registered plugins whose .plg is missing from the config dir still count.
	if links, err := os.ReadDir(e.LogDir); err == nil {
		for _, ent := range links {
			if !strings.HasSuffix(ent.Name(), ".plg") || seen[ent.Name()] {
				continue
			}
			lp := ent.Name()
			path, err := os.Readlink(filepath.Join(e.LogDir, lp))
			if err != nil {
				continue
			}
			info := Info{File: lp, Installed: true, LinkTarget: path, Path: path}
			if p, err := Parse(path); err == nil {
				info.Name, info.Author, info.Version = p.Name, p.Author, p.Version
				info.Launch, info.PluginURL = p.Launch, p.PluginURL
				info.Changes = strings.TrimSpace(p.Changes)
			}
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Installed != out[j].Installed {
			return out[i].Installed
		}
		return strings.ToLower(out[i].File) < strings.ToLower(out[j].File)
	})
	return out, nil
}

// Install installs a plugin from a local path or http(s) URL. It mirrors
// Unraid's `plugin install`: FILE elements are processed in order for the
// "install" method; on success the .plg is copied to the plugins dir and
// registered with a /var/log/plugins symlink. On failure a .plg that came from
// the plugins dir is moved to plugins-error/.
func (e *Engine) Install(src string, force bool) (*Info, error) {
	file := filepath.Base(strings.SplitN(src, "?", 2)[0])
	if !strings.HasSuffix(file, ".plg") {
		return nil, fmt.Errorf("%s is not a plg file", file)
	}
	pluginPath, err := e.stage(src, file)
	if err != nil {
		return nil, err
	}
	p, err := Parse(pluginPath)
	if err != nil {
		return nil, err
	}
	// Plugin-level min/max OS gating.
	if e.OSVersion != "" {
		if p.Min != "" && versionCompare(e.OSVersion, p.Min) < 0 {
			e.moveToError(pluginPath)
			return nil, fmt.Errorf("Unraid version too low, requires at least version %s", p.Min)
		}
		max := p.Max
		if max == "" {
			max = p.Unraid // Unraid falls back to the "Unraid" attribute
		}
		if max != "" && versionCompare(e.OSVersion, max) > 0 {
			e.moveToError(pluginPath)
			return nil, fmt.Errorf("Unraid version too high, requires at most version %s", max)
		}
	}
	// Re-install bookkeeping against the registry symlink.
	symlink := filepath.Join(e.LogDir, file)
	target := filepath.Join(e.PluginsDir(), file)
	if installed, err := os.Readlink(symlink); err == nil {
		if sameFile(installed, pluginPath) {
			return nil, fmt.Errorf("not re-installing same plugin")
		}
		if !force {
			cur, err1 := Parse(installed)
			newV := p.Version
			if err1 == nil && cur.Version != "" && newV != "" {
				if cmp := strings.Compare(newV, cur.Version); cmp < 0 {
					return nil, fmt.Errorf("not installing older version")
				} else if cmp == 0 {
					return nil, fmt.Errorf("not reinstalling same version")
				}
			}
		}
		if err := e.runFiles(p, "install", pluginPath); err != nil {
			e.moveToError(pluginPath)
			return nil, err
		}
		os.Remove(symlink)
	} else {
		if err := e.runFiles(p, "install", pluginPath); err != nil {
			e.moveToError(pluginPath)
			return nil, err
		}
	}
	// Register the successful install.
	if p.NoInstall == "" || p.NoInstall == "0" {
		if err := os.MkdirAll(e.PluginsDir(), 0o770); err != nil {
			return nil, fmt.Errorf("plugins dir: %w", err)
		}
		if !sameFile(pluginPath, target) {
			copyFile(pluginPath, target)
		}
		if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
			return nil, fmt.Errorf("registry dir %s: %w", e.LogDir, err)
		}
		os.Remove(symlink)
		if err := os.Symlink(target, symlink); err != nil {
			return nil, fmt.Errorf("symlink %s: %w", symlink, err)
		}
		log.Printf("plugin: %s installed", file)
	}
	return &Info{
		File: file, Name: p.Name, Author: p.Author, Version: p.Version,
		Min: p.Min, Launch: p.Launch, PluginURL: p.PluginURL,
		Changes: strings.TrimSpace(p.Changes),
		Installed: true, Path: target, LinkTarget: target,
	}, nil
}

// stage resolves src (path or URL) to a local .plg file path.
func (e *Engine) stage(src, file string) (string, error) {
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		os.MkdirAll(e.TmpDir, 0o755)
		dst := filepath.Join(e.TmpDir, file)
		if err := download(src, dst); err != nil {
			return "", err
		}
		return dst, nil
	}
	abs, err := filepath.Abs(src)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(abs); err != nil {
		return "", fmt.Errorf("plugin file not found: %s", src)
	}
	return abs, nil
}

// Remove uninstalls a plugin: runs the remove-method FILE elements, drops the
// registry symlink, and moves the .plg to plugins-removed/.
func (e *Engine) Remove(file string) error {
	file = filepath.Base(file)
	symlink := filepath.Join(e.LogDir, file)
	installed, err := os.Readlink(symlink)
	var plgPath string
	if err == nil {
		plgPath = installed
		os.Remove(symlink)
		os.Remove(filepath.Join(e.TmpDir, file))
	} else {
		// Not registered: still try to remove the definition file itself.
		candidate := filepath.Join(e.PluginsDir(), file)
		if _, err := os.Stat(candidate); err == nil {
			plgPath = candidate
		}
	}
	if plgPath == "" {
		return fmt.Errorf("%s not installed", file)
	}
	if p, err := Parse(plgPath); err == nil {
		if err := e.runFiles(p, "remove", plgPath); err != nil {
			// Restore the symlink, like Unraid does on remove failure.
			if _, statErr := os.Stat(plgPath); statErr == nil {
				os.MkdirAll(e.LogDir, 0o755)
				os.Symlink(plgPath, symlink)
			}
			return err
		}
	}
	os.MkdirAll(e.RemovedDir(), 0o770)
	os.Rename(plgPath, filepath.Join(e.RemovedDir(), file))
	log.Printf("plugin: %s removed", file)
	return nil
}

// Check downloads the plugin's pluginURL and reports the latest version.
func (e *Engine) Check(file string) (latest string, installedVersion string, err error) {
	file = filepath.Base(file)
	symlink := filepath.Join(e.LogDir, file)
	installed, err := os.Readlink(symlink)
	if err != nil {
		return "", "", fmt.Errorf("%s not installed", file)
	}
	p, err := Parse(installed)
	if err != nil {
		return "", "", err
	}
	installedVersion = p.Version
	if p.PluginURL == "" {
		return "", installedVersion, fmt.Errorf("plugin has no pluginURL")
	}
	os.MkdirAll(e.TmpDir, 0o755)
	dst := filepath.Join(e.TmpDir, file)
	if err := download(p.PluginURL, dst); err != nil {
		// Try the .cdn-stripped variant like Unraid.
		if err2 := download(strings.ReplaceAll(p.PluginURL, ".cdn", ""), dst); err2 != nil {
			return "", installedVersion, err
		}
	}
	latestPlg, err := Parse(dst)
	if err != nil {
		return "", installedVersion, err
	}
	return latestPlg.Version, installedVersion, nil
}

// Update refreshes an installed plugin to the version at its pluginURL.
func (e *Engine) Update(file string) (*Info, error) {
	file = filepath.Base(file)
	symlink := filepath.Join(e.LogDir, file)
	installed, err := os.Readlink(symlink)
	if err != nil {
		return nil, fmt.Errorf("%s not installed", file)
	}
	cur, err := Parse(installed)
	if err != nil {
		return nil, err
	}
	if cur.PluginURL == "" {
		return nil, fmt.Errorf("plugin has no pluginURL")
	}
	os.MkdirAll(e.TmpDir, 0o755)
	dst := filepath.Join(e.TmpDir, file)
	if err := download(cur.PluginURL, dst); err != nil {
		if err2 := download(strings.ReplaceAll(cur.PluginURL, ".cdn", ""), dst); err2 != nil {
			return nil, err
		}
	}
	newPlg, err := Parse(dst)
	if err != nil {
		return nil, err
	}
	if newPlg.Version == cur.Version {
		return nil, fmt.Errorf("not reinstalling same version")
	}
	// Install the new definition; on success replace the registered copy.
	if err := e.runFiles(newPlg, "install", dst); err != nil {
		return nil, err
	}
	os.Remove(symlink)
	target := filepath.Join(e.PluginsDir(), file)
	os.MkdirAll(e.PluginsDir(), 0o770)
	copyFile(dst, target)
	if err := os.Symlink(target, symlink); err != nil {
		return nil, err
	}
	log.Printf("plugin: %s updated to %s", file, newPlg.Version)
	return &Info{
		File: file, Name: newPlg.Name, Author: newPlg.Author, Version: newPlg.Version,
		Launch: newPlg.Launch, PluginURL: newPlg.PluginURL,
		Installed: true, Path: target, LinkTarget: target,
	}, nil
}

// SweepResult records what the boot sweep did with one .plg.
type SweepResult struct {
	File   string `json:"file"`
	Action string `json:"action"` // installed, skipped, error
	Err    string `json:"error,omitempty"`
}

// BootSweep installs every unregistered .plg in the plugins dir, mirroring
// Unraid's rc.local `plugin install /boot/config/plugins/*.plg` on boot.
func (e *Engine) BootSweep() []SweepResult {
	entries, err := os.ReadDir(e.PluginsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		log.Printf("plugin boot sweep: %v", err)
		return nil
	}
	var results []SweepResult
	names := []string{}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".plg") {
			names = append(names, ent.Name())
		}
	}
	sort.Strings(names)
	for _, file := range names {
		plgPath := filepath.Join(e.PluginsDir(), file)
		symlink := filepath.Join(e.LogDir, file)
		if tgt, err := os.Readlink(symlink); err == nil && sameFile(tgt, plgPath) {
			results = append(results, SweepResult{File: file, Action: "skipped"})
			continue
		}
		if _, err := e.Install(plgPath, false); err != nil {
			results = append(results, SweepResult{File: file, Action: "error", Err: err.Error()})
		} else {
			results = append(results, SweepResult{File: file, Action: "installed"})
		}
	}
	return results
}

// runFiles processes the FILE elements of a .plg for one method, mirroring
// Unraid's plugin() function.
func (e *Engine) runFiles(p *PLG, method, pluginPath string) error {
	for _, f := range p.Files {
		if f.Method != "" {
			if !methodListed(f.Method, method) {
				continue
			}
		} else if method != "install" {
			continue
		}
		// Per-file OS version gating.
		if e.OSVersion != "" {
			if f.Min != "" && versionCompare(e.OSVersion, f.Min) < 0 {
				log.Printf("plugin: skipping %s - version too low", filepath.Base(f.Name))
				continue
			}
			if f.Max != "" && versionCompare(e.OSVersion, f.Max) > 0 {
				log.Printf("plugin: skipping %s - version too high", filepath.Base(f.Name))
				continue
			}
		}
		name := f.Name
		if name != "" {
			if err := e.processFile(f, name); err != nil {
				return err
			}
		}
		if f.Run != "" {
			var cmd string
			switch {
			case name != "":
				cmd = f.Run + " " + name
			case f.Local != "":
				cmd = f.Run + " " + f.Local
			case f.Inline != "":
				// Anonymous inline script runs from /tmp/inline.sh.
				anon := "/tmp/inline.sh"
				os.WriteFile(anon, []byte(f.Inline), 0o755)
				cmd = f.Run + " " + anon
				defer os.Remove(anon)
			default:
				continue
			}
			log.Printf("plugin: running: %s", cmd)
			out, err := exec.Command("sh", "-c", cmd).CombinedOutput()
			if len(out) > 0 {
				log.Printf("plugin: %s", strings.TrimRight(string(out), "\n"))
			}
			if err != nil {
				return fmt.Errorf("run failed: '%s' returned %v: %s", f.Run, err, strings.TrimSpace(string(out)))
			}
		}
	}
	return nil
}

// processFile creates (or verifies) one named FILE.
func (e *Engine) processFile(f File, name string) error {
	if dir := filepath.Dir(name); dir != "." && dir != "/" {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			if err := os.MkdirAll(dir, 0o770); err != nil {
				return fmt.Errorf("unable to create parent directory for %s: %w", name, err)
			}
		}
	}
	// Existing file: verify hash, delete on mismatch, else keep as-is.
	if _, err := os.Stat(name); err == nil {
		if f.SHA256 != "" {
			sum, err := hashFile("sha256", name)
			if err != nil || sum != f.SHA256 {
				os.Remove(name)
			}
		} else if f.MD5 != "" {
			sum, err := hashFile("md5", name)
			if err != nil || sum != f.MD5 {
				os.Remove(name)
			}
		}
	}
	if _, err := os.Stat(name); os.IsNotExist(err) {
		switch {
		case f.Local != "":
			log.Printf("plugin: creating: %s - copying LOCAL file %s", name, f.Local)
			if err := copyFile(f.Local, name); err != nil {
				return fmt.Errorf("unable to copy LOCAL file: %s: %w", name, err)
			}
		case f.Inline != "":
			log.Printf("plugin: creating: %s - from INLINE content", name)
			contents := strings.TrimSpace(f.Inline) + "\n"
			if f.Type == "base64" {
				dec, err := decodeBase64(contents)
				if err != nil {
					return fmt.Errorf("unable to decode inline base64: %s", name)
				}
				contents = dec
			}
			mode := os.FileMode(0o644)
			if f.Run != "" || f.Mode != "" {
				mode = 0o755
			}
			if err := os.WriteFile(name, []byte(contents), mode); err != nil {
				return fmt.Errorf("unable to create file: %s: %w", name, err)
			}
		case f.URL != "":
			log.Printf("plugin: creating: %s - downloading from URL %s", name, f.URL)
			if err := download(f.URL, name); err != nil {
				if err2 := download(strings.ReplaceAll(f.URL, ".cdn", ""), name); err2 != nil {
					os.Remove(name)
					return fmt.Errorf("%s download failure: %w", filepath.Base(f.URL), err)
				}
			}
			if f.SHA256 != "" {
				sum, err := hashFile("sha256", name)
				if err != nil || sum != f.SHA256 {
					os.Remove(name)
					return fmt.Errorf("bad file SHA256: %s", name)
				}
			} else if f.MD5 != "" {
				sum, err := hashFile("md5", name)
				if err != nil || sum != f.MD5 {
					os.Remove(name)
					return fmt.Errorf("bad file MD5: %s", name)
				}
			}
		}
	}
	if f.Mode != "" {
		mode, err := strconv.ParseInt(f.Mode, 8, 32)
		if err != nil {
			return fmt.Errorf("bad Mode %q on %s", f.Mode, name)
		}
		if err := os.Chmod(name, os.FileMode(mode)); err != nil {
			return fmt.Errorf("chmod failure: %s: %w", name, err)
		}
	}
	return nil
}

func (e *Engine) moveToError(pluginPath string) {
	if filepath.Dir(pluginPath) != e.PluginsDir() {
		return
	}
	os.MkdirAll(e.ErrorDir(), 0o770)
	os.Rename(pluginPath, filepath.Join(e.ErrorDir(), filepath.Base(pluginPath)))
}

func methodListed(methods, want string) bool {
	for _, m := range strings.Split(methods, " ") {
		if m == want {
			return true
		}
	}
	return false
}

func hashFile(algo, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	if algo == "sha256" {
		h = sha256.New()
	}
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func decodeBase64(s string) (string, error) {
	clean := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' {
			return -1
		}
		return r
	}, s)
	b, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	os.MkdirAll(filepath.Dir(dst), 0o770)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func download(rawurl, dst string) error {
	u, err := url.Parse(rawurl)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(u.String())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp := dst + ".download"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, resp.Body)
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if n == 0 {
		os.Remove(tmp)
		return fmt.Errorf("zero-length file")
	}
	return os.Rename(tmp, dst)
}

func sameFile(a, b string) bool {
	ai, err1 := filepath.Abs(a)
	bi, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return ai == bi
}

// versionCompare compares dotted version strings ("7.0.1" vs "6.11").
func versionCompare(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y string
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		xi, errx := strconv.Atoi(strings.TrimSpace(x))
		yi, erry := strconv.Atoi(strings.TrimSpace(y))
		// A missing component compares as 0, like PHP's version_compare.
		if errx != nil && x == "" {
			xi, errx = 0, nil
		}
		if erry != nil && y == "" {
			yi, erry = 0, nil
		}
		if errx == nil && erry == nil {
			if xi != yi {
				if xi < yi {
					return -1
				}
				return 1
			}
			continue
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}