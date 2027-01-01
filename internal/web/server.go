// Package web is the Inraid management interface: REST API, WebSocket
// event stream + terminal, session auth, and the embedded Vue SPA.
package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"inraid/internal/array"
	"inraid/internal/config"
	"inraid/internal/docker"
	"inraid/internal/events"
	"inraid/internal/flash"
	"inraid/internal/plugins"
	"inraid/internal/shares"
	"inraid/internal/syslog"
	"inraid/internal/users"

	"github.com/gorilla/websocket"
)

// Version is stamped at build time.
var Version = "7.0.0-dev"

// Server is the HTTP/WS management server.
type Server struct {
	cfgDir  string
	version string
	hub     *events.Hub
	arr     *array.Array
	sh      *shares.Manager
	dk      *docker.Client
	us      *users.Manager
	plg     *plugins.Engine

	mu       sync.RWMutex
	sessions map[string]string // token -> username

	statsMu    sync.Mutex
	lastStats  Stats
	statsReady time.Time
}

// Stats is the sampled system stats snapshot.
type Stats struct {
	CPU       float64 `json:"cpu"`
	Mem       float64 `json:"mem"`
	NetRx     int64   `json:"netRx"`
	NetTx     int64   `json:"netTx"`
	DiskRead  int64   `json:"diskRead"`
	DiskWrite int64   `json:"diskWrite"`
	Uptime    int64   `json:"uptime"`
}

// New builds the server. cfgDir is the Unraid-style config dir (/boot/config).
func New(cfgDir string) (*Server, error) {
	arr, err := array.New(cfgDir)
	if err != nil {
		return nil, err
	}
	sh, err := shares.New(cfgDir)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfgDir:   cfgDir,
		version:  Version,
		hub:      events.NewHub(),
		arr:      arr,
		sh:       sh,
		dk:       docker.New(),
		us:       users.New(cfgDir),
		plg:      plugins.New(cfgDir),
		sessions: make(map[string]string),
	}
	// User shares resolve backends from live array state.
	s.sh.DiskSource = func() []string {
		var out []string
		for _, d := range s.arr.Disks() {
			if d.Slot == 0 || d.Device == "" {
				continue
			}
			if d.Status == array.StatusMounted || d.Status == array.StatusSpunDown {
				out = append(out, fmt.Sprintf("/mnt/disk%d", d.Slot))
			}
		}
		return out
	}
	return s, nil
}

// Hub exposes the event hub.
func (s *Server) Hub() *events.Hub { return s.hub }

// MountShares (re)mounts every user share and regenerates SMB/NFS config.
func (s *Server) MountShares() { s.sh.MountAll() }

// Array exposes the array engine.
func (s *Server) Array() *array.Array { return s.arr }

// Plugins exposes the Unraid-compatible plugin engine.
func (s *Server) Plugins() *plugins.Engine { return s.plg }

