#!/bin/sh
# Return to the stock firmware without rebooting (or simply reboot).
for m in /usr/bin/frodobot.bin /usr/bin/chisel /usr/sbin/chisel /oem/usr/bin/chisel; do
  grep -q " $m " /proc/mounts && umount "$m" && echo "umount $m"
done
killall roveragent camstream 2>/dev/null
echo "the stock frodobot.bin will start within 5 s (frodobot.sh loop)"
