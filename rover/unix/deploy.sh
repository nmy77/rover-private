#!/bin/sh
# Deploy rover-private to the rover over ADB (Linux/macOS). Usage: ./deploy.sh [usb]
set -e
ADB=${ADB:-adb}
cd "$(dirname "$0")"
DIST=../../dist; SCR=../scripts
for f in "$DIST/roveragent" "$DIST/camstream" "$SCR/agent.env"; do
  [ -f "$f" ] || { echo "ERROR: $f not found (see docs/install-rover.md)"; exit 1; }
done
[ "$1" = "usb" ] || $ADB connect 192.168.11.1:5555
$ADB wait-for-device
$ADB shell mkdir -p /userdata/rover
$ADB push "$DIST/roveragent" /userdata/rover/roveragent.new
$ADB push "$DIST/camstream" /userdata/rover/camstream.new
for f in start.sh stop.sh launch.sh noop.sh discover.sh autostart_install.sh autostart_remove.sh agent.env; do
  $ADB push "$SCR/$f" /userdata/rover/$f
done
[ -f "$SCR/ca.pem" ] && $ADB push "$SCR/ca.pem" /userdata/rover/ca.pem
$ADB shell "cd /userdata/rover && mv roveragent.new roveragent && mv camstream.new camstream && sed -i 's/\r$//' *.sh agent.env && chmod 755 roveragent camstream *.sh && md5sum roveragent camstream && (killall roveragent camstream 2>/dev/null; true)"
echo "Done. Enable private mode: $ADB shell sh /userdata/rover/start.sh"
