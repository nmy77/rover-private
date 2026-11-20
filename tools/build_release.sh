#!/bin/sh
# Build the rover release binaries into dist/ and write dist/SHA256SUMS.
#   roveragent - always (needs Go >= 1.22)
#   camstream  - if the toolchain, media SDK and libopus exist in third_party/ (see docs/building.md)
#                (or set ERM/TC/OPUS like for rover/camstream/build.sh)
set -e
ROOT=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$ROOT/dist"

echo "== roveragent"
(cd "$ROOT/rover/agent" && GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 \
  go build -trimpath -ldflags "-s -w" -o "$ROOT/dist/roveragent" .)

echo "== camstream"
if (cd "$ROOT/rover/camstream" && sh ./build.sh); then
  cp "$ROOT/rover/camstream/build/camstream" "$ROOT/dist/camstream"
else
  echo "camstream not built (toolchain/SDK missing) - see docs/building.md"
fi

cd "$ROOT/dist"
ls roveragent camstream 2>/dev/null | xargs sha256sum > SHA256SUMS
cat SHA256SUMS
