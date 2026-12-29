// Package shares manages Inraid user shares: Unraid-compatible share.cfg
// parsing, /mnt/user/<share> union mounts (via internal/userfs), Samba
// share generation, and NFS exports.
package shares

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"inraid/internal/config"
	"inraid/internal/userfs"

	"github.com/hanwen/go-fuse/v2/fuse"
)

// Share is one user share.
type Share struct {
	Name     string   `json:"name"`
	Disk     string   `json:"disk"` // "auto", "diskN", "cache", "none", or comma list
	SMB      bool     `json:"smb"`
	NFS      bool     `json:"nfs"`
	Export   string   `json:"export"` // "*" or CIDR/host list
	Comment  string   `json:"comment"`
	Cache    bool     `json:"cache"`
	Includes []string `json:"includes"`
	Excludes []string `json:"excludes"`
	Used     int64    `json:"used"`
	Free     int64    `json:"free"`
	Size     int64    `json:"size"`
	Protect  string   `json:"protect,omitempty"`
	SyncType string   `json:"syncType,omitempty"`
}

// Manager owns share.cfg and the live mounts.
type Manager struct {
	mu     sync.Mutex
	cfg    *config.File
	cfgDir string
	mounts map[string]*fuse.Server // share name -> live union mount
	// DiskSource resolves share name -> ordered backend dirs. Provided by
	// the array layer so "auto" can follow live disk state.
	DiskSource func() []string
	CacheDir   string
	// UserDir is where user shares are union-mounted (Unraid: /mnt/user).
	// Empty defaults to /mnt/user.
	UserDir string
}

// userDir returns the effective user-share mount root.
func (m *Manager) userDir() string {
	if m.UserDir != "" {
		return m.UserDir
	}
	return "/mnt/user"
}

// New loads share.cfg from cfgDir.
func New(cfgDir string) (*Manager, error) {
	cfg, err := config.LoadDir(cfgDir, "share")
	if err != nil {
		return nil, err
	}
	return &Manager{cfg: cfg, cfgDir: cfgDir, mounts: make(map[string]*fuse.Server)}, nil
}

// List returns all user shares. Unraid 7 stores each share in its own
// file: <cfgDir>/shares/<name>.cfg. Older layouts (share.cfg with
// shareName.N / bare keys) are still supported as a fallback.
func (m *Manager) List() []*Share {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked()
}

