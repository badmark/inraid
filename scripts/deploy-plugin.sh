#!/bin/sh
# scripts/deploy-plugin.sh — push the built plugin straight onto a running
# Unraid box and install it, no public URL / release server needed:
#
#   make plg-deploy TARGET=root@10.4.0.135
#
# Installs into the standard Unraid plugin locations:
#   /boot/config/plugins/inraid.plg          (plugin definition, top level)
#   /boot/config/plugins/inraid/*.txz        (package, reinstalled every boot)
# then runs `plugin install`, which is exactly what rc.local does at boot.
set -eu
TARGET=${1:?usage: deploy-plugin.sh root@host}
cd "$(dirname "$0")/.."

VERSION=${VERSION:-7.0.0-dev}
TXZ="build/inraid-$VERSION-x86_64-1.txz"
PLG="build/inraid.plg"

[ -f "$TXZ" ] && [ -f "$PLG" ] || {
  echo "==> artifacts missing, building"
  VERSION="$VERSION" sh scripts/build-plugin.sh
}

echo "==> staging plugin files on $TARGET"

# Clean any previous install first so `plugin install` takes the fresh path
# (the old remove method stops the daemon and purges the old package,
# including the whole /boot/config/plugins/inraid directory).
ssh "$TARGET" '
  if [ -L /var/log/plugins/inraid.plg ]; then
    echo "removing previous inraid install ..."
    plugin remove inraid.plg || true
  fi
'

ssh "$TARGET" 'mkdir -p /boot/config/plugins/inraid'
scp -q "$PLG" "$TARGET:/boot/config/plugins/inraid.plg"
scp -q "$TXZ" "$TARGET:/boot/config/plugins/inraid/inraid-$VERSION-x86_64-1.txz"

echo "==> plugin install (same path as boot)"
ssh "$TARGET" 'plugin install /boot/config/plugins/inraid.plg'

echo "==> service status"
ssh "$TARGET" '/etc/rc.d/rc.inraid status; tail -n 5 /var/log/inraidd.log 2>/dev/null || true'

echo ""
echo "Inraid plugin installed on $TARGET."
echo "  GUI:  http://$(echo "$TARGET" | sed 's/.*@//;s/:.*//'):8082"
echo "  Page: Unraid web GUI -> Settings -> Inraid"