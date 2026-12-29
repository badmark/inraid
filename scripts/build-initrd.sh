#!/bin/sh
# scripts/build-initrd.sh — build the Inraid initrd (bzroot clone):
# busybox + inraidd + kernel modules + init script, packed as cpio.gz.
set -eu
cd "$(dirname "$0")/.."

OUT=${1:-build/bzroot}
KVER=$(uname -r)
mkdir -p build/initrd-root/{bin,sbin,proc,sys,dev,boot}

# 1. Busybox static (download once, cache).
BB=build/busybox
if [ ! -x "$BB" ]; then
    echo "downloading busybox static..."
    curl -fsSL -o "$BB" https://busybox.net/downloads/binaries/1.36.1-defango-x86_64-linux-musl/busybox || {
        # fallback: build host busybox
        cp "$(command -v busybox || echo /bin/busybox)" "$BB"
    }
    chmod +x "$BB"
fi
cp "$BB" build/initrd-root/bin/busybox

# 2. Init script.
cp boot/inraid-init build/initrd-root/init
chmod +x build/initrd-root/init

# 3. inraidd binary.
if [ ! -x build/inraidd ]; then
    echo "building inraidd..."
    make inraidd
fi
cp build/inraidd build/initrd-root/sbin/inraidd

# 4. Kernel modules for the running kernel (best effort).
if [ -d "/lib/modules/$KVER" ]; then
    mkdir -p "build/initrd-root/lib/modules"
    cp -a "/lib/modules/$KVER" "build/initrd-root/lib/modules/"
fi

# 5. Pack cpio.gz.
cd build/initrd-root
find . | cpio -o -H newc 2>/dev/null | gzip -9 > ../bzroot
cd ../..
mv build/bzroot "$OUT" 2>/dev/null || true
echo "initrd written to $OUT ($(du -h "$OUT" | cut -f1))"