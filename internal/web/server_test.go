package web

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// newTestServer builds a Server over a copy of the captured Unraid 7 config
// (testdata/) and serves it via httptest. User shares mount under the temp
// dir instead of /mnt/user.
func newTestServer(t *testing.T) (*Server, string, *httptestServer) {
	t.Helper()
	cfgDir := t.TempDir()
	filepath.WalkDir("testdata", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel("testdata", p)
		dst := filepath.Join(cfgDir, rel)
		os.MkdirAll(filepath.Dir(dst), 0755)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0644)
	})
	srv, err := New(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	srv.sh.UserDir = filepath.Join(cfgDir, "user")
	hs := startTestServer(srv)
	return srv, cfgDir, hs
}

type httptestServer struct {
	url string
	c   *http.Client
}

func (h *httptestServer) do(method, path string, body any) (*http.Response, []byte) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, h.url+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.c.Do(req)
	if err != nil {
		return nil, nil
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, b
}

func (h *httptestServer) wsURL(path string) string {
	return "ws://" + strings.TrimPrefix(h.url, "http://") + path
}

func (h *httptestServer) login(t *testing.T) string {
	t.Helper()
	resp, b := h.do("POST", "/api/v1/login", map[string]string{"username": "admin", "password": ""})
	if resp.StatusCode != 200 {
		t.Fatalf("login: %d %s", resp.StatusCode, b)
	}
	u, _ := url.Parse(h.url)
	for _, c := range h.c.Jar.Cookies(u) {
		if c.Name == "inraid_session" {
			return c.Value
		}
	}
	t.Fatal("no session cookie")
	return ""
}

func startTestServer(srv *Server) *httptestServer {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	hs := &http.Server{Handler: srv.routes()}
	go hs.Serve(ln)
	jar, _ := cookiejar.New(nil)
	return &httptestServer{
		url: "http://" + ln.Addr().String(),
		c:   &http.Client{Jar: jar, Timeout: 10 * time.Second},
	}
}

func TestPing(t *testing.T) {
	_, _, h := newTestServer(t)
	resp, b := h.do("GET", "/api/v1/system/ping", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "pong") {
		t.Fatalf("ping: %d %s", resp.StatusCode, b)
	}
}

func TestAuthRequired(t *testing.T) {
	_, _, h := newTestServer(t)
	resp, _ := h.do("GET", "/api/v1/array", nil)
	if resp.StatusCode != 401 {
		t.Fatalf("unauthenticated array: %d", resp.StatusCode)
	}
	tok := h.login(t)
	resp, b := h.do("GET", "/api/v1/array", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("authenticated array: %d %s", resp.StatusCode, b)
	}
	var info struct {
		State string `json:"state"`
	}
	json.Unmarshal(b, &info)
	if info.State != "STOPPED" {
		t.Errorf("array state = %q, want STOPPED (test array not started)", info.State)
	}
	// Token header auth on a fresh client without cookies.
	c := &http.Client{Timeout: 5 * time.Second}
	req, _ := http.NewRequest("GET", h.url+"/api/v1/shares", nil)
	req.Header.Set("X-Inraid-Token", tok)
	r2, err := c.Do(req)
	if err != nil || r2.StatusCode != 200 {
		t.Fatalf("token header auth failed: %v", err)
	}
}

func TestSharesCRUD(t *testing.T) {
	_, cfgDir, h := newTestServer(t)
	h.login(t)

	// Captured Unraid 7 shares must all be listed.
	resp, b := h.do("GET", "/api/v1/shares", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("list shares: %d", resp.StatusCode)
	}
	var shares []struct {
		Name string `json:"name"`
	}
	json.Unmarshal(b, &shares)
	names := map[string]bool{}
	for _, s := range shares {
		names[s.Name] = true
	}
	for _, want := range []string{"Movies", "Music", "appdata", "ISOs", "Proxmox"} {
		if !names[want] {
			t.Errorf("share %q missing from list (got %v)", want, names)
		}
	}

	// Create.
	resp, b = h.do("POST", "/api/v1/shares", map[string]any{
		"name": "testshare", "smb": true, "nfs": true, "comment": "e2e test",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("create share: %d %s", resp.StatusCode, b)
	}
	cfg, err := os.ReadFile(filepath.Join(cfgDir, "shares", "testshare.cfg"))
	if err != nil {
		t.Fatal(err)
	}
	// Save quotes only values containing whitespace.
	for _, want := range []string{"shareDisk=auto", `shareComment="e2e test"`, "shareExport=e", "shareExportNFS=e"} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("testshare.cfg missing %s:\n%s", want, cfg)
		}
	}
	// smb-extra.conf (Unraid persistent SMB include) must list the share.
	smb, err := os.ReadFile(filepath.Join(cfgDir, "smb-extra.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(smb), "[testshare]") {
		t.Errorf("smb-extra.conf missing [testshare]:\n%s", smb)
	}

	// Update.
	resp, b = h.do("PUT", "/api/v1/shares/testshare", map[string]any{
		"name": "testshare", "smb": true, "nfs": false, "comment": "updated",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("update share: %d %s", resp.StatusCode, b)
	}
	cfg, _ = os.ReadFile(filepath.Join(cfgDir, "shares", "testshare.cfg"))
	if !strings.Contains(string(cfg), "shareComment=updated") || !strings.Contains(string(cfg), "shareExportNFS=-") {
		t.Errorf("after update:\n%s", cfg)
	}

	// Delete.
	resp, b = h.do("DELETE", "/api/v1/shares/testshare", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("delete share: %d %s", resp.StatusCode, b)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "shares", "testshare.cfg")); !os.IsNotExist(err) {
		t.Error("testshare.cfg still exists after delete")
	}
}

