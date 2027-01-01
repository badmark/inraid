# Inraid

A full clone of [Unraid OS](https://unraid.net) — the USB-booted NAS operating
system with a parity disk array, user shares, Docker, and a web GUI.

Inraid boots from a USB flash drive, stores all configuration in plain-text
`.cfg` files on that flash (Unraid-compatible: `disk.cfg`, `share.cfg`,
`docker.cfg`, `ident.cfg`, `passwd`), and runs a single Go daemon
(`inraidd`) that serves both the REST API and the Vue web UI.

## Architecture

```
USB flash (/boot/config/*.cfg)
        │
        ▼
┌─────────────────────────────────────────────┐
│ inraidd (Go)                                │
│  ├── array engine   parity + XFS data disks │
│  ├── parity engine  block XOR check/sync    │
│  ├── user shares    FUSE union FS + SMB/NFS │
│  ├── docker         container lifecycle     │
│  ├── users          passwd + smbpasswd      │
│  ├── flash          backup/restore          │
│  └── web            REST + WebSocket + SPA  │
└─────────────────────────────────────────────┘
```

- **`cmd/inraidd`** — the daemon (clone of Unraid's `emhttpd`).
- **`cmd/inraid-usb`** — USB flash creator (clone of Unraid USB Creator),
  embeds real syslinux binaries.
- **`internal/array`** — disk slots 0–30 (0 = parity), mount/unmount,
  format, rebuild, parity check/sync, spindown.
- **`internal/parity`** — userspace block-XOR parity engine (1 MiB chunks,
  parallel workers).
- **`internal/userfs`** — FUSE union filesystem providing `/mnt/user/<share>`
  (mergerfs-style: merged reads, free-space-aware writes).
- **`internal/shares`** — share.cfg management, Samba + NFS config generation.
- **`internal/docker`** — Docker Engine API client over the unix socket.
- **`web/`** — Vue 3 + Vite SPA, embedded into the daemon binary.

## Features

- **Parity array** — slot 0 parity + up to 30 XFS data disks, mount/unmount,
  format, single-disk rebuild, full-array check/sync with live progress,
  spindown.
- **True block-level parity** — userspace block XOR in 1 MiB chunks with
  parallel workers; pull a data disk and the array still serves data
  (reconstruct reads).
- **User shares** — mergerfs-style FUSE union at `/mnt/user/<share>`:
  merged reads, free-space-aware writes, Unraid's per-share `.cfg` layout.
- **Samba + NFS** — share definitions generated into Unraid's own hook
  files (`smb-extra.conf`, `exports.d`), so Unraid's services pick them up.
- **Docker** — container lifecycle over the Engine API, `docker.cfg`
  compatible.
- **Users & flash** — `passwd`/`smbpasswd` management, flash backup/restore,
  Unraid's exact `key="value"` config dialect.
- **Web GUI** — Vue 3 SPA plus REST API, WebSocket event stream and web
  terminal, all embedded in the single `inraidd` binary.
- **Unraid plugin compatibility** — Inraid runs real Unraid `.plg` plugins:
  DOCTYPE entity XML parsing, Unraid's exact FILE install/remove semantics,
  the `/var/log/plugins` registry, and a boot-time sweep of
  `/boot/config/plugins/*.plg` like Unraid's `rc.local`. See below.

## Quick start

Requirements: Go ≥ 1.27, Node/npm for the frontend (`make web`), root for
the `rootfs`/`initrd` targets.

```sh
make                 # build frontend + binaries
./build/inraidd -config /boot/config -addr :8082
# open http://localhost:8082 — log in as admin (no password by default,
# Unraid-style first boot) or set INRAID_PASS.
```

### Boot a machine from Inraid USB

```sh
./build/inraid-usb -device /dev/sdX -kernel /boot/bzimage -initrd /boot/bzroot
```

Then build the rootfs image and drop it on the stick:

```sh
make rootfs          # -> build/rootfs.ext4, copy to USB as rootfs.ext4
```

The initrd (`boot/inraid-init`) finds the FAT flash, mounts `/boot/config`,
loop-mounts `rootfs.ext4`, and `switch_root`s into `/sbin/inraid-init`,
which starts docker/samba/nfs and `inraidd` on port 80.

### Install alongside a running Unraid

```sh
make install TARGET=root@10.4.0.135
# Inraid runs on :8082 sharing Unraid's /boot/config.
```

### Unraid plugins

Inraid's daemon (`inraidd`, the emhttpd clone) implements Unraid's plugin
engine itself, so existing Unraid plugins work as-is:

- **Parsing** — `.plg` files are XML with a DOCTYPE internal subset of custom
  entities (`<!ENTITY name "...">`); inraidd expands them exactly like
  Unraid's libxml/simplexml parser does, then reads `<PLUGIN>` attributes
  (`name`, `author`, `version`, `min`, `launch`, `pluginURL`, …).
- **Install semantics** — FILE elements are processed in order with Unraid's
  rules: `Name` creates the file (parent dirs, hash verification of existing
  files, `LOCAL` copy / `INLINE` write / `URL` download with MD5/SHA256
  checks), `Mode` chmods, `Run` executes `sh -c "command name"` (anonymous
  INLINE scripts run from `/tmp/inline.sh`), and a non-zero exit aborts the
  install. `Method="remove"` elements run on uninstall.
- **Registry** — successful installs are copied to
  `/boot/config/plugins/<name>.plg` and registered with a
  `/var/log/plugins/<name>.plg` symlink; failures move the `.plg` to
  `/boot/config/plugins-error/`; removals go to `plugins-removed/`.
- **Boot sweep** — like Unraid's `rc.local` (`plugin install
  /boot/config/plugins/*.plg`), inraidd installs every unregistered `.plg`
  in the plugins dir at startup. Since `/var/log/plugins` is tmpfs on
  Unraid, this is what re-installs plugins (and their payload `.txz` files)
  on every boot.
- **emhttp URL space** — `/plugins/<name>/<file>` serves
  `/usr/local/emhttp/plugins/<name>/`, stripping the `.page` metadata header,
  so plugin settings pages render from the Inraid GUI.
- **GUI/API** — the web UI's **Plugins** page lists installed plugins,
  installs from a `.plg` URL, checks for updates via `pluginURL`, updates,
  and removes; the same operations are REST endpoints
  (`GET/POST /api/v1/plugins...`).

Plugins that shell out to Slackware tools (`upgradepkg --install-new
--reinstall …txz`, as most payload-carrying plugins do) work natively on
Unraid and on the Inraid rootfs, which ships `upgradepkg`/`installpkg`/
`removepkg` shims that extract `.txz` packages into `/`.

### Install Inraid onto a running Unraid as a plugin

For side-by-side use (Unraid keeps emhttp, Inraid runs on :8082 sharing
`/boot/config`), Inraid also ships as a proper Unraid plugin:

```sh
make plg                                # -> build/inraid.plg + build/inraid-<ver>-x86_64-1.txz
make plg-deploy TARGET=root@10.4.0.135 # or push straight onto a box, no server needed
```

What you get on the Unraid box:

- **Settings → Plugins**: `inraid` appears in the plugin list (icon, version,
  update checks via `pluginURL`), and **Settings → Inraid** opens a page that
  embeds the Inraid web GUI.
- **`/usr/local/bin/inraidd`** started by **`/etc/rc.d/rc.inraid`** on every
  boot; the daemon serves its full GUI on **http://unraid-ip:8082** (Unraid's
  emhttp keeps 80/443) and shares Unraid's `/boot/config`.
- The package lives in `/boot/config/plugins/inraid/`; Unraid re-runs
  `plugin install` for every `.plg` there at boot (`rc.local`), so the
  rootfs-resident files come back on every reboot.
- Tuning without rebuilding: `/boot/config/plugins/inraid/inraid.conf`
  (`INRAID_ADDR`, `INRAID_CONFIG`); logs in `/var/log/inraidd.log`.
- **Settings → Plugins → Remove** stops the daemon and purges everything.

For public installs, host `inraid.plg` and the `.txz` at a stable URL and
point `PLG_BASE_URL` at it (`make plg PLG_BASE_URL=https://github.com/you/inraid/releases/download/v1.0.0`);
that same URL enables Unraid's plugin update checks. See
[docs/plugin.md](docs/plugin.md) for the full plugin-engine layout and the
boot-time flow.

## Unraid compatibility

- Config files use Unraid's exact `key="value"` format and key names
  (`startArray`, `diskIdSlot.N`, `diskFsType.N`, `shareDisk.N`, ...). Point
  Inraid at an existing Unraid flash config dir and it picks right up.
- Unraid 7 per-share config (`/boot/config/shares/<name>.cfg`) is read and
  written natively; the legacy `share.cfg` layout still works.
- Array membership is resolved the Unraid 7 way: `disk.cfg` `diskIdSlot.N`
  first, falling back to the binary `super.dat` superblock and the extended
  `/proc/mdstat` (`diskId.N` / `rdevName.N` / `diskName.N`) when the flash
  config shows `-` or device nodes shuffle between boots.
- Array layout is identical: slot 0 = parity, slots 1–30 = XFS data disks,
  mounted at `/mnt/diskN` with Unraid's exact mount options, user shares
  merged at `/mnt/user/<share>`.
- SMB shares are generated into `/boot/config/smb-extra.conf` — the hook
  Unraid's `smb.conf` already includes — plus an `/etc/samba/smb.conf.d`
  drop-in; NFS exports land in `/etc/exports.d/inraid.exports`.
- Parity is a true block-level XOR of all data disks — pull a data disk and
  the array still serves data (reconstruct reads); `check`/`sync` operations
  verify and repair it.

### Validated against real hardware

Tested live against an Unraid 7.0.1 box (6×18 TB Seagate Exos, XFS array,
Samba + NFS, Docker): config parsing of the real flash directory, array
start from `super.dat` slot mapping, mounted-disk detection, SMB share
listing through Unraid's own `smb.conf`, NFS exports matching Unraid's
native format, a full parity check running at line speed, and flash
backup/restore round-trips.

## Tests

```sh
make test   # config/super.dat parsing against captured Unraid files,
            # parity XOR + single-disk rebuild, and a full HTTP/WS e2e
            # suite (login, array, shares CRUD, users, flash backup,
            # settings, WebSocket events, terminal) against the real
            # captured config.
```

## API

See [docs/api.md](docs/api.md) for the full REST + WebSocket contract.

## License

MIT. Not affiliated with Lime Technology; "Unraid" is their trademark.