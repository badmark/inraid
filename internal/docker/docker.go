// Package docker is the Inraid Docker manager: a thin client over the
// Docker Engine API on /var/run/docker.sock, plus container lifecycle
// operations for the web UI.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// Client talks to dockerd over its unix socket.
type Client struct {
	http *http.Client
	sock string
}

// New connects to the docker socket (override with DOCKER_HOST).
func New() *Client {
	sock := os.Getenv("DOCKER_HOST")
	if sock == "" {
		sock = "unix:///var/run/docker.sock"
	}
	sock = strings.TrimPrefix(sock, "unix://")
	return &Client{
		sock: sock,
		http: &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return net.DialTimeout("unix", sock, 5*time.Second)
				},
			},
			Timeout: 30 * time.Second,
		},
	}
}

func (c *Client) do(method, path string, body any) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://docker"+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("docker %s %s: %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// Container is a UI-facing container record.
type Container struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Image    string        `json:"image"`
	State    string        `json:"state"`
	Status   string        `json:"status"`
	Created  int64         `json:"created"`
	Ports    []PortMapping `json:"ports"`
	Stats    *Stats        `json:"stats,omitempty"`
}

// PortMapping is a published port.
type PortMapping struct {
	Host      int    `json:"host"`
	Container int    `json:"container"`
	Proto     string `json:"proto"`
}

// Stats is live container usage.
type Stats struct {
	CPUPct  float64 `json:"cpuPct"`
	MemUsed int64   `json:"memUsed"`
	MemPct  float64 `json:"memPct"`
	NetRx   int64   `json:"netRx"`
	NetTx   int64   `json:"netTx"`
}

