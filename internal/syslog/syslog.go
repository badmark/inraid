// Package syslog exposes host logs to the web UI (Unraid Syslog page).
package syslog

import (
	"bufio"
	"os"
	"os/exec"
	"strings"
)

// Tail returns the last n lines of the given log. src is "syslog" or "dmesg".
func Tail(src string, lines int) ([]string, error) {
	if src == "dmesg" {
		out, err := exec.Command("dmesg", "--level=err,warn,info").Output()
		if err != nil {
			out, err = exec.Command("dmesg").Output()
			if err != nil {
				return nil, err
			}
		}
		return lastLines(string(out), lines), nil
	}
	// Prefer /var/log/syslog (Unraid), fall back to messages.
	for _, p := range []string{"/var/log/syslog", "/var/log/messages"} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		defer f.Close()
		var out []string
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 1024*1024)
		for sc.Scan() {
			out = append(out, sc.Text())
		}
		if len(out) > lines {
			out = out[len(out)-lines:]
		}
		return out, nil
	}
	return nil, os.ErrNotExist
}

func lastLines(s string, n int) []string {
	all := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(all) > n {
		all = all[len(all)-n:]
	}
	return all
}