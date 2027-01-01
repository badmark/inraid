// Command inraidd is the Inraid management daemon — the clone of Unraid's
// emhttpd. It owns the array engine, user shares, Docker, users, and the
// web management interface.
package main

import (
	"flag"
	"log"
	"os"

	"inraid/internal/array"
	"inraid/internal/config"
	"inraid/internal/web"
)

func main() {
	cfgDir := flag.String("config", envOr("INRAID_CONFIG", "/boot/config"), "Unraid-style config directory (flash)")
	addr := flag.String("addr", envOr("INRAID_ADDR", ":8082"), "listen address")
	startArray := flag.Bool("start-array", true, "start the array on boot if disk.cfg says so")
	flag.Parse()

	srv, err := web.New(*cfgDir)
	if err != nil {
		log.Fatalf("inraidd: %v", err)
	}
	// The plugin registry (/var/log/plugins) is tmpfs on Unraid; allow
	// overriding it for testing or unusual layouts.
	if dir := os.Getenv("INRAID_PLUGIN_LOGDIR"); dir != "" {
		srv.Plugins().LogDir = dir
	}

	// Unraid boot behavior (rc.local): install every plugin definition in
	// /boot/config/plugins that is not already registered. /var/log/plugins
	// is tmpfs on Unraid, so this re-installs plugins on every boot.
	for _, res := range srv.Plugins().BootSweep() {
		switch res.Action {
		case "installed":
			log.Printf("plugin: boot install: %s", res.File)
		case "error":
			log.Printf("plugin: boot install failed: %s: %s", res.File, res.Err)
		}
	}

	if *startArray {
		// Unraid behavior: disk.cfg startArray=yes means mount the array at boot.
		cfg, err := config.LoadDir(*cfgDir, "disk")
		if err == nil && cfg.Get("startArray", "no") == "yes" {
			go func() {
				if err := srv.Array().Start(array.OSMounter{}); err != nil {
					log.Printf("array start failed: %v", err)
					return
				}
				log.Printf("array started")
				srv.Hub().Publish("array.state", map[string]string{"state": string(array.StateStarted)})
				// Mount user shares and regenerate SMB/NFS config, matching
				// the behavior of POST /api/v1/array/start.
				srv.MountShares()
			}()
		}
	}

	if err := srv.Run(*addr); err != nil {
		log.Fatalf("listen: %v", err)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}