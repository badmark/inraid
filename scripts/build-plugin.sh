#!/bin/sh
# scripts/build-plugin.sh — build the Unraid plugin artifacts:
#
#   build/inraid-<version>-x86_64-1.txz   Slackware package (upgradepkg)
#   build/inraid.plg                      stamped Unraid plugin file
#
# The .txz carries everything the plugin installs on the box:
#   /usr/local/bin/inraidd
#   /etc/rc.d/rc.inraid
#   /usr/local/emhttp/plugins/inraid/{Inraid.page,icon.png,README.md}
#
# Env:
#   VERSION       plugin/package version (default 7.0.0-dev)
#   PLG_BASE_URL  base URL hosting inraid.plg + the .txz, used for the
#                 pluginURL (update checks) and the package download.
#                 Default: this repo's GitHub origin releases dir, else a
#                 github.com/OWNER placeholder that `make plg` warns about.
set -eu
cd "$(dirname "$0")/.."

VERSION=${VERSION:-7.0.0-dev}
ARCH=x86_64
BUILD=1
STAMP="inraid-$VERSION-$ARCH-$BUILD"
TXZ="build/$STAMP.txz"
OUT_PLG="build/inraid.plg"

if [ -z "${PLG_BASE_URL:-}" ]; then
  remote=$(git remote get-url origin 2>/dev/null || true)
  case "$remote" in
    git@github.com:*)
      repo=${remote#git@github.com:}
      PLG_BASE_URL="https://github.com/${repo%.git}/releases/download/v$VERSION"
      ;;
    https://github.com/*)
      PLG_BASE_URL="${remote%.git}/releases/download/v$VERSION"
      ;;
    *)
      PLG_BASE_URL="https://github.com/OWNER/inraid/releases/download/v$VERSION"
      ;;
  esac
fi

echo "==> version $VERSION, base URL $PLG_BASE_URL"

echo "==> building static inraidd"
CGO_ENABLED=0 go build -ldflags "-s -w -X inraid/internal/web.Version=$VERSION" \
  -o build/inraidd ./cmd/inraidd

echo "==> assembling $STAMP"
rm -rf "build/$STAMP"
PKG="build/$STAMP"
mkdir -p "$PKG/usr/local/bin" \
         "$PKG/usr/local/emhttp/plugins/inraid" \
         "$PKG/etc/rc.d"

install -m 755 build/inraidd "$PKG/usr/local/bin/inraidd"
install -m 755 plugin/rc.inraid "$PKG/etc/rc.d/rc.inraid"
install -m 644 plugin/Inraid.page "$PKG/usr/local/emhttp/plugins/inraid/Inraid.page"
install -m 644 plugin/icon.png "$PKG/usr/local/emhttp/plugins/inraid/icon.png"
cat > "$PKG/usr/local/emhttp/plugins/inraid/README.md" <<EOF
# Inraid Unraid plugin

inraidd runs alongside Unraid (it does not replace emhttp):

- Web GUI: http://<unraid-ip>:8082  (embedded on the Settings → Inraid page)
- Config:  shares Unraid's /boot/config (disk.cfg, share.cfg, docker.cfg, ...)
- Service: /etc/rc.d/rc.inraid {start|stop|restart|status}
- Tuning:  /boot/config/plugins/inraid/inraid.conf
             INRAID_ADDR=":8082"
             INRAID_CONFIG="/boot/config"
- Logs:    /var/log/inraidd.log

The package lives in /boot/config/plugins/inraid/ and is reinstalled by
Unraid at every boot (rc.local runs \`plugin install\` for every .plg there).
EOF

cat > "$PKG/slack-desc" <<EOF
inraid: Inraid - an Unraid clone packaged as an Unraid plugin
inraid: inraidd brings the parity array engine, user shares, Docker lifecycle,
inraid: users and flash backup, plus its own web GUI on port 8082. Runs
inraid: side-by-side with Unraid's emhttp on the same /boot/config.
inraid:
inraid: Homepage: https://github.com/OWNER/inraid
inraid:
EOF

tar --owner=0 --group=0 -cJf "$TXZ" -C "$PKG" .
rm -rf "$PKG"

MD5=$(md5sum "$TXZ" | cut -d' ' -f1)
echo "==> $TXZ md5 $MD5"

sed -e "s/@VERSION@/$VERSION/g" \
    -e "s/@MD5@/$MD5/g" \
    -e "s#@BASE_URL@#$PLG_BASE_URL#g" \
    plugin/inraid.plg > "$OUT_PLG"

case "$PLG_BASE_URL" in
  *OWNER*)
    echo "!! PLG_BASE_URL is the github.com/OWNER placeholder."
    echo "!! Set PLG_BASE_URL (or a git origin remote) and rerun 'make plg'"
    echo "!! so the plugin's update-check URL and package download resolve."
    ;;
esac

echo "==> wrote $TXZ"
echo "==> wrote $OUT_PLG"
echo "==> release assets: inraid.plg + $(basename "$TXZ") (host both at $PLG_BASE_URL)"