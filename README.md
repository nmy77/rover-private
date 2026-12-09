# rover-private

**Private, self-hosted control stack for the FrodoBots EarthRover Mini+ — no Agora, no vendor cloud.**

`rover-private` replaces the stock rover application (`frodobot.bin`, which talks to Agora and the vendor's
cloud) with a small open agent that connects **outbound** to a server **you** run. You get a web dashboard
with live video, a map, driving controls, two-way audio, waypoint navigation and a power-saving mode — over
Wi-Fi or the rover's own LTE modem, even behind carrier-grade NAT.

Nothing is written to the rover's read-only root filesystem. Private mode uses bind mounts only, so a
**reboot always returns the rover to the stock firmware** unless you explicitly install the autostart hook.

> **Not affiliated with FrodoBots.** This is an independent community project. Using it may void your
> warranty and will disconnect the rover from the FrodoBots network and its games/rewards while private mode
> is active. You are responsible for operating the rover safely and legally. See [Disclaimer](#disclaimer).

---

## Features

| Area | What you get |
|---|---|
| **Video** | Front and rear cameras, H.264 decoded in the browser (WebCodecs). Per-camera on/off and presets from 320×180 @ 5 fps / 120 kb/s up to 1280×720 @ 20 fps. One-shot JPEG snapshots shown as a still overlay and saved on the server. |
| **Data saving** | Cameras and audio switch off automatically when nobody is watching; sparse telemetry without viewers; live data counters (today / this month). |
| **Map** | OpenStreetMap or Mapy.com (aerial imagery up to zoom 19, basic, outdoor) with the rover position, heading and an accuracy circle; stored GPS track (with a button to delete it). |
| **Positioning** | GPS module detection, accuracy estimate, optional **RTK corrections** (NTRIP caster or your own base station) relayed by the server for centimetre accuracy on RTK-capable modules. |
| **Driving** | Virtual joystick, W A S D / arrow keys, or a **game controller** (configurable mapping), speed limit, emergency stop (space). 10 Hz command stream with a 500 ms watchdog in the MCU. |
| **Cockpit (HUD)** | Full-screen head-up view: front camera, rear-view mirror, circular speedometer with a speed-level ring, and a follow map. |
| **Audio** | Listen to the rover microphone, rover speaker on/off with volume, push-to-talk (hold button or `T`, or toggle). Opus 16 kHz, echo cancellation on the rover. |
| **Waypoints** | Click points on the map; the rover follows the lines between them and stops at the last one. Fused gyro/GPS/compass heading, GPS latency compensation, pass detection. Pause/resume/abort, adjustable speed and arrival radius; pauses automatically on manual input or link loss. |
| **Power saving** | One switch: telemetry once per minute, half speed, lowest camera resolution only, audio disabled, fewer LTE wake-ups. Persists across agent restarts. |
| **Lights & service** | Headlight toggle, compass calibration, restart agent, reboot rover. |
| **Connectivity** | Wi-Fi or LTE (Quectel EG25-G). The rover only makes an outbound `wss://` connection, so no public IP or port forwarding is needed on the rover side. |
| **Deployment** | Any Linux VPS/cloud VM (incl. Azure), Synology NAS (Container Manager), or a local PC for testing. Automatic HTTPS via Caddy + Let's Encrypt. |

## Architecture

```
 ┌──────────── rover (RV1106, Linux) ────────────┐                 ┌──────── your server ────────┐
 │                                               │                 │                             │
 │  MCU (UART, UCP) ◄─┐                          │   wss:// (TLS)  │   Caddy (HTTPS, LE certs)   │
 │  GPS (NMEA)     ◄──┼── roveragent (Go) ───────┼───────────────► │        │                    │
 │  LTE modem (AT) ◄──┘        │  stdin/stdout   │  outbound only  │   app.py (FastAPI relay)    │
 │                     camstream (C, Rockchip    │  Bearer token   │   tracks, snapshots, usage  │
 │                     MPI: H.264/JPEG, Opus)    │                 │        │ wss:// + cookie    │
 └───────────────────────────────────────────────┘                 └────────┼────────────────────┘
                                                                            ▼
                                                                   browser dashboard
                                                                   (WebCodecs, Leaflet)
```

* **`rover/agent`** – `roveragent`, a static Go binary. Talks to the motor MCU over the UCP serial protocol,
  reads GPS and modem status, runs waypoint navigation, and relays everything over one WebSocket.
* **`rover/camstream`** – `camstream`, a C helper using the Rockchip media stack (rockit/rkaiq) for both
  cameras (H.264 + JPEG) and audio (capture with AEC/AGC, Opus encode/decode, playback).
* **`server`** – a single-file FastAPI relay plus a static dashboard (no build step, no framework).

Details: [docs/architecture.md](docs/architecture.md) · [docs/hardware-and-protocol.md](docs/hardware-and-protocol.md)

## Quick start

1. **Run the server** – on a VPS, NAS or locally → [docs/deploy-server.md](docs/deploy-server.md)
   ```sh
   cd server
   cp .env.example .env        # set ROVER_TOKEN, DASH_PASSWORD, SECRET, DOMAIN
   docker compose up -d --build
   ```
2. **Get the rover binaries** – download `roveragent` and `camstream` from the
   [Releases](../../releases) page into `dist/`, or build them yourself → [docs/building.md](docs/building.md)
3. **Install on the rover over ADB** → [docs/install-rover.md](docs/install-rover.md)
   ```sh
   cp rover/scripts/agent.env.example rover/scripts/agent.env   # SERVER_URL + ROVER_TOKEN
   rover/unix/deploy.sh            # or rover\windows\deploy.bat
   adb shell sh /userdata/rover/start.sh
   ```
4. **Open `https://your-domain/`**, log in, and drive → [docs/usage.md](docs/usage.md)

> The dashboard must be opened over **HTTPS** (or `localhost`): browsers only allow WebCodecs video decoding
> and the microphone in a secure context.

## Repository layout

```
rover/
  agent/        Go source of roveragent (+ unit tests, hardware simulator)
  camstream/    C source of camstream (cameras + audio) and build.sh
  scripts/      shell scripts copied to /userdata/rover on the rover, agent.env.example
  windows/      deploy.bat, start_rover.bat (ADB helpers for Windows)
  unix/         deploy.sh (ADB helper for Linux/macOS)
server/         app.py, dashboard (static/), Dockerfile, compose files, Caddyfile
tests/          end-to-end test against the simulator
docs/           documentation
dist/           (not in git) release binaries for the rover
```

## Documentation

| Document | Contents |
|---|---|
| [architecture.md](docs/architecture.md) | Components, message flow, WebSocket protocol |
| [hardware-and-protocol.md](docs/hardware-and-protocol.md) | Rover hardware, UCP motor protocol, video/audio pipeline |
| [install-rover.md](docs/install-rover.md) | ADB access, deploying, CA bundle, autostart, reverting |
| [deploy-server.md](docs/deploy-server.md) | Local, VPS/Azure, Synology NAS, LTE considerations |
| [usage.md](docs/usage.md) | Dashboard, audio, waypoints, power saving, data usage |
| [rtk.md](docs/rtk.md) | Precise positioning: RTK corrections, base station, navigation accuracy, maps |
| [rtk-base-build.md](docs/rtk-base-build.md) | Build your own RTK base station (LC29H BS + Raspberry Pi): hardware, setup, config |
| [building.md](docs/building.md) | Building roveragent and camstream from source |
| [troubleshooting.md](docs/troubleshooting.md) | Common problems and fixes |
| [privacy-notes.md](docs/privacy-notes.md) | What the stock firmware connects to and what private mode disables |
| [publishing.md](docs/publishing.md) | Maintainer guide: publishing this repo and releases on GitHub |

## Status

Tested on an EarthRover Mini+ (Rockchip RV1106, MCU firmware as shipped in 2025/2026):
telemetry, GPS, cameras, LTE, autostart and Synology deployment on real hardware; audio, waypoint navigation
and power saving on hardware and in the simulator. Other EarthRover models are **not** supported (different
hardware).

## Disclaimer

This software is provided "as is", without warranty of any kind (see [LICENSE](LICENSE)). It modifies how
your rover operates. A moving robot can injure people, animals or property — always supervise it, respect
local laws on robots on public paths, and be ready to use the emergency stop. Vehicle behaviour on link loss
relies on the MCU watchdog (motors stop 0.5 s after the last command) and on the navigation link timeout.

"FrodoBots" and "EarthRover" are trademarks of their respective owners and are used here only to identify
compatible hardware.

## License

[MIT](LICENSE). Bundled third-party code: Leaflet (BSD-2-Clause, see `server/static/vendor/LEAFLET-LICENSE`).
Release builds of `camstream` statically link libopus (BSD-3-Clause) and dynamically link the Rockchip media
libraries already present on the rover.
