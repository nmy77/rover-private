#!/bin/sh
# Executed by the stock loop /usr/bin/frodobot.sh (via a bind mount over /usr/bin/frodobot.bin).
D=/userdata/rover
# camstream needs the rockit/rkaiq libraries shipped with the firmware
export LD_LIBRARY_PATH=/oem/usr/lib:/usr/lib:$LD_LIBRARY_PATH
exec $D/roveragent -config $D/agent.env >> /tmp/roveragent.log 2>&1
