# Changelog

All notable changes are documented here. The project follows [semantic versioning](https://semver.org/).

## [Unreleased]

## [1.0.0] - 2026-11-20

First public release.

### Added
- `roveragent`: UCP motor control with watchdog, GPS (LC29H), LTE status (EG25-G), outbound WebSocket link
  with reconnect, telemetry, hardware simulator.
- `camstream`: front/rear H.264 streaming with on-the-fly presets, JPEG snapshots, microphone (AEC/AGC,
  Opus) and speaker playback.
- Server: FastAPI relay with per-viewer queues, automatic camera/audio off without viewers, data usage
  counters, GPS track storage and deletion, snapshot gallery, password login, multiple rovers.
- Dashboard: video (WebCodecs), map with track, joystick/keyboard driving, emergency stop, headlight,
  two-way audio with push-to-talk, waypoint navigation, power-saving mode, service actions.
- Rover scripts: private mode via bind mounts, autostart hook, diagnostics; deploy scripts for Windows and
  Linux/macOS.
- Deployment: Docker + Caddy for VPS/Azure, Synology NAS compose file, local run scripts.
