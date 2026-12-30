# Inraid Unraid plugin

Inraid installs on Unraid as a standard plugin: a `.plg` plugin definition
plus a Slackware `.txz` package, processed by Unraid's own plugin manager
(`/usr/local/sbin/plugin`). No patching of Unraid required.

## Build

```sh
make plg                                  # build/inraid.plg + build/inraid-<ver>-x86_64-1.txz
make plg VERSION=1.2.3                   # pin the version
make plg PLG_BASE_URL=https://github.com/you/inraid/releases/download/v1.2.3
```

`make plg` builds a static (`CGO_ENABLED=0`) `inraidd`, packs it with the
service script, GUI page and icon into the `.txz`, and stamps the package
MD5 + URLs into `build/inraid.plg`.

## Install

**From a box you can SSH to (no server needed):**

```sh
make plg-deploy TARGET=root@10.4.0.135
```

This copies `inraid.plg` to `/boot/config/plugins/` and the `.txz` to
`/boot/config/plugins/inraid/`, then runs `plugin install` — the exact code
path Unraid takes at boot.

**From the Unraid GUI (public URL):** host `inraid.plg` and the `.txz` at the
same base URL (`PLG_BASE_URL`), e.g. a GitHub release with both assets, then
Unraid web GUI → Settings → Plugins → Install Plugin → paste the URL of
`inraid.plg`. The `pluginURL` attribute makes "check for updates" work.

## What lands on the box

| Path | Purpose |
|---|---|
| `/boot/config/plugins/inraid.plg` | plugin definition (persists on flash) |
| `/boot/config/plugins/inraid/inraid-<ver>-x86_64-1.txz` | package, reinstalled every boot |
| `/boot/config/plugins/inraid/inraid.conf` | optional: `INRAID_ADDR`, `INRAID_CONFIG` |
| `/usr/local/bin/inraidd` | the daemon |
| `/etc/rc.d/rc.inraid` | `{start\|stop\|restart\|status}` service script |
| `/usr/local/emhttp/plugins/inraid/Inraid.page` | Settings → Inraid GUI page (embeds :8082) |
| `/usr/local/emhttp/plugins/inraid/icon.png` | plugin icon |
| `/var/log/inraidd.log` | daemon log |

## Boot-time flow (Unraid 6.11–7.x)

1. Slackware init runs `rc.M`, which ends with `rc.local`.
2. `rc.local` runs `plugin install /boot/config/plugins/inraid.plg` (the
   `/var/log/plugins` registry lives in tmpfs and is empty after reboot, so
   this is a fresh install every boot).
3. The `.plg` FILE entries run in order:
   - version guard (skips only on GUI re-install of the same version),
   - `<FILE ... Run="upgradepkg --install-new --reinstall">` — the `.txz`
     is already on flash with a matching MD5, so no download; the package is
     unpacked into the RAM rootfs,
   - `/etc/rc.d/rc.inraid start` — the daemon comes up on :8082.
4. On success the plugin manager symlinks the `.plg` into
   `/var/log/plugins/`; on failure it moves it to
   `/boot/config/plugins-error/` (check there if an install misbehaves).

Uninstall (Settings → Plugins → Remove) runs the `.plg` `remove` method:
stops the daemon, `removepkg`s the package, and deletes the plugin
directories.

## Ports

Unraid's emhttp owns 80/443. Inraid's GUI listens on **:8082** by default;
change it in `/boot/config/plugins/inraid/inraid.conf`, then
`/etc/rc.d/rc.inraid restart`. The Settings → Inraid page embeds whatever
port the server reports on its own hostname at 8082 — if you move the port,
edit `plugin/Inraid.page` accordingly.