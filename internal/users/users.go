// Package users manages Inraid/Unraid users: /boot/config/passwd is the
// source of truth (passwd(5) format), synced into /etc/passwd and the Samba
// password database.
package users

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// User is one account.
type User struct {
	Username string   `json:"username"`
	UID      int      `json:"uid"`
	GID      int      `json:"gid"`
	Groups   []string `json:"groups"`
	SMB      bool     `json:"smb"`
	Home     string   `json:"home"`
	Shell    string   `json:"shell"`
	Comment  string   `json:"comment"`
	Password string   `json:"-"` // only on create/update
}

// Manager owns the user database files.
type Manager struct {
	mu      sync.Mutex
	cfgDir  string
	etcPass string
}

// New creates the manager. cfgDir is /boot/config; etcPass is /etc/passwd.
func New(cfgDir string) *Manager {
	return &Manager{cfgDir: cfgDir, etcPass: "/etc/passwd"}
}

func (m *Manager) passwdPath() string { return filepath.Join(m.cfgDir, "passwd") }

// List returns all users from the flash passwd file.
func (m *Manager) List() ([]User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, err := os.Open(m.passwdPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []User
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, ":")
		if len(f) < 7 {
			continue
		}
		u := User{
			Username: f[0],
			Comment:  f[4],
			Home:     f[5],
			Shell:    f[6],
		}
		fmt.Sscanf(f[2], "%d", &u.UID)
		fmt.Sscanf(f[3], "%d", &u.GID)
		out = append(out, u)
	}
	return out, nil
}

// Add creates a user: flash passwd + /etc/passwd + smbpasswd.
func (m *Manager) Add(u User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u.Username == "" {
		return fmt.Errorf("username required")
	}
	uid := u.UID
	if uid == 0 {
		uid = nextUID(m)
	}
	if u.GID == 0 {
		u.GID = 100 // users group, Unraid default
	}
	if u.Home == "" {
		u.Home = "/mnt/user"
	}
	if u.Shell == "" {
		u.Shell = "/bin/bash"
	}
	line := fmt.Sprintf("%s:x:%d:%d:%s:%s:%s", u.Username, uid, u.GID, u.Comment, u.Home, u.Shell)
	if err := appendLine(m.passwdPath(), line); err != nil {
		return err
	}
	// Live system: append to /etc/passwd if not present.
	if data, err := os.ReadFile(m.etcPass); err == nil && !strings.Contains(string(data), u.Username+":") {
		if f, err := os.OpenFile(m.etcPass, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644); err == nil {
			f.WriteString(line + "\n")
			f.Close()
		}
	}
	if u.Password != "" && u.SMB {
		cmd := exec.Command("smbpasswd", "-a", "-u", u.Username)
		cmd.Stdin = strings.NewReader(u.Password + "\n" + u.Password + "\n")
		cmd.Run()
	}
	return nil
}

// Update changes password/shell/comment/smb flag.
func (m *Manager) Update(name string, u User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := m.passwdPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var out strings.Builder
	found := false
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 1 && f[0] == name {
			found = true
			uid, gid := f[2], f[3]
			home, shell := f[5], f[6]
			if u.Home != "" {
				home = u.Home
			}
			if u.Shell != "" {
				shell = u.Shell
			}
			comment := f[4]
			if u.Comment != "" {
				comment = u.Comment
			}
			out.WriteString(fmt.Sprintf("%s:x:%s:%s:%s:%s:%s\n", name, uid, gid, comment, home, shell))
			continue
		}
		out.WriteString(line + "\n")
	}
	if !found {
		return fmt.Errorf("user %q not found", name)
	}
	os.WriteFile(path, []byte(out.String()), 0600)
	if u.Password != "" && u.SMB {
		cmd := exec.Command("smbpasswd", "-u", name)
		cmd.Stdin = strings.NewReader(u.Password + "\n" + u.Password + "\n")
		cmd.Run()
	}
	return nil
}

// Delete removes a user from flash, /etc/passwd and smbpasswd.
func (m *Manager) Delete(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := m.passwdPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var out strings.Builder
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 1 && f[0] == name {
			continue
		}
		out.WriteString(line + "\n")
	}
	os.WriteFile(path, []byte(out.String()), 0600)
	exec.Command("userdel", "-r", name).Run()
	exec.Command("smbpasswd", "-x", name).Run()
	return nil
}

func nextUID(m *Manager) int {
	data, _ := os.ReadFile(m.passwdPath())
	max := 999
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 3 {
			var uid int
			fmt.Sscanf(f[2], "%d", &uid)
			if uid > max && uid < 60000 {
				max = uid
			}
		}
	}
	return max + 1
}

func appendLine(path, line string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line + "\n")
	return err
}