func TestUsersCRUD(t *testing.T) {
	_, cfgDir, h := newTestServer(t)
	h.login(t)

	resp, b := h.do("GET", "/api/v1/users", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("list users: %d", resp.StatusCode)
	}
	if !strings.Contains(string(b), `"root"`) || !strings.Contains(string(b), `"mark"`) {
		t.Errorf("captured passwd users missing:\n%s", b)
	}

	resp, b = h.do("POST", "/api/v1/users", map[string]any{
		"username": "e2euser", "comment": "E2E", "smb": false,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("add user: %d %s", resp.StatusCode, b)
	}
	passwd, _ := os.ReadFile(filepath.Join(cfgDir, "passwd"))
	if !strings.Contains(string(passwd), "e2euser:x:") {
		t.Errorf("passwd missing e2euser:\n%s", passwd)
	}

	resp, b = h.do("PUT", "/api/v1/users/e2euser", map[string]any{
		"username": "e2euser", "shell": "/bin/sh", "comment": "E2E updated",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("update user: %d %s", resp.StatusCode, b)
	}
	passwd, _ = os.ReadFile(filepath.Join(cfgDir, "passwd"))
	if !strings.Contains(string(passwd), "e2euser:x:") || !strings.Contains(string(passwd), "/bin/sh") {
		t.Errorf("passwd not updated:\n%s", passwd)
	}

	resp, b = h.do("DELETE", "/api/v1/users/e2euser", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("delete user: %d %s", resp.StatusCode, b)
	}
	passwd, _ = os.ReadFile(filepath.Join(cfgDir, "passwd"))
	if strings.Contains(string(passwd), "e2euser:") {
		t.Errorf("e2euser still in passwd:\n%s", passwd)
	}
}

func TestFlashBackupRestore(t *testing.T) {
	_, cfgDir, h := newTestServer(t)
	h.login(t)

	resp, _ := h.do("GET", "/api/v1/flash/info", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("flash info: %d", resp.StatusCode)
	}

	// Grab a backup of the pristine config.
	resp, backup := h.do("GET", "/api/v1/flash/backup", nil)
	if resp.StatusCode != 200 || len(backup) < 100 {
		t.Fatalf("backup: %d len=%d", resp.StatusCode, len(backup))
	}
	// Mutate the live config.
	os.WriteFile(filepath.Join(cfgDir, "disk.cfg"), []byte("# clobbered\nstartArray=\"no\"\n"), 0644)
	// Restore the backup; disk.cfg must be back to the captured content.
	req, _ := http.NewRequest("POST", h.url+"/api/v1/flash/restore", bytes.NewReader(backup))
	req.Header.Set("Content-Type", "application/gzip")
	rr, err := h.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rb, _ := io.ReadAll(rr.Body)
	rr.Body.Close()
	if rr.StatusCode != 200 {
		t.Fatalf("restore: %d %s", rr.StatusCode, rb)
	}
	diskCfg, _ := os.ReadFile(filepath.Join(cfgDir, "disk.cfg"))
	if !strings.Contains(string(diskCfg), "startArray=") || strings.Contains(string(diskCfg), "clobbered") {
		t.Errorf("disk.cfg not restored:\n%s", diskCfg)
	}
}

func TestSettingsPUT(t *testing.T) {
	_, cfgDir, h := newTestServer(t)
	h.login(t)

	resp, b := h.do("PUT", "/api/v1/settings", map[string]string{
		"ident.NAME": "InraidE2E",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("settings put: %d %s", resp.StatusCode, b)
	}
	ident, _ := os.ReadFile(filepath.Join(cfgDir, "ident.cfg"))
	if !strings.Contains(string(ident), "NAME=InraidE2E") {
		t.Errorf("ident.cfg not updated:\n%s", ident)
	}
	// GET settings must reflect it (flattened file.key).
	resp, b = h.do("GET", "/api/v1/settings", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"ident.NAME":"InraidE2E"`) {
		t.Errorf("settings get:\n%s", b)
	}
}

func TestWSEvents(t *testing.T) {
	_, _, h := newTestServer(t)
	h.login(t)

	c, _, err := websocket.DefaultDialer.Dial(h.wsURL("/api/v1/events"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, msg, err := c.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(msg), "hello") {
		t.Errorf("first event not hello: %s", msg)
	}
	// Trigger an event via the shares API.
	h.do("POST", "/api/v1/shares", map[string]any{"name": "wsevent", "smb": true})
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	found := false
	for !found {
		_, msg, err := c.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(msg), "shares.changed") {
			found = true
		}
	}
}

func TestWSTerminal(t *testing.T) {
	_, _, h := newTestServer(t)
	h.login(t)

	c, _, err := websocket.DefaultDialer.Dial(h.wsURL("/api/v1/terminal"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.WriteMessage(websocket.TextMessage, []byte("echo INRAID-E2E-OK\n"))
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var out bytes.Buffer
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, msg, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("terminal read: %v (%q)", err, out.String())
		}
		out.Write(msg)
		if strings.Contains(out.String(), "INRAID-E2E-OK") {
			return
		}
	}
	t.Fatalf("terminal echo not seen: %q", out.String())
}

func TestSPAServed(t *testing.T) {
	_, _, h := newTestServer(t)
	resp, b := h.do("GET", "/", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("spa: %d", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(b), "<div id=\"app\">") {
		t.Errorf("unexpected spa body: %s", b[:min(len(b), 200)])
	}
}
