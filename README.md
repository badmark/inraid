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

## Quick start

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