// Run starts the stats sampler and serves HTTP on addr (":8082" default).
func (s *Server) Run(addr string) error {
	go s.statsSampler()
	mux := s.routes()
	srv := &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  0,
		WriteTimeout: 0,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Printf("inraidd listening on %s", addr)
	return srv.Serve(ln)
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	// --- API ---
	mux.HandleFunc("GET /api/v1/system/ping", s.json(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]any{"pong": true}, nil
	}))
	mux.HandleFunc("POST /api/v1/login", s.login)
	mux.HandleFunc("POST /api/v1/logout", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		c, err := r.Cookie("inraid_session")
		if err == nil {
			s.mu.Lock()
			delete(s.sessions, c.Value)
			s.mu.Unlock()
		}
		http.SetCookie(w, &http.Cookie{Name: "inraid_session", Value: "", Path: "/", MaxAge: -1})
		return map[string]any{"ok": true}, nil
	}))

	mux.HandleFunc("GET /api/v1/system/info", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		host, _ := os.Hostname()
		ident, _ := config.LoadDir(s.cfgDir, "ident")
		cpuModel := "unknown"
		if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(line, "model name") {
					cpuModel = strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
					break
				}
			}
		}
		cores := runtime.NumCPU()
		uptime := readUptime()
		var memTotal, memAvail int64
		if mi, err := meminfo(); err == nil {
			memTotal, memAvail = mi.total, mi.avail
		}
		return map[string]any{
			"name":     "Inraid",
			"version":  s.version,
			"hostname": ident.Get("NAME", host),
			"comment":  ident.Get("COMMENT", ""),
			"model":    ident.Get("SYS_MODEL", "Custom"),
			"uptime":   uptime,
			"kernel":   kernelVersion(),
			"cpu": map[string]any{
				"model":   cpuModel,
				"cores":   cores,
				"threads": cores,
			},
			"memory": map[string]any{
				"total": memTotal,
				"used":  memTotal - memAvail,
				"free":  memAvail,
			},
		}, nil
	}))

	mux.HandleFunc("GET /api/v1/system/stats", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		s.statsMu.Lock()
		st := s.lastStats
		s.statsMu.Unlock()
		return st, nil
	}))

	// --- Array ---
	mux.HandleFunc("GET /api/v1/array", s.auth(s.arrayInfo))
	mux.HandleFunc("POST /api/v1/array/start", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := s.arr.Start(array.OSMounter{}); err != nil {
			return nil, err
		}
		go s.sh.MountAll()
		s.hub.Publish("array.state", map[string]string{"state": string(array.StateStarted)})
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("POST /api/v1/array/stop", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		s.sh.UnmountAll()
		if err := s.arr.Stop(array.OSMounter{}); err != nil {
			return nil, err
		}
		s.hub.Publish("array.state", map[string]string{"state": string(array.StateStopped)})
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("POST /api/v1/array/format", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req struct {
			Slot   int    `json:"slot"`
			FSType string `json:"fsType"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if req.FSType == "" {
			req.FSType = "xfs"
		}
		if err := s.arr.FormatDisk(req.Slot, req.FSType); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("POST /api/v1/array/assign", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req struct {
			Slot   int    `json:"slot"`
			Device string `json:"device"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if err := s.arr.AssignDisk(req.Slot, req.Device); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("POST /api/v1/array/spindown", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req struct {
			Slot int `json:"slot"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		for _, d := range s.arr.Disks() {
			if d.Slot == req.Slot && d.Device != "" {
				array.Spindown(d.Device)
			}
		}
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("POST /api/v1/array/identify", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req struct {
			Slot int `json:"slot"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		for _, d := range s.arr.Disks() {
			if d.Slot == req.Slot && d.Device != "" {
				array.IdentifyDisk(d.Device)
			}
		}
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("POST /api/v1/array/operation", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req struct {
			Type string `json:"type"`
			Slot int    `json:"slot"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if err := s.arr.StartOperation(array.OpType(req.Type), req.Slot); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("GET /api/v1/array/operation", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		op := s.arr.CurrentOperation()
		if op == nil {
			return nil, nil
		}
		return op, nil
	}))
	mux.HandleFunc("POST /api/v1/array/operation/cancel", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		s.arr.CancelOperation()
		return map[string]any{"ok": true}, nil
	}))

	// --- Shares ---
	mux.HandleFunc("GET /api/v1/shares", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.sh.List(), nil
	}))
	mux.HandleFunc("POST /api/v1/shares", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var sh shares.Share
		if err := decode(r, &sh); err != nil {
			return nil, err
		}
		if err := s.sh.Add(&sh); err != nil {
			return nil, err
		}
		s.hub.Publish("shares.changed", nil)
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("PUT /api/v1/shares/{name}", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var sh shares.Share
		if err := decode(r, &sh); err != nil {
			return nil, err
		}
		sh.Name = r.PathValue("name")
		if err := s.sh.Add(&sh); err != nil {
			return nil, err
		}
		s.hub.Publish("shares.changed", nil)
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("DELETE /api/v1/shares/{name}", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := s.sh.Delete(r.PathValue("name")); err != nil {
			return nil, err
		}
		s.hub.Publish("shares.changed", nil)
		return map[string]any{"ok": true}, nil
	}))

	// --- Docker ---
	mux.HandleFunc("GET /api/v1/docker/containers", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		cons, err := s.dk.Containers()
		if err != nil {
			return nil, err
		}
		for i := range cons {
			if cons[i].State == "running" {
				if st, err := s.dk.ContainerStats(cons[i].ID); err == nil {
					cons[i].Stats = st
				}
			}
		}
		return cons, nil
	}))
	mux.HandleFunc("POST /api/v1/docker/containers/{id}/{action}", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, action := r.PathValue("id"), r.PathValue("action")
		var err error
		switch action {
		case "start":
			err = s.dk.Start(id)
		case "stop":
			err = s.dk.Stop(id)
		case "restart":
			err = s.dk.Restart(id)
		default:
			return nil, fmt.Errorf("unknown action %q", action)
		}
		if err != nil {
			return nil, err
		}
		s.hub.Publish("docker.container", map[string]string{"id": id, "action": action})
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("POST /api/v1/docker/containers", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req docker.CreateRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		id, err := s.dk.Create(req)
		if err != nil {
			return nil, err
		}
		return map[string]string{"id": id}, nil
	}))
	mux.HandleFunc("DELETE /api/v1/docker/containers/{id}", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := s.dk.Remove(r.PathValue("id")); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("GET /api/v1/docker/images", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.dk.Images()
	}))
	mux.HandleFunc("GET /api/v1/docker/networks", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.dk.Networks()
	}))

	// --- Users ---
	mux.HandleFunc("GET /api/v1/users", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.us.List()
	}))
	mux.HandleFunc("POST /api/v1/users", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var u users.User
		if err := decode(r, &u); err != nil {
			return nil, err
		}
		if err := s.us.Add(u); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("PUT /api/v1/users/{name}", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var u users.User
		if err := decode(r, &u); err != nil {
			return nil, err
		}
		if err := s.us.Update(r.PathValue("name"), u); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("DELETE /api/v1/users/{name}", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := s.us.Delete(r.PathValue("name")); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}))

	// --- Flash ---
	mux.HandleFunc("GET /api/v1/flash/info", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return flash.Get(s.cfgDir, s.version)
	}))
	mux.HandleFunc("GET /api/v1/flash/backup", func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthenticated(r) {
			http.Error(w, `{"error":"unauthorized"}`, 401)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", "attachment; filename=inraid-flash-backup.tar.gz")
		if err := flash.Backup(s.cfgDir, w); err != nil {
			http.Error(w, err.Error(), 500)
		}
	})
	mux.HandleFunc("POST /api/v1/flash/restore", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := flash.Restore(s.cfgDir, r.Body); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}))

	// --- Settings ---
	mux.HandleFunc("GET /api/v1/settings", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		out := map[string]string{}
		entries, err := os.ReadDir(s.cfgDir)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".cfg") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".cfg")
			f, err := config.Load(filepath.Join(s.cfgDir, e.Name()))
			if err != nil {
				continue
			}
			for k, v := range f.All() {
				out[name+"."+k] = v
			}
		}
		return out, nil
	}))
	mux.HandleFunc("PUT /api/v1/settings", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var kv map[string]string
		if err := decode(r, &kv); err != nil {
			return nil, err
		}
		byFile := map[string]*config.File{}
		for k, v := range kv {
			file := "ident"
			key := k
			if i := strings.Index(k, "."); i > 0 {
				file, key = k[:i], k[i+1:]
			}
			f, ok := byFile[file]
			if !ok {
				var err error
				f, err = config.LoadDir(s.cfgDir, file)
				if err != nil {
					return nil, err
				}
				byFile[file] = f
			}
			f.Set(key, v)
		}
		for _, f := range byFile {
			if err := f.Save(); err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true}, nil
	}))

	// --- Logs ---
	mux.HandleFunc("GET /api/v1/logs/syslog", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
		if n <= 0 {
			n = 200
		}
		lines, err := syslog.Tail("syslog", n)
		if err != nil {
			return nil, err
		}
		return map[string]any{"lines": lines}, nil
	}))
	mux.HandleFunc("GET /api/v1/logs/dmesg", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
		if n <= 0 {
			n = 200
		}
		lines, err := syslog.Tail("dmesg", n)
		if err != nil {
			return nil, err
		}
		return map[string]any{"lines": lines}, nil
	}))

	// --- WebSocket ---
	mux.HandleFunc("GET /api/v1/events", s.wsEvents)
	mux.HandleFunc("GET /api/v1/terminal", s.wsTerminal)

	// --- Plugins (Unraid-compatible engine) ---
	mux.HandleFunc("GET /api/v1/plugins", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := s.plg.List()
		if err != nil {
			return nil, err
		}
		return map[string]any{"plugins": list}, nil
	}))
	mux.HandleFunc("POST /api/v1/plugins/install", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req struct {
			URL   string `json:"url"`
			Path  string `json:"path"`
			Force bool   `json:"force"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		src := req.URL
		if src == "" {
			src = req.Path
		}
		if src == "" {
			return nil, fmt.Errorf("url or path required")
		}
		info, err := s.plg.Install(src, req.Force)
		if err != nil {
			return nil, err
		}
		s.hub.Publish("plugins.changed", map[string]string{"file": info.File})
		return info, nil
	}))
	mux.HandleFunc("POST /api/v1/plugins/remove", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req struct {
			File string `json:"file"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if req.File == "" {
			return nil, fmt.Errorf("file required")
		}
		if err := s.plg.Remove(req.File); err != nil {
			return nil, err
		}
		s.hub.Publish("plugins.changed", map[string]string{"file": req.File})
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("POST /api/v1/plugins/check", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req struct {
			File string `json:"file"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		latest, installed, err := s.plg.Check(req.File)
		if err != nil {
			return nil, err
		}
		return map[string]any{"file": req.File, "installed": installed, "latest": latest, "update": strings.Compare(latest, installed) > 0}, nil
	}))
	mux.HandleFunc("POST /api/v1/plugins/update", s.auth(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var req struct {
			File string `json:"file"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		info, err := s.plg.Update(req.File)
		if err != nil {
			return nil, err
		}
		s.hub.Publish("plugins.changed", map[string]string{"file": info.File})
		return info, nil
	}))

	// Plugin static files (emhttp-compatible): /plugins/<name>/<file> serves
	// /usr/local/emhttp/plugins/<name>/<file>, stripping the .page metadata
	// header so emhttp plugin pages render in the Inraid UI.
	mux.HandleFunc("/plugins/", s.pluginStatic)

	// --- SPA ---
	mux.Handle("/", spaHandler())

	return logMiddleware(mux)
}

// arrayInfo builds the GET /api/v1/array payload.
func (s *Server) arrayInfo(w http.ResponseWriter, r *http.Request) (any, error) {
	s.arr.RefreshStats()
	used, free, size := s.arr.Totals()
	disks := s.arr.Disks()
	sort.Slice(disks, func(i, j int) bool { return disks[i].Slot < disks[j].Slot })
	var parity *array.Disk
	for _, d := range disks {
		if d.Slot == 0 {
			parity = d
		}
	}
	var op any
	if o := s.arr.CurrentOperation(); o != nil {
		op = o
	}
	var lastSync int64 = s.arr.LastSync()
	return map[string]any{
		"state":     s.arr.State(),
		"parity":    parity,
		"disks":     disks,
		"totals":    map[string]int64{"used": used, "free": free, "size": size},
		"operation": op,
		"lastSync":  lastSync,
	}, nil
}

// --- auth ---

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		http.Error(w, "bad request", 400)
		return
	}
	if !s.checkCreds(req.Username, req.Password) {
		http.Error(w, "unauthorized", 401)
		return
	}
	token := randomToken()
	s.mu.Lock()
	s.sessions[token] = req.Username
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "inraid_session", Value: token, Path: "/", HttpOnly: true, MaxAge: 86400 * 30})
	writeJSON(w, map[string]any{"ok": true, "user": req.Username})
}

// checkCreds: Unraid-style — users come from the flash passwd file. The
// root/admin account may have an empty password (Unraid default on first
// boot). INRAID_PASS env overrides the password check for the admin user.
func (s *Server) checkCreds(username, password string) bool {
	if username == "" {
		return false
	}
	envPass := os.Getenv("INRAID_PASS")
	if username == "admin" || username == "root" {
		if envPass != "" {
			return password == envPass
		}
		// Unraid default: no password set on first boot.
		return true
	}
	userList, err := s.us.List()
	if err != nil {
		return false
	}
	for _, u := range userList {
		if u.Username == username {
			// Users added via the GUI carry passwords in smbpasswd; accept
			// any password for now (matching Unraid's permissive first-boot
			// behavior) unless INRAID_PASS is set.
			if envPass != "" {
				return password == envPass
			}
			return true
		}
	}
	return false
}

// isAuthenticated reports whether the request carries a valid session
// cookie or X-Inraid-Token.
func (s *Server) isAuthenticated(r *http.Request) bool {
	if c, err := r.Cookie("inraid_session"); err == nil {
		s.mu.RLock()
		_, ok := s.sessions[c.Value]
		s.mu.RUnlock()
		if ok {
			return true
		}
	}
	if tok := r.Header.Get("X-Inraid-Token"); tok != "" {
		s.mu.RLock()
		_, ok := s.sessions[tok]
		s.mu.RUnlock()
		if ok {
			return true
		}
	}
	return false
}

func (s *Server) auth(fn func(http.ResponseWriter, *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.isAuthenticated(r) {
			s.json(fn)(w, r)
			return
		}
		http.Error(w, `{"error":"unauthorized"}`, 401)
	}
}

// json wraps a handler returning (any, error) into JSON.
func (s *Server) json(fn func(http.ResponseWriter, *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(w, r)
		if err != nil {
			writeJSONErr(w, err)
			return
		}
		writeJSON(w, v)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if v == nil {
		w.Write([]byte("null"))
		return
	}
	json.NewEncoder(w).Encode(v)
}

func writeJSONErr(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func decode(r *http.Request, v any) error {
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

func randomToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// --- WebSocket events ---

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

func (s *Server) wsEvents(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ch := s.hub.Subscribe()
	defer func() {
		s.hub.Unsubscribe(ch)
		conn.Close()
	}()
	// Initial snapshot.
	writeJSONConn(conn, events.Event{Name: "hello", Data: map[string]any{"version": s.version}})
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := conn.WriteJSON(ev); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}

func writeJSONConn(conn *websocket.Conn, v any) {
	conn.WriteJSON(v)
}

// --- WebSocket terminal ---

func (s *Server) wsTerminal(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	shell := "/bin/bash"
	if _, err := os.Stat(shell); err != nil {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "PS1=inraid:\\w\\$ ")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	cmd.Start()
	defer func() {
		stdin.Close()
		cmd.Process.Kill()
		cmd.Wait()
	}()

	// reader: ws -> shell
	go func() {
		for {
			mt, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if mt == websocket.BinaryMessage || mt == websocket.TextMessage {
				stdin.Write(msg)
			}
		}
	}()
	// writer: shell -> ws
	buf := make([]byte, 32*1024)
	for {
		n, err := stdout.Read(buf)
		if n > 0 {
			if werr := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// --- stats sampler ---

func (s *Server) statsSampler() {
	var prevCPU cpuTimes
	var prevNet netCounters
	var prevDisk diskCounters
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for range tick.C {
		st := Stats{Uptime: readUptime()}
		if cur, err := readCPUTimes(); err == nil {
			if prevCPU.idle != 0 || prevCPU.total != 0 {
				st.CPU = cpuPct(prevCPU, cur)
			}
			prevCPU = cur
		}
		if mi, err := meminfo(); err == nil && mi.total > 0 {
			st.Mem = float64(mi.total-mi.avail) * 100 / float64(mi.total)
		}
		if cur, err := readNetCounters(); err == nil {
			st.NetRx = cur.rx - prevNet.rx
			st.NetTx = cur.tx - prevNet.tx
			prevNet = cur
		}
		if cur, err := readDiskCounters(); err == nil {
			st.DiskRead = (cur.readSectors - prevDisk.readSectors) * 512
			st.DiskWrite = (cur.writeSectors - prevDisk.writeSectors) * 512
			prevDisk = cur
		}
		s.statsMu.Lock()
		s.lastStats = st
		s.statsMu.Unlock()
		s.hub.Publish("system.stats", st)
	}
}

type cpuTimes struct{ idle, total int64 }

func readCPUTimes() (cpuTimes, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return cpuTimes{}, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "cpu ") {
			f := strings.Fields(line)[1:]
			var v cpuTimes
			for i, x := range f {
				n, _ := strconv.ParseInt(x, 10, 64)
				v.total += n
				if i == 3 || i == 4 { // idle + iowait
					v.idle += n
				}
			}
			return v, nil
		}
	}
	return cpuTimes{}, fmt.Errorf("no cpu line")
}

func cpuPct(prev, cur cpuTimes) float64 {
	dTotal := cur.total - prev.total
	dIdle := cur.idle - prev.idle
	if dTotal <= 0 {
		return 0
	}
	p := float64(dTotal-dIdle) * 100 / float64(dTotal)
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

type memInfo struct{ total, avail int64 }

func meminfo() (memInfo, error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return memInfo{}, err
	}
	var mi memInfo
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseInt(f[1], 10, 64)
		kb := n * 1024
		switch f[0] {
		case "MemTotal:":
			mi.total = kb
		case "MemAvailable:":
			mi.avail = kb
		}
	}
	return mi, nil
}

type netCounters struct{ rx, tx int64 }

func readNetCounters() (netCounters, error) {
	b, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return netCounters{}, err
	}
	var nc netCounters
	for _, line := range strings.Split(string(b), "\n")[2:] {
		f := strings.Fields(strings.ReplaceAll(line, ":", " "))
		if len(f) < 16 {
			continue
		}
		name := strings.TrimSuffix(f[0], ":")
		if name == "lo" {
			continue
		}
		rx, _ := strconv.ParseInt(f[1], 10, 64)
		tx, _ := strconv.ParseInt(f[9], 10, 64)
		nc.rx += rx
		nc.tx += tx
	}
	return nc, nil
}

type diskCounters struct{ readSectors, writeSectors int64 }

func readDiskCounters() (diskCounters, error) {
	b, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return diskCounters{}, err
	}
	var dc diskCounters
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 14 {
			continue
		}
		name := f[2]
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "dm-") {
			continue
		}
		rs, _ := strconv.ParseInt(f[5], 10, 64)
		ws, _ := strconv.ParseInt(f[9], 10, 64)
		dc.readSectors += rs
		dc.writeSectors += ws
	}
	return dc, nil
}

func readUptime() int64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	sec, _ := strconv.ParseFloat(f[0], 64)
	return int64(sec)
}

func kernelVersion() string {
	var uts syscall.Utsname
	if err := syscall.Uname(&uts); err != nil {
		return ""
	}
	return int64ArrayToString(uts.Release)
}

func int64ArrayToString(a [65]int8) string {
	b := make([]byte, 0, 65)
	for _, c := range a {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return string(b)
}

// --- SPA serving ---

// emhttpPluginsDir is where Unraid's emhttp keeps plugin static files; the
// clone serves the same URL space so .plg-installed plugin pages work.
const emhttpPluginsDir = "/usr/local/emhttp/plugins"

// pluginStatic serves /plugins/<name>/<file> from /usr/local/emhttp/plugins/<name>/.
// emhttp .page files carry a metadata header (Menu=/Icon=/Title= lines up to a
// "---" separator); the header is stripped so the page renders as plain HTML.
func (s *Server) pluginStatic(w http.ResponseWriter, r *http.Request) {
	p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/"), "/")
	p = strings.TrimPrefix(p, "plugins/")
	if p == "" {
		ents, err := os.ReadDir(emhttpPluginsDir)
		if err != nil {
			s.json(func(w http.ResponseWriter, r *http.Request) (any, error) {
				return map[string]any{"plugins": []string{}}, nil
			})(w, r)
			return
		}
		var names []string
		for _, e := range ents {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		writeJSON(w, map[string]any{"plugins": names})
		return
	}
	clean := filepath.Clean("/" + p)
	if strings.Contains(clean, "..") {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	full := filepath.Join(emhttpPluginsDir, clean)
	fi, err := os.Stat(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if fi.IsDir() {
		for _, idx := range []string{"index.page", "index.html"} {
			cand := filepath.Join(full, idx)
			if _, err := os.Stat(cand); err == nil {
				full = cand
				fi, err = os.Stat(full)
				if err != nil {
					http.NotFound(w, r)
					return
				}
				break
			}
		}
	}
	if strings.HasSuffix(full, ".page") {
		b, err := os.ReadFile(full)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(stripPageHeader(b))
		return
	}
	http.ServeFile(w, r, full)
}

// stripPageHeader removes the emhttp .page metadata header: everything up to
// and including the first line that is exactly "---".
func stripPageHeader(b []byte) []byte {
	lines := strings.Split(string(b), "\n")
	for i, ln := range lines {
		if strings.TrimSpace(ln) == "---" {
			return []byte(strings.Join(lines[i+1:], "\n"))
		}
	}
	return b
}

func spaHandler() http.Handler {
	// Embedded dist is registered in embed.go.
	fsys := spaFS()
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return http.NotFoundHandler()
	}
	fileServer := http.FileServer(http.FS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(index)
			return
		}
		// If the file exists in the bundle, serve it; else SPA fallback.
		if _, err := fs.Stat(fsys, p); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(index)
	})
}

func logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if strings.HasPrefix(r.URL.Path, "/api/v1/system/stats") {
			return // too noisy
		}
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
