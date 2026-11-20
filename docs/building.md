# Building from source

Prebuilt binaries are attached to each GitHub release. Build yourself if you want to change the code or
verify the release.

`tools/build_release.sh` builds both binaries into `dist/` and writes `dist/SHA256SUMS`.

## roveragent (Go)

Requires Go ≥ 1.22. No C toolchain is needed – the binary is fully static.

```sh
cd rover/agent
go test ./...
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o ../../dist/roveragent .
```

On Windows (PowerShell):

```powershell
cd rover\agent
$env:GOOS="linux"; $env:GOARCH="arm"; $env:GOARM="7"; $env:CGO_ENABLED="0"
go build -trimpath -ldflags "-s -w" -o ..\..\dist\roveragent .
```

### Simulator

`roveragent -sim` fakes the MCU, GPS and cameras (camera frames via `ffmpeg` if installed), so the whole
stack can be developed on a PC:

```sh
cd server && ./run_local.sh &                       # DASH_PASSWORD=password, ROVER_TOKEN=testtoken
cat > /tmp/agent.env <<EOF
SERVER_URL=ws://127.0.0.1:8080/ws/rover
ROVER_ID=sim1
ROVER_TOKEN=testtoken
EOF
cd rover/agent && go run . -sim -config /tmp/agent.env &
pip install websockets && python tests/e2e_test.py   # prints "E2E OK"
```

## camstream (C, cross-compiled)

camstream links against the Rockchip media libraries that are already on the rover, so it needs their
headers and the matching uClibc toolchain. Build on Linux or WSL:

```sh
mkdir -p third_party && cd third_party
# Rockchip media headers + libraries (published by FrodoBots for the EarthRover Mini)
git clone --depth 1 https://github.com/frodobots-org/earth-rover-mini.git
# RV1106 uClibc cross toolchain
git clone --depth 1 https://github.com/deerpi/arm-rockchip830-linux-uclibcgnueabihf.git tc
# libopus
git clone --depth 1 -b v1.5.2 https://github.com/xiph/opus.git
cd opus
cmake -S . -B build-arm -DCMAKE_SYSTEM_NAME=Linux -DCMAKE_SYSTEM_PROCESSOR=arm \
  -DCMAKE_C_COMPILER=$PWD/../tc/bin/arm-rockchip830-linux-uclibcgnueabihf-gcc \
  -DCMAKE_BUILD_TYPE=Release -DOPUS_FIXED_POINT=ON -DOPUS_DISABLE_INTRINSICS=ON \
  -DOPUS_BUILD_PROGRAMS=OFF -DOPUS_BUILD_TESTING=OFF -DBUILD_SHARED_LIBS=OFF
cmake --build build-arm -j
cd ../../rover/camstream
sh build.sh            # -> build/camstream
```

`build.sh` reads the paths from `ERM`, `TC` and `OPUS` if you keep these trees elsewhere.

Notes:

* `OPUS_DISABLE_INTRINSICS=ON` is required – the NEON intrinsics in libopus do not link with this toolchain.
* `third_party/` is in `.gitignore`; do not commit vendor SDKs or toolchains.
* Check the result with `file build/camstream` – it must say *ARM, EABI5, interpreter /lib/ld-uClibc.so.0*.

## Server

Nothing to build. `pip install -r server/requirements.txt` and run uvicorn, or use the Dockerfile.
