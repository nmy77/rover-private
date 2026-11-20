#!/bin/sh
# Collect information about the boot process and the system (useful for debugging and porting).
# Run: sh /userdata/rover/discover.sh > /userdata/rover/discover.txt ; then adb pull it
echo "=== uname / cmdline"; uname -a; cat /proc/cmdline
echo "=== mounts"; cat /proc/mounts
echo "=== df"; df -h
echo "=== inittab"; cat /etc/inittab 2>/dev/null
echo "=== init.d"; ls -la /etc/init.d/ 2>/dev/null
for f in /etc/init.d/*; do echo "----- $f"; cat "$f"; done 2>/dev/null
echo "=== /usr/bin/*.sh"; for f in /usr/bin/*.sh /oem/*.sh /oem/usr/bin/*.sh; do [ -f "$f" ] && { echo "----- $f"; cat "$f"; }; done
echo "=== scripts referring to /userdata (hook candidates)"
grep -rl "userdata" /etc /usr/bin /oem 2>/dev/null | head -50
grep -rn "userdata" /etc/init.d /usr/bin/*.sh 2>/dev/null | head -80
echo "=== /userdata"; ls -la /userdata
echo "=== ps"; ps
echo "=== libs"; ls /oem/usr/lib /usr/lib 2>/dev/null | grep -iE "rockit|rkaiq|mpp|rga"
echo "=== video/serial"; ls -la /dev/video* /dev/ttyS* /dev/ttyUSB* 2>/dev/null
echo "=== iq"; ls /etc/iqfiles /oem/usr/share/iqfiles 2>/dev/null
echo "=== tun/wireguard"; ls -la /dev/net/tun 2>/dev/null; grep -iE "wireguard|tun" /proc/modules 2>/dev/null; zcat /proc/config.gz 2>/dev/null | grep -iE "CONFIG_(TUN|WIREGUARD)="
echo "=== net"; ifconfig; route -n; cat /tmp/resolv.conf 2>/dev/null
