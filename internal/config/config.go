// Package config implements Unraid-compatible .cfg file handling.
//
// Unraid stores all persistent settings in plain-text cfg files under
// /boot/config (disk.cfg, share.cfg, docker.cfg, users.cfg, ...). Each
// line is `key="value"`. Inraid reads and writes the exact same files and
// keys so an existing Unraid flash drive can be handed to Inraid as-is.
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// File is an ordered, in-memory cfg file.
type File struct {
	mu      sync.RWMutex
	path    string
	keys    []string            // ordered key list
	values  map[string]string   // key -> value
	prefix  string              // comment line written on save ("# Generated settings:")
	overlay bool                // write-through mode flag (unused, kept for parity)
}

// Load reads a cfg file. A missing file yields an empty File rooted at path.
func Load(path string) (*File, error) {
	f := &File{
		path:   path,
		values: make(map[string]string),
		prefix: "# Generated settings:",
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return f, nil
		}
		return nil, err
	}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		val = strings.Trim(val, "\"")
		if _, exists := f.values[key]; !exists {
			f.keys = append(f.keys, key)
		}
		f.values[key] = val
	}
	return f, nil
}

// LoadDir loads <dir>/<name>.cfg.
func LoadDir(dir, name string) (*File, error) {
	return Load(filepath.Join(dir, name+".cfg"))
}

// Save atomically writes the file back in Unraid format.
func (f *File) Save() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	b.WriteString(f.prefix + "\n")
	for _, k := range f.keys {
		v := f.values[k]
		if strings.ContainsAny(v, " \t") {
			b.WriteString(fmt.Sprintf("%s=\"%s\"\n", k, v))
		} else {
			b.WriteString(fmt.Sprintf("%s=%s\n", k, v))
		}
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}

// Path returns the backing file path.
func (f *File) Path() string { return f.path }

// Get returns the value for key, or def if unset.
func (f *File) Get(key, def string) string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if v, ok := f.values[key]; ok {
		return v
	}
	return def
}

// Has reports whether key exists.
func (f *File) Has(key string) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	_, ok := f.values[key]
	return ok
}

// Set stores key (appending if new) and marks the file dirty.
func (f *File) Set(key, val string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.values[key]; !exists {
		f.keys = append(f.keys, key)
	}
	f.values[key] = val
}

// Del removes a key.
func (f *File) Del(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.values[key]; !ok {
		return
	}
	delete(f.values, key)
	for i, k := range f.keys {
		if k == key {
			f.keys = append(f.keys[:i], f.keys[i+1:]...)
			break
		}
	}
}

// Keys returns all keys in file order.
func (f *File) Keys() []string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]string, len(f.keys))
	copy(out, f.keys)
	return out
}

// All returns a copy of the whole map.
func (f *File) All() map[string]string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make(map[string]string, len(f.values))
	for k, v := range f.values {
		out[k] = v
	}
	return out
}

// Int returns the value for key parsed as int.
func (f *File) Int(key string, def int) int {
	if v := f.Get(key, ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// Bool returns the value for key as bool ("yes"/"true"/"1"/"on" -> true).
func (f *File) Bool(key string, def bool) bool {
	switch strings.ToLower(f.Get(key, "")) {
	case "yes", "true", "1", "on":
		return true
	case "no", "false", "0", "off":
		return false
	}
	return def
}

// NumberedKeys returns the numeric suffixes present for a key prefix,
// e.g. diskFsType.1 -> [1]. Unraid cfg files index per-disk keys with .N.
func (f *File) NumberedKeys(prefix string) []int {
	p := prefix + "."
	var nums []int
	seen := make(map[int]bool)
	for _, k := range f.Keys() {
		if !strings.HasPrefix(k, p) {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(k, p)); err == nil && !seen[n] {
			seen[n] = true
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	return nums
}

// Dir is a helper holding a config directory (normally /boot/config).
type Dir struct {
	Path  string
	mu    sync.Mutex
	files map[string]*File
}

// NewDir opens (or creates) a config directory.
func NewDir(path string) (*Dir, error) {
	if err := os.MkdirAll(path, 0755); err != nil {
		return nil, err
	}
	return &Dir{Path: path, files: make(map[string]*File)}, nil
}

// Get loads (once) and returns cfg file <name>.cfg in the directory.
func (d *Dir) Get(name string) (*File, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if f, ok := d.files[name]; ok {
		return f, nil
	}
	f, err := LoadDir(d.Path, name)
	if err != nil {
		return nil, err
	}
	d.files[name] = f
	return f, nil
}