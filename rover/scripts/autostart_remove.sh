#!/bin/sh
# Remove the autostart hook - the stock firmware runs after the next reboot.
rm -f /data/cfg/rockchip_test/power_lost_test.sh
rmdir /data/cfg/rockchip_test /data/cfg 2>/dev/null
sync
echo "autostart removed - the stock firmware will run after reboot"