// listLocked returns all user shares. Caller holds m.mu.
func (m *Manager) listLocked() []*Share {
	// Unraid 7 per-share files.
	entries, err := os.ReadDir(filepath.Join(m.cfgDir, "shares"))
	if err == nil {
		var out []*Share
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".cfg") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".cfg")
			f, err := config.Load(filepath.Join(m.cfgDir, "shares", e.Name()))
			if err != nil {
				continue
			}
			s := &Share{
				Name:    name,
				Disk:    f.Get("shareDisk", "auto"),
				Comment: f.Get("shareComment", ""),
				Cache:   f.Get("shareUseCache", "no") == "yes",
			}
			exp := f.Get("shareExport", "-")
			s.SMB = exp != "" && exp != "-" && exp != "no"
			s.Export = exp
			nfs := f.Get("shareExportNFS", "")
			s.NFS = nfs != "" && nfs != "-" && nfs != "no"
			if inc := f.Get("shareInclude", ""); inc != "" {
				s.Includes = strings.Fields(inc)
			}
			if exc := f.Get("shareExclude", ""); exc != "" {
				s.Excludes = strings.Fields(exc)
			}
			out = append(out, s)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out
	}
	// Legacy: share.cfg with numbered or bare keys.
	var out []*Share
	nums := m.cfg.NumberedKeys("shareDisk")
	if len(nums) == 0 && m.cfg.Has("shareDisk") {
		s := &Share{
			Name:    m.cfg.Get("shareName", "share1"),
			Disk:    m.cfg.Get("shareDisk", "auto"),
			SMB:     m.cfg.Bool("shareSMBEnabled", true),
			NFS:     m.cfg.Bool("shareNFSEnabled", true),
			Export:  m.cfg.Get("shareExport", "*"),
			Comment: m.cfg.Get("shareComment", ""),
			Cache:   m.cfg.Bool("shareCacheEnabled", true),
		}
		out = append(out, s)
		return out
	}
	for _, n := range nums {
		s := &Share{
			Name:    m.cfg.Get(fmt.Sprintf("shareName.%d", n), fmt.Sprintf("share%d", n)),
			Disk:    m.cfg.Get(fmt.Sprintf("shareDisk.%d", n), "auto"),
			SMB:     m.cfg.Bool(fmt.Sprintf("shareSMBEnabled.%d", n), m.cfg.Bool("shareSMBEnabled", true)),
			NFS:     m.cfg.Bool(fmt.Sprintf("shareNFSEnabled.%d", n), m.cfg.Bool("shareNFSEnabled", true)),
			Export:  m.cfg.Get(fmt.Sprintf("shareExport.%d", n), "*"),
			Comment: m.cfg.Get(fmt.Sprintf("shareComment.%d", n), ""),
			Cache:   m.cfg.Bool(fmt.Sprintf("shareCacheEnabled.%d", n), true),
		}
		if inc := m.cfg.Get(fmt.Sprintf("shareUserInclude.%d", n), ""); inc != "" {
			s.Includes = strings.Split(inc, " ")
		}
		if exc := m.cfg.Get(fmt.Sprintf("shareUserExclude.%d", n), ""); exc != "" {
			s.Excludes = strings.Split(exc, " ")
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Add creates or updates a share and applies it live. Unraid 7 format:
// one file per share at <cfgDir>/shares/<name>.cfg.
func (m *Manager) Add(s *Share) error {
	if s.Name == "" {
		return fmt.Errorf("share name required")
	}
	if err := m.addLocked(s); err != nil {
		return err
	}
	return m.applyShare(s)
}

// addLocked writes the share cfg files. Caller must not hold m.mu.
func (m *Manager) addLocked(s *Share) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir := filepath.Join(m.cfgDir, "shares")
	os.MkdirAll(dir, 0755)
	f, err := config.Load(filepath.Join(dir, s.Name+".cfg"))
	if err != nil {
		return err
	}
	disk := s.Disk
	if disk == "" {
		disk = "auto"
	}
	exp := s.Export
	if exp == "" {
		if s.SMB {
			exp = "e"
		} else {
			exp = "-"
		}
	}
	f.Set("shareComment", s.Comment)
	f.Set("shareDisk", disk)
	f.Set("shareUseCache", yesno(s.Cache))
	f.Set("shareExport", exp)
	if s.NFS {
		f.Set("shareExportNFS", "e")
	} else {
		f.Set("shareExportNFS", "-")
	}
	if len(s.Includes) > 0 {
		f.Set("shareInclude", strings.Join(s.Includes, " "))
	}
	if len(s.Excludes) > 0 {
		f.Set("shareExclude", strings.Join(s.Excludes, " "))
	}
	if err := f.Save(); err != nil {
		return err
	}
	// Keep legacy share.cfg in sync for the first share.
	if m.cfg.Has("shareDisk") {
		m.cfg.Set("shareSMBEnabled", yesno(s.SMB))
		m.cfg.Set("shareNFSEnabled", yesno(s.NFS))
		m.cfg.Save()
	}
	return nil
}

// Delete removes a share.
func (m *Manager) Delete(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := filepath.Join(m.cfgDir, "shares", name+".cfg")
	if _, err := os.Stat(path); err == nil {
		os.Remove(path)
		m.unmountLocked(name)
		return nil
	}
	for _, n := range m.cfg.NumberedKeys("shareDisk") {
		if m.cfg.Get(fmt.Sprintf("shareName.%d", n), "") == name {
			m.cfg.Del(fmt.Sprintf("shareName.%d", n))
			m.cfg.Del(fmt.Sprintf("shareDisk.%d", n))
			m.cfg.Del(fmt.Sprintf("shareSMBEnabled.%d", n))
			m.cfg.Del(fmt.Sprintf("shareNFSEnabled.%d", n))
			m.cfg.Del(fmt.Sprintf("shareExport.%d", n))
			m.cfg.Del(fmt.Sprintf("shareComment.%d", n))
			m.cfg.Save()
			m.unmountLocked(name)
			return nil
		}
	}
	return fmt.Errorf("share %q not found", name)
}

// MountAll (re)mounts every share's union filesystem at /mnt/user/<name>.
func (m *Manager) MountAll() {
	for _, s := range m.List() {
		_ = m.applyShare(s)
	}
}

// UnmountAll tears down all user-share mounts.
func (m *Manager) UnmountAll() {
	m.mu.Lock()
	names := make([]string, 0, len(m.mounts))
	for n := range m.mounts {
		names = append(names, n)
	}
	m.mounts = make(map[string]*fuse.Server)
	m.mu.Unlock()
	for _, n := range names {
		userfs.Unmount(m.mountServer(n))
	}
}

// unmountLocked tears down one share's union mount. Caller holds m.mu.
func (m *Manager) unmountLocked(name string) {
	srv := m.mountServer(name)
	delete(m.mounts, name)
	if srv != nil {
		userfs.Unmount(srv)
	}
}

func (m *Manager) mountServer(name string) *fuse.Server {
	srv, ok := m.mounts[name]
	if !ok {
		return nil
	}
	return srv
}

// applyShare mounts one share and regenerates SMB/NFS config. Takes the
// manager lock for its duration.
func (m *Manager) applyShare(s *Share) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.writeSMB()
	m.writeNFS()

	mpt := filepath.Join(m.userDir(), s.Name)
	if err := os.MkdirAll(mpt, 0755); err != nil {
		return err
	}
	// Backends in priority order.
	var dirs []string
	if m.DiskSource != nil {
		for _, d := range m.DiskSource() {
			cand := filepath.Join(d, s.Name)
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				dirs = append(dirs, cand)
			}
		}
	}
	if len(dirs) == 0 {
		// No backing dirs yet: mount an empty backend so the path exists.
		empty := filepath.Join(m.userDir(), ".inraid-empty", s.Name)
		os.MkdirAll(empty, 0755)
		dirs = append(dirs, empty)
	}
	// Tear down previous mount if present.
	m.unmountLocked(s.Name)
	srv, err := userfs.Mount(mpt, dirs)
	if err != nil {
		// The share config is already persisted; a failed union mount
		// (e.g. no /dev/fuse) must not fail the API — it will be retried
		// on the next array start / MountAll.
		log.Printf("shares: mount %s failed: %v", s.Name, err)
		return nil
	}
	m.mounts[s.Name] = srv
	return nil
}

