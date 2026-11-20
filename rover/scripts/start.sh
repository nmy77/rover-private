#!/bin/sh
# Enable private mode: the stock frodobot.bin (Agora / AWS IoT) is replaced by roveragent.
# Nothing is written to the read-only rootfs - only bind mounts are used, so REBOOT = stock firmware.
#
#   /usr/bin/frodobot.sh (stock loop: "while true; /usr/bin/frodobot.bin; sleep 5")
#   -> after the bind mount it runs /userdata/rover/launch.sh instead of frodobot.bin

D=/userdata/rover
cd $D || exit 1
chmod +x $D/roveragent $D/camstream $D/launch.sh $D/noop.sh 2>/dev/null

log() { echo "[rover-private] $*"; echo "$(date) $*" >> /tmp/rover-private.log; }

# 1) frodobot.bin -> our launcher
if ! grep -q " /usr/bin/frodobot.bin " /proc/mounts; then
  mount --bind $D/launch.sh /usr/bin/frodobot.bin && log "bind: frodobot.bin -> launch.sh"
fi

# 2) chisel = reverse SSH tunnel to a vendor server. Disabled in private mode (KEEP_CHISEL=1 keeps it).
if [ "${KEEP_CHISEL:-0}" != "1" ]; then
  for c in /usr/bin/chisel /usr/sbin/chisel /oem/usr/bin/chisel; do
    if [ -f "$c" ] && ! grep -q " $c " /proc/mounts; then
      mount --bind $D/noop.sh "$c" && log "bind: $c -> noop"
    fi
  done
  killall chisel 2>/dev/null
fi

# 3) stop the running stock process (the loop restarts it within 5 s - now as roveragent)
killall frodobot.bin 2>/dev/null
sleep 1
killall -9 frodobot.bin 2>/dev/null
log "stock frodobot.bin stopped, the frodobot.sh loop will start roveragent"
