#!/bin/sh
# Cross-compile camstream (cameras + audio) for the RV1106 (Linux/WSL). See docs/building.md.
#   ERM  = <earth-rover-mini>/Software/Linux/toolchain/media   (Rockchip media headers + libs)
#   TC   = arm-rockchip830-linux-uclibcgnueabihf toolchain
#   OPUS = libopus source tree with a static ARM build in build-arm/
set -e
ERM=${ERM:-../../third_party/earth-rover-mini/Software/Linux/toolchain/media}
TC=${TC:-../../third_party/tc}
OPUS=${OPUS:-../../third_party/opus}
CC=$TC/bin/arm-rockchip830-linux-uclibcgnueabihf-gcc
I="-I$ERM/include -I$ERM/include/sample_comm -I$ERM/include/rkaiq -I$ERM/include/rkaiq/uAPI2 \
 -I$ERM/include/rkaiq/algos -I$ERM/include/rkaiq/common -I$ERM/include/rkaiq/xcore \
 -I$ERM/include/rkaiq/iq_parser_v2 -I$ERM/include/rkaiq/iq_parser -I$OPUS/include"
mkdir -p build
$CC -O2 -Wall -DISP_HW_V32 $I camstream.c audio.c -L$ERM/lib $OPUS/build-arm/libopus.a -Wl,--as-needed \
  -Wl,--start-group -lsample_comm -lrockit_full -lrkaiq -lrockchip_mpp -lrga -ldrm -Wl,--end-group \
  $OPUS/build-arm/libopus.a -lm -lpthread -Wl,--allow-shlib-undefined -s -o build/camstream
echo "OK: build/camstream"
