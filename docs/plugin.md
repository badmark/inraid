# Inraid plugin compatibility

Inraid is a clone of Unraid, and the clone's daemon (`inraidd`, the emhttpd
replacement) implements Unraid's plugin engine itself. Existing Unraid
`.plg` plugins install, run, update, and uninstall against Inraid with no
changes to the plugin.

## The engine (`internal/plugins`)

Mirrors Unraid's `/usr/local/sbin/plugin` (the PHP script every Unraid box
runs) command-for-command:

### Parsing

A `.plg` is XML with a DOCTYPE internal subset of custom entities:

```xml
<!DOCTYPE PLUGIN [
<!ENTITY name "gpustat">
<!ENTITY version "2024.09.05">
]>
<PLUGIN name="&name;" author="..." version="&version;" min="6.11"
        launch="Settings/GPUStatSettings" pluginURL="https://...">
```

inraidd extracts the `<!ENTITY ...>` declarations, strips the DOCTYPE, and
substitutes `&name;`-style references recursively — the same result libxml
produces on Unraid. Predefined entities (`&amp;` etc.) are left for the XML
parser. `<PLUGIN>` attributes read: `name`, `author`, `version`, `min`,
`max`, `launch`, `pluginURL`, `noInstall`.

### FILE processing (install method)

FILE elements are processed in order. A FILE belongs to the install method
when it has no `Method` attribute or its `Method` list contains `install`:

1. **`Name`** — create the parent dirs (0770). If the file already exists,
   verify `SHA256`/`MD5` and delete it on mismatch; if it still exists, skip
   creation (Unraid never overwrites). Otherwise create it from:
   - `LOCAL` — copy the local file,
   - `INLINE` — write the element text (trimmed + newline; base64-decoded
     when `Type="base64"`),
   - `URL` — download (with Unraid's `.cdn` URL fallback) and verify
     `SHA256`/`MD5`, failing the install on mismatch.
2. **`Mode`** — `chmod` with the octal value.
3. **`Run`** — execute `sh -c "<Run> <Name>"`. With no `Name`, a `LOCAL`
   file is passed instead; an anonymous `INLINE` script is written to
   `/tmp/inline.sh` and run from there. A non-zero exit aborts the install.

`min`/`max` attributes gate individual FILEs against the OS version (the
clone does not gate unless `Engine.OSVersion` is set, since it is not
Unraid).

### Registry and failure handling

| Path | Meaning |
|---|---|
| `/boot/config/plugins/<name>.plg` | installed plugin definition (on flash) |
| `/boot/config/plugins-error/` | `.plg` whose install failed |
| `/boot/config/plugins-removed/` | `.plg` that was uninstalled |
| `/var/log/plugins/<name>.plg` | symlink registry → the plugins-dir copy |

A successful install copies the `.plg` into the plugins dir and symlinks it
into `/var/log/plugins`. Re-installing the identical file is a no-op
("not re-installing same plugin"); version ordering uses `strcmp` like
Unraid, so an install only proceeds when the new version is greater (or
`force` is set).

### Boot sweep

`/var/log/plugins` is tmpfs on Unraid — empty after every reboot. Unraid's
`rc.local` compensates by running `plugin install /boot/config/plugins/*.plg`
at boot, which re-runs each plugin's install FILEs (including
`upgradepkg --install-new --reinstall` for payload `.txz` files kept on
flash). inraidd does the same at startup: every `.plg` in the plugins dir
without a matching registry symlink is installed.

### Remove and update

- **Remove** runs the FILE elements with `Method` containing `remove`, drops
  the registry symlink, and moves the `.plg` to `plugins-removed/`. A failed
  remove restores the symlink, like Unraid.
- **Check** downloads the plugin's `pluginURL` and reports the latest
  version; **Update** re-runs the install FILEs from the downloaded `.plg`
  and replaces the registered copy when the version differs.

### emhttp URL space

Plugin settings pages live in `/usr/local/emhttp/plugins/<name>/` on Unraid.
inraidd serves the same space at `/plugins/<name>/<file>`; `.page` files have
their emhttp metadata header (the `Menu=`/`Icon=`/`Title=` lines up to the
first `---`) stripped so they render as plain HTML. A plugin's
`launch="Settings/Foo"` attribute maps to `/plugins/<name>/Foo.page`, which
the Inraid GUI's Plugins page links to.

### Slackware tool shims

Payload-carrying plugins run `upgradepkg --install-new --reinstall
/path/pkg.txz` from a FILE `Run` element. On Unraid that is the real
Slackware tool; the Inraid rootfs (`scripts/build-rootfs.sh`) ships
`upgradepkg`/`installpkg`/`removepkg` shims in `/usr/local/sbin` that
extract `.txz` packages into `/` and keep a manifest in `/var/log/packages`.

## API and GUI

| Endpoint | Action |
|---|---|
| `GET /api/v1/plugins` | list installed / unregistered / error plugins |
| `POST /api/v1/plugins/install` | `{url\|path, force}` — install a `.plg` |
| `POST /api/v1/plugins/check` | `{file}` — latest version via `pluginURL` |
| `POST /api/v1/plugins/update` | `{file}` — update to the latest version |
| `POST /api/v1/plugins/remove` | `{file}` — run remove method, unregister |

The web GUI's **Plugins** page wraps these: install from a `.plg` URL,
Check/Update/Remove per plugin, and an "Open" link to the plugin's emhttp
settings page.

## Side-by-side: Inraid as an Unraid plugin

For running Inraid *on* real Unraid next to emhttp (shared `/boot/config`,
GUI on :8082), Inraid also packages itself as an Unraid plugin:

```sh
make plg                                  # build/inraid.plg + build/inraid-<ver>-x86_64-1.txz
make plg VERSION=1.2.3                   # pin the version
make plg PLG_BASE_URL=https://github.com/you/inraid/releases/download/v1.2.3
make plg-deploy TARGET=root@10.4.0.135   # copy + `plugin install`, the exact Unraid boot path
```

`make plg` builds a static (`CGO_ENABLED=0`) `inraidd`, packs it with the
service script, GUI page and icon into the `.txz`, and stamps the package
MD5 + URLs into `build/inraid.plg`.

### What lands on the box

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

### Boot-time flow (Unraid 6.11–7.x)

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

### Ports

Unraid's emhttp owns 80/443. Inraid's GUI listens on **:8082** by default;
change it in `/boot/config/plugins/inraid/inraid.conf`, then
`/etc/rc.d/rc.inraid restart`. The Settings → Inraid page embeds whatever
port the server reports on its own hostname at 8082 — if you move the port,
edit `plugin/Inraid.page` accordingly.