# Changelog

All notable changes are documented here. The project follows [semantic versioning](https://semver.org/).

## [Unreleased]

### Added
- Docs: [rtk-base-build.md](docs/rtk-base-build.md) — a full step-by-step guide to building your own RTK
  base station (Waveshare LC29H BS HAT + Raspberry Pi): hardware list, antenna placement, Raspberry Pi
  OS/UART setup, RTCM verification, RTKLIB `str2str` as a systemd service, survey-in, pointing the server
  at it (`RTK_SOURCE=tcp://…`) and verifying the fix. The "own base station" option in `rtk.md` now links
  to it.

## [1.2.0] - 2026-12-01

### Added
- Agent-side magnetometer (compass) calibration (`compass.go`): collects `mag[3]` during a turn,
  derives the hard-iron offset and soft-iron scale, picks the two horizontal axes and resolves the
  turn direction against the MCU heading; stored in `/userdata/rover/compass-cal.json`. Started/ended
  from the dashboard (*Compass calibration* buttons). Unit test in `compass_test.go`.
- Charging detection: the rover exposes no system-level charge signal, so the agent infers charging
  from the battery-percentage trend (rising over ~1 min) and shows a *charging* pill in the dashboard.
- Breakaway "kick": when a drive command is sent but the wheels report 0 RPM (static friction on a
  high-grip surface), the command is briefly boosted (bypassing the max-speed cap) so the rover breaks
  free, then returns to normal.
- Gamepad driving in the dashboard (Gamepad API): a controller paired to the computer over Bluetooth
  (e.g. a Google Stadia controller in BT mode) drives the rover with the left stick, with a STOP button
  and a live axis/button readout for mapping. No rover-side change — it reuses the `drive` messages.
- Gamepad speed levels and lights: D-pad up/down step the max-speed limiter (±10 %) and the A button
  toggles the headlights; both drive the existing dashboard controls and sync back from telemetry
  (`max_speed`, `lamp`). The button/axis mapping is configurable in the `Pad` object (see
  [usage.md](docs/usage.md#remapping-for-a-different-controller)).
- **Cockpit (HUD)** view (*🚗 Cockpit* button): a full-screen head-up display with the front camera
  filling the view, the rear camera as a mirrored rear-view mirror, a circular speedometer with an inner
  **speed-level ring** (⚡ %), battery/signal and a lights indicator, and a circular follow map.
  Fullscreen and Esc-to-close; it re-parents the existing camera canvases and map, so it adds no extra
  decoders and leaves the normal dashboard unchanged.

### Fixed
- Telemetry grid no longer jumps when a value wraps to two lines (e.g. RTK corrections): each value
  reserves two lines of height, so the whole block stays put.

### Changed
- Heading estimation reworked to be **compass-primary**: the calibrated compass plus a north offset
  learned from the GPS course is the main source and works at any speed (even standing still). The
  course itself is derived from RTK **position deltas** rather than the RMC course field, which a
  receiver stops reporting at low speed — this was the root cause of the rover freezing/spinning in
  grass. The gyroscope is no longer used for heading by default.
- Waypoint following drives in an **arc** instead of pivoting in place (keeps a forward component so
  the wheels roll), which lets the rover start on concrete/pavement where an in-place pivot stalls.
- After a compass (re)calibration the learned north offset is reset, so the first drive re-aligns it
  from the GPS course (a short "aligning" straight segment) instead of using a stale offset that would
  send the rover the wrong way.
- Pure-pursuit lookahead is decoupled from the arrival radius (floor 1.2 m, tunable with
  `NAV_LOOKAHEAD`): a tight RTK arrival radius no longer shortens the lookahead and makes the rover weave
  along the line. The radius now only decides when a waypoint counts as reached.

### Notes
- Dual-SIM investigation: both physical SIM slots on the EarthRover Mini+ work and route to the
  module's UIM1 line, so either slot can be used — but the EG25-G's second UIM line (`AT+QDSIM=1`)
  is not wired on this board, so there is no software dual-SIM / automatic failover. Use one slot.

## [1.1.0] - 2026-11-21

### Added
- GPS module detection (`$PQTMVERNO` / `$PAIR021`), RTK capability, accuracy estimate (GST or HDOP-based),
  correction age; shown in the dashboard with a colour-coded accuracy circle.
- RTK corrections: the server relays an NTRIP caster or raw TCP RTCM3 stream (e.g. an own base station) to
  rovers with the new *RTK corrections* switch; GGA upload for VRS networks; data usage counted.
- Mapy.com map layers (aerial with labels, basic, outdoor) when `MAPY_API_KEY` is set; layer choice remembered.
- Simulator: GPS noise model, RTK float/fix behaviour, gyroscope, ground-truth output; `tests/nav_test.py`
  and `tests/fake_caster.py`.

### Changed
- Waypoint navigation: line following (pure pursuit), pass detection, precise final stop, GPS latency
  compensation, fused gyro/GPS/compass heading with automatically learned gyro sign and bias; calibration
  stored in `/userdata/rover/nav-cal.json`.
- Arrival radius options 0.3–4 m (default 1.5 m); finer stored track with RTK-grade fixes.
- Optional GPS fix rate (`GPS_FIX_MS`).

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
