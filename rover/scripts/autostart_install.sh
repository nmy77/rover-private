#!/bin/sh
# Start the private mode automatically after boot.
# Hook: /etc/init.d/S99_auto_reboot (a Rockchip test script) runs
#       "source /data/cfg/rockchip_test/power_lost_test.sh &" at boot if that file exists.
# Works only if /data lives on the writable /userdata partition.

T=$(readlink -f /data 2>/dev/null)
echo "/data -> ${T:-?}"
if ! touch /data/.rw_test 2>/dev/null; then
  echo "ERROR: /data is not writable (squashfs) - this hook cannot be used."
  exit 1
fi
rm -f /data/.rw_test

if [ -e /oem/rockchip_test/auto_reboot.sh ] || [ -e /data/cfg/rockchip_test/auto_reboot.sh ]; then
  echo "WARNING: auto_reboot.sh (test reboot loop) exists - aborting, nothing installed."
  exit 1
fi

mkdir -p /data/cfg/rockchip_test
cat > /data/cfg/rockchip_test/power_lost_test.sh <<'EOF'
# rover-private autostart - executed by /etc/init.d/S99_auto_reboot at boot
# Disable without removing: touch /userdata/rover/disable_autostart
if [ ! -f /userdata/rover/disable_autostart ]; then
  ( sleep 15; echo "$(date) autostart" >> /tmp/rover-private.log; sh /userdata/rover/start.sh >> /tmp/rover-private.log 2>&1 ) &
fi
EOF
chmod 644 /data/cfg/rockchip_test/power_lost_test.sh
rm -f /userdata/rover/disable_autostart
sync
echo "OK: autostart installed -> /data/cfg/rockchip_test/power_lost_test.sh"
echo "Disable: touch /userdata/rover/disable_autostart   |   Remove: sh /userdata/rover/autostart_remove.sh"