type apiContainer struct {
	ID      string   `json:"Id"`
	Names   []string `json:"Names"`
	Image   string   `json:"Image"`
	State   string   `json:"State"`
	Status  string   `json:"Status"`
	Created int64    `json:"Created"`
	Ports   []struct {
		IP          string `json:"IP"`
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
}

// Containers lists all containers (running and stopped).
func (c *Client) Containers() ([]Container, error) {
	out, err := c.do("GET", "/containers/json?all=1", nil)
	if err != nil {
		return nil, err
	}
	var apis []apiContainer
	if err := json.Unmarshal(out, &apis); err != nil {
		return nil, err
	}
	out2 := make([]Container, 0, len(apis))
	for _, a := range apis {
		name := ""
		if len(a.Names) > 0 {
			name = strings.TrimPrefix(a.Names[0], "/")
		}
		cons := Container{
			ID:      shortID(a.ID),
			Name:    name,
			Image:   a.Image,
			State:   a.State,
			Status:  a.Status,
			Created: a.Created,
		}
		for _, p := range a.Ports {
			if p.PublicPort > 0 {
				cons.Ports = append(cons.Ports, PortMapping{Host: p.PublicPort, Container: p.PrivatePort, Proto: p.Type})
			}
		}
		out2 = append(out2, cons)
	}
	return out2, nil
}

// ContainerStats fetches one-shot stats for a container.
func (c *Client) ContainerStats(id string) (*Stats, error) {
	out, err := c.do("GET", "/containers/"+id+"/stats?stream=0", nil)
	if err != nil {
		return nil, err
	}
	var st struct {
		CPUStats struct {
			CPUUsage struct {
				TotalUsage  int64            `json:"total_usage"`
				SystemUsage int64            `json:"system_cpu_usage"`
			} `json:"cpu_usage"`
			OnlineCPUs int `json:"online_cpus"`
		} `json:"cpu_stats"`
		PreCPUStats struct {
			CPUUsage struct {
				TotalUsage int64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemUsage int64 `json:"system_cpu_usage"`
		} `json:"precpu_stats"`
		MemoryStats struct {
			Usage    int64 `json:"usage"`
			Limit    int64 `json:"limit"`
			Cache    int64 `json:"cache"`
			Inactive int64 `json:"inactive_file"`
		} `json:"memory_stats"`
		Networks map[string]struct {
			RxBytes int64 `json:"rx_bytes"`
			TxBytes int64 `json:"tx_bytes"`
		} `json:"networks"`
	}
	if err := json.Unmarshal(out, &st); err != nil {
		return nil, err
	}
	s := &Stats{MemUsed: st.MemoryStats.Usage}
	if st.MemoryStats.Limit > 0 {
		used := st.MemoryStats.Usage - st.MemoryStats.Cache - st.MemoryStats.Inactive
		if used < 0 {
			used = st.MemoryStats.Usage
		}
		s.MemUsed = used
		s.MemPct = float64(used) * 100 / float64(st.MemoryStats.Limit)
	}
	delta := st.CPUStats.CPUUsage.TotalUsage - st.PreCPUStats.CPUUsage.TotalUsage
	sysDelta := st.CPUStats.CPUUsage.SystemUsage - st.PreCPUStats.SystemUsage
	if sysDelta > 0 && st.CPUStats.OnlineCPUs > 0 {
		s.CPUPct = float64(delta) / float64(sysDelta) * 100 * float64(st.CPUStats.OnlineCPUs)
	}
	for _, n := range st.Networks {
		s.NetRx += n.RxBytes
		s.NetTx += n.TxBytes
	}
	return s, nil
}

// Start starts a container.
func (c *Client) Start(id string) error {
	_, err := c.do("POST", "/containers/"+id+"/start", nil)
	return err
}

// Stop stops a container.
func (c *Client) Stop(id string) error {
	_, err := c.do("POST", "/containers/"+id+"/stop", nil)
	return err
}

// Restart restarts a container.
func (c *Client) Restart(id string) error {
	_, err := c.do("POST", "/containers/"+id+"/restart", nil)
	return err
}

// Remove deletes a container.
func (c *Client) Remove(id string) error {
	_, err := c.do("DELETE", "/containers/"+id+"?force=1", nil)
	return err
}

// CreateRequest is the container creation payload.
type CreateRequest struct {
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Cmd           []string          `json:"cmd,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Ports         []PortMapping     `json:"ports,omitempty"`
	Volumes       []string          `json:"volumes,omitempty"`
	Network       string            `json:"network,omitempty"`
	Privileged    bool              `json:"privileged,omitempty"`
	RestartPolicy string            `json:"restartPolicy,omitempty"`
}

// Create creates and returns the new container ID.
func (c *Client) Create(req CreateRequest) (string, error) {
	var binds []string
	for _, v := range req.Volumes {
		parts := strings.SplitN(v, ":", 3)
		if len(parts) == 2 {
			binds = append(binds, parts[0]+":"+parts[1]+":rw")
		} else {
			binds = append(binds, v)
		}
	}
	exposed := map[string]struct{}{}
	hostBindings := map[string]interface{}{}
	for _, p := range req.Ports {
		proto := p.Proto
		if proto == "" {
			proto = "tcp"
		}
		key := fmt.Sprintf("%d/%s", p.Container, proto)
		exposed[key] = struct{}{}
		hostBindings[key] = []interface{}{map[string]string{"HostPort": fmt.Sprintf("%d", p.Host)}}
	}
	body := map[string]interface{}{
		"Image":        req.Image,
		"name":         req.Name,
		"Cmd":          req.Cmd,
		"Env":          envSlice(req.Env),
		"ExposedPorts": exposed,
		"HostConfig": map[string]interface{}{
			"Binds":         binds,
			"PortBindings":  hostBindings,
			"Privileged":    req.Privileged,
			"RestartPolicy": map[string]string{"Name": orDefault(req.RestartPolicy, "always")},
			"NetworkMode":   orDefault(req.Network, "bridge"),
		},
	}
	out, err := c.do("POST", "/containers/create", body)
	if err != nil {
		return "", err
	}
	var res struct{ ID string `json:"Id"` }
	json.Unmarshal(out, &res)
	// Start it immediately like the Unraid GUI does.
	if res.ID != "" {
		if err := c.Start(res.ID); err != nil {
			return res.ID, err
		}
	}
	return res.ID, nil
}

func envSlice(env map[string]string) []string {
	var out []string
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Image is a UI-facing image record.
type Image struct {
	ID      string   `json:"id"`
	Tags    []string `json:"repoTags"`
	Size    int64    `json:"size"`
	Created int64    `json:"created"`
}

// Images lists local images.
func (c *Client) Images() ([]Image, error) {
	out, err := c.do("GET", "/images/json", nil)
	if err != nil {
		return nil, err
	}
	var apis []struct {
		ID         string   `json:"Id"`
		RepoTags   []string `json:"RepoTags"`
		Size       int64    `json:"Size"`
		Created    int64    `json:"Created"`
	}
	if err := json.Unmarshal(out, &apis); err != nil {
		return nil, err
	}
	out2 := make([]Image, 0, len(apis))
	for _, a := range apis {
		out2 = append(out2, Image{ID: shortID(a.ID), Tags: a.RepoTags, Size: a.Size, Created: a.Created})
	}
	return out2, nil
}

// Network is a UI-facing network record.
type Network struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Driver string `json:"driver"`
}

// Networks lists docker networks.
func (c *Client) Networks() ([]Network, error) {
	out, err := c.do("GET", "/networks", nil)
	if err != nil {
		return nil, err
	}
	var apis []struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Driver string `json:"Driver"`
	}
	if err := json.Unmarshal(out, &apis); err != nil {
		return nil, err
	}
	out2 := make([]Network, 0, len(apis))
	for _, a := range apis {
		out2 = append(out2, Network{ID: shortID(a.ID), Name: a.Name, Driver: a.Driver})
	}
	return out2, nil
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}