func yesno(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// writeSMB regenerates the Inraid SMB share section and writes it to both
// Unraid's persistent include (/boot/config/smb-extra.conf) and the local
// smb.conf.d drop-in. Caller holds m.mu.
func (m *Manager) writeSMB() {
	var b strings.Builder
	b.WriteString("# Inraid user shares\n")
	for _, s := range m.listLocked() {
		if !s.SMB {
			continue
		}
		fmt.Fprintf(&b, "\n[%s]\n   path = %s/%s\n   comment = %s\n   browseable = yes\n   guest ok = yes\n   read only = no\n   create mask = 0666\n   directory mask = 0777\n   available = yes\n", s.Name, m.userDir(), s.Name, orDash(s.Comment))
	}
	data := []byte(b.String())
	// Unraid includes this from /boot/config so it survives reboots.
	os.WriteFile(filepath.Join(m.cfgDir, "smb-extra.conf"), data, 0644)
	path := "/etc/samba/smb.conf.d/inraid.conf"
	os.MkdirAll(filepath.Dir(path), 0755)
	os.WriteFile(path, data, 0644)
}

// writeNFS regenerates /etc/exports.d/inraid.exports and re-exports.
// Caller holds m.mu.
func (m *Manager) writeNFS() {
	os.MkdirAll("/etc/exports.d", 0755)
	var b strings.Builder
	for _, sh := range m.listLocked() {
		if !sh.NFS {
			continue
		}
		// Unraid's shareExportNFS "e" means export to everyone; "-" here
		// (SMB-only export flag) still means open NFS export. Any other
		// shareExport value is a literal client list.
		client := sh.Export
		if client == "" || client == "-" || client == "e" || client == "*" {
			client = "*"
		}
		opts := "(sec=sys,rw,insecure,async,no_subtree_check,no_root_squash,anongid=1000,anonuid=1000)"
		fmt.Fprintf(&b, "%s/%s %s%s\n", m.userDir(), sh.Name, client, opts)
	}
	os.WriteFile("/etc/exports.d/inraid.exports", []byte(b.String()), 0644)
	exec.Command("exportfs", "-ra").Run()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
