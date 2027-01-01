#!/bin/sh
# scripts/build-rootfs.sh — build the Inraid rootfs image (rootfs.ext4):
# Alpine minirootfs + inraidd + docker + samba + nfs + storage tools.
set -eu
cd "$(dirname "$0")/.."
mkdir -p build

ALPINE_VER=${ALPINE_VER:-3.20}
ROOTFS=build/rootfs.ext4
SIZE_MB=${SIZE_MB:-2048}

rm -rf build/rootfs && mkdir -p build/rootfs
curl -fsSL -o build/minirootfs.tar.gz "https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/releases/x86_64/alpine-minirootfs-${ALPINE_VER}.0-x86_64.tar.gz"
tar xzf build/minirootfs.tar.gz -C build/rootfs

# Install packages via apk inside the chroot.
cp /etc/resolv.conf build/rootfs/etc/resolv.conf 2>/dev/null || true
apk_packages="docker docker-cli samba nfs-utils hdparm smartmontools util-linux e2fsprogs xfsprogs btrfs-progs mdadm openrc sudo curl vim-less kmod iptables"
arch-chroot build/rootfs /sbin/apk add --no-cache $apk_packages || {
    # fallback without arch-chroot: use busybox chroot
    chroot build/rootfs /sbin/apk add --no-cache $apk_packages
}

# Install inraidd + init wrapper.
if [ ! -x build/inraidd ]; then make inraidd; fi
cp build/inraidd build/rootfs/sbin/inraidd

# Slackware package tool shims. Unraid plugins commonly run
# `upgradepkg --install-new --reinstall /path/to/pkg.txz` from their .plg
# FILE Run elements; on the clone rootfs these shims extract the txz into /
# and keep a minimal manifest in /var/log/packages, like Slackware's tools.
mkdir -p build/rootfs/usr/local/sbin build/rootfs/var/log/packages
cat > build/rootfs/usr/local/sbin/upgradepkg <<'EOF'
#!/bin/sh
# upgradepkg shim (inraid clone): extract .txz packages into /.
for a in "$@"; do
  case "$a" in -*) continue ;; esac
  [ -f "$a" ] || continue
  name=$(basename "$a" .txz)
  tar -xJf "$a" -C / || exit 1
  echo "$a" >> /var/log/packages/"$name"
done
exit 0
EOF
cat > build/rootfs/usr/local/sbin/installpkg <<'EOF'
#!/bin/sh
# installpkg shim (inraid clone): same as upgradepkg, flags ignored.
for a in "$@"; do
  case "$a" in -*) continue ;; esac
  [ -f "$a" ] || continue
  name=$(basename "$a" .txz)
  tar -xJf "$a" -C / || exit 1
  echo "$a" >> /var/log/packages/"$name"
done
exit 0
EOF
cat > build/rootfs/usr/local/sbin/removepkg <<'EOF'
#!/bin/sh
# removepkg shim (inraid clone): drops the package from the manifest.
# File-level removal is best-effort: Unraid plugin packages own few paths.
name="$1"
[ -n "$name" ] || exit 1
rm -f /var/log/packages/"$name"
exit 0
EOF
chmod +x build/rootfs/usr/local/sbin/upgradepkg build/rootfs/usr/local/sbin/installpkg build/rootfs/usr/local/sbin/removepkg

cat > build/rootfs/sbin/inraid-init <<'EOF'
#!/bin/sh
# Inraid system init: start services then the daemon.
mkdir -p /boot/config /mnt /var/run
/bin/sh /etc/inraid/rc.services 2>/dev/null || true
exec /sbin/inraidd -config /boot/config -addr :80
EOF
chmod +x build/rootfs/sbin/inraid-init

mkdir -p build/rootfs/etc/inraid
cat > build/rootfs/etc/inraid/rc.services <<'EOF'
#!/bin/sh
rcmd() { /sbin/"$@" >/var/log/"$1".log 2>&1 & }
[ -d /run ] || mkdir -p /run
/sbin/openrc start dbus 2>/dev/null
rcmd dockerd
rcmd smbd
rcmd nmbd
rcmd rpcbind
rcmd nfsdcld 2>/dev/null || true
EOF
chmod +x build/rootfs/etc/inraid/rc.services

# Pack into an ext4 image.
dd if=/dev/zero of="$ROOTFS" bs=1M count="$SIZE_MB" status=none
mkfs.ext4 -F -L INRAIDROOT "$ROOTFS"
mkdir -p build/mnt
mount -o loop "$ROOTFS" build/mnt
cp -a build/rootfs/. build/mnt/
umount build/mnt
rm -rf build/rootfs build/minirootfs.tar.gz
echo "rootfs written to $ROOTFS ($(du -h "$ROOTFS" | cut -f1))"
echo "Copy it onto the USB flash next to bzimage/bzroot as rootfs.ext4."