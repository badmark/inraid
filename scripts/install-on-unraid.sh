#!/bin/sh
# scripts/install-on-unraid.sh — install Inraid side-by-side on a running
# Unraid box (or any Linux with a Unraid-style /boot/config). Does NOT
# replace Unraid's own emhttpd; runs inraidd on a separate port so you can
# compare. Usage: install-on-unraid.sh root@10.4.0.135
set -eu
TARGET=${1:?usage: install-on-unraid.sh root@host}
cd "$(dirname "$0")/.."

make inraidd
ssh "$TARGET" 'mkdir -p /opt/inraid'
scp build/inraidd "$TARGET:/opt/inraid/inraidd"
ssh "$TARGET" 'cat > /etc/rc.d/rc.inraidd <<'"'"'EOF'"'"'
#!/bin/sh
# Start the Inraid management daemon
case $1 in
  start)
    /opt/inraid/inraidd -config /boot/config -addr :8082 &
    ;;
  stop)
    pkill -f /opt/inraid/inraidd
    ;;
  restart)
    $0 stop; sleep 1; $0 start
    ;;
esac
EOF
chmod +x /etc/rc.d/rc.inraidd
if [ -x /etc/rc.d/rc.inraidd ]; then /etc/rc.d/rc.inraidd restart; fi'

echo "Inraid installed on $TARGET at :8082 (config shared with Unraid's /boot/config)."