# Architecture

## Components

```
rover                                   server                              browser
─────                                   ──────                              ───────
camstream ──stdout (framed)──► roveragent ══ wss /ws/rover ══► app.py ══ wss /ws/ui ══► app.js
          ◄──stdin (text)────           (Bearer token)        (relay)   (session cookie)
MCU  /dev/ttyS0  ◄──UCP──►  roveragent
GPS  /dev/ttyS2  ──NMEA──►  roveragent
LTE  /dev/ttyUSB2 ◄─AT──►   roveragent
```

### roveragent (Go, `rover/agent`)

A single static binary (no cgo) started by `launch.sh` in place of the stock `frodobot.bin`.

| File | Responsibility |
|---|---|
| `main.go` | Configuration (`agent.env`), startup, signal handling, `-sim` mode |
| `serial.go` | Raw termios serial port (syscall only) |
| `ucp.go`, `mcu.go` | UCP framing/CRC, motor commands, MCU reports, 500 ms keep-alive, light, IMU calibration |
| `gps.go` | NMEA parser (GGA/RMC/GSA), rate configuration of the LC29H receiver |
| `modem.go` | Quectel AT queries (operator, RSRP/RSRQ/SINR, mode) and `wwan0` counters |
| `camera.go` | Supervises the `camstream` process; demultiplexes its video/audio/JPEG output |
| `link.go` | WebSocket client: reconnect with back-off, command dispatch, telemetry loop, power saving |
| `nav.go` | Waypoint navigation (compass-primary heading, pure-pursuit arcs, breakaway kick, arrival radius, pause/abort rules) |
| `compass.go` | Agent-side magnetometer calibration and calibrated-heading computation |
| `sim.go` | Hardware simulator (fake MCU/GPS/camera) used by tests and for development on a PC |

### camstream (C, `rover/camstream`)

A helper process that owns the Rockchip media pipeline. It is controlled by line-based commands on stdin
and writes length-prefixed frames to a private stdout descriptor (the vendor libraries print log text to
stdout, so the real stdout is duplicated away and fd 1 is redirected to stderr).

stdin commands:

```
start <cam> <w> <h> <fps> <kbps>      start/reconfigure H.264 for camera 0/1
stop <cam>                            stop camera (also restarts the ISP for the next start)
idr <cam>                             request a keyframe
snap <cam> <w> <h> <q>                one JPEG snapshot
mic <0|1>  micvol <0-100>             rover microphone -> Opus
spk <0|1>  spkvol <0-100>             rover speaker (amplifier on/off)
aud <len>\n<bytes>                    one Opus packet to play on the speaker
```

### Server (`server/app.py`)

FastAPI + uvicorn, one file, no database.

* `/ws/rover` – rovers authenticate with `Authorization: Bearer <ROVER_TOKEN>`; the rover id comes from the
  query string. Several rovers can be connected at once (one shared token or one token per rover).
* `/ws/ui` – browsers authenticate with a signed session cookie obtained at `/login`.
* Every browser has its own send queue. A slow client drops video until the next keyframe instead of slowing
  down other viewers or the rover.
* When no browser has watched a rover for `AUTO_OFF_SEC`, the server switches its cameras and audio off and
  reduces telemetry to `IDLE_TEL_HZ`.
* Persistent data in `DATA_DIR` (`/data` in Docker): GPS tracks (`track_<rover>_<date>.jsonl`, a point is stored
  only after moving ≥ ~2 m), snapshots (`snaps/`), data counters (`usage.json`).

HTTP endpoints: `/`, `/login`, `/logout`, `/api/config` (map key, RTK availability), `/api/rovers`, `/api/snaps`, `/snaps/<file>`,
`/api/snap/<rover>/<cam>.jpg` (latest snapshot).

## WebSocket protocol

### Text messages (JSON)

Dashboard → server → rover (the server forwards unknown types unchanged):

| `t` | Fields | Meaning |
|---|---|---|
| `drive` | `lin`, `ang` (−1…1) | Drive command; must be repeated (dashboard sends 10 Hz) |
| `stop` / `estop` | | Soft stop / emergency stop (estop also aborts navigation) |
| `cam` | `cam` (`front`/`rear`), `on`, `w`, `h`, `fps`, `kbps` | Camera on/off/reconfigure |
| `idr` | `cam` | Request keyframe |
| `snap` | `cam`, `w`, `h`, `q` | JPEG snapshot |
| `lamp` | `on` | Headlight |
| `maxspeed` | `v` (0…1) | Speed limit |
| `tel` | `hz` | Telemetry rate |
| `spk` / `mic` | `on`, `v` | Speaker / microphone with volume |
| `nav` | `cmd` = `start` (+ `wps` `[[lat,lon],…]`, `speed`, `radius`), `pause`, `resume`, `abort` | Waypoints |
| `eco` | `on` | Power-saving mode |
| `imucal` | `type`, `start` | Compass calibration |
| `sys` | `cmd` = `reboot` / `restart-agent` | Service commands |

Handled by the server itself: `select` (switch rover), `sub` (which cameras this browser wants),
`clear_track` (delete stored track), `rtk` (`on`: RTK corrections for the selected rover).

Rover → dashboard: `tel` (telemetry: `mcu`, `gps`, `lte`, `sys`, `cams`, `audio`, `nav`, `eco`, `ws`, `up`;
the server adds `srv` with viewers and data usage), `err`. Server → dashboard: `hello`, `rover` (online
state), `snapsaved`, `track_cleared`.

### Binary messages

Rover → server → dashboard:

```
byte 0     stream: 0 = front camera, 1 = rear camera, 2 = audio
byte 1     flags:  1 = keyframe, 2 = JPEG snapshot, 4 = Opus
bytes 2-3  reserved
bytes 4-7  pts (u32, little-endian, ms)
bytes 8-   payload (H.264 Annex-B access unit, JPEG file or Opus packet)
```

Dashboard → server → rover: `0x10` followed by one Opus packet (push-to-talk audio).

Server → rover: `0x20` followed by RTCM3 correction data, written unchanged to the GPS receiver.

## RTK relay

`RTKRelay` in `app.py` connects to `RTK_SOURCE` only while at least one online rover has RTK switched on.
For NTRIP it sends an NTRIP 1.0 request with Basic authentication and periodically a GGA sentence built
from the rover's telemetry (required by VRS casters). The stream is forwarded to every rover with RTK on
and counted as `rtk` in the data usage.

## Navigation and heading

Waypoint navigation runs entirely on the rover (`nav.go`), so it survives short LTE drop-outs.

**Heading** is estimated from three sources, fused in `updateHeading` (runs every 100 ms, so manual
driving also calibrates it):

* **Calibrated compass + north offset** — the main source. The magnetometer is calibrated on the agent
  (`compass.go`): during a turn it collects `mag[3]`, derives the hard-iron offset and soft-iron scale,
  picks the two horizontal axes and resolves the turn direction against the MCU heading. The resulting
  heading is relative to the compass's own reference; a **north offset** (`off`) learned from the GPS
  course aligns it to true north. This source works at any speed, even standing still.
* **GPS course from RTK position deltas** — used until the north offset is learned. The course is computed
  from the change in position (centimetre-accurate with RTK), **not** from the NMEA RMC course field, which
  the receiver stops reporting below walking pace. Relying on the RMC field was the original cause of the
  rover freezing or spinning once it slowed down in grass.
* **Gyroscope** — sign and bias are learned automatically, but it is **not** used for heading by default
  (GPS + compass are enough and the gyro added drift).

After a compass (re)calibration the north offset is **reset** (`ResetOff`), because a new calibration
changes the compass reference; the first subsequent drive goes straight for a moment ("aligning") to
re-learn the offset from the GPS course, instead of using a stale offset that would steer the wrong way.

**Path following** is pure pursuit along the line from the previous waypoint (or the start position) to
the next, aiming at a point `lookahead` metres ahead so lateral error is corrected rather than accumulated.
The lookahead is decoupled from the arrival radius (floor 1.2 m, overridable with `NAV_LOOKAHEAD`): the
radius only decides when a waypoint is reached, so a tight RTK radius gives a precise stop without making
the rover weave along the line. A waypoint counts as reached inside the arrival radius, or when the rover
passes it (crosses the perpendicular) close enough — no circling a point that GPS noise has moved.

**Motion control** turns towards the target while keeping a forward component, so the rover drives in an
**arc** rather than pivoting in place: rolling friction is far lower than the breakaway torque needed to
scrub all four wheels sideways on a high-grip surface. If a command is sent but the wheels report 0 RPM
(stuck), a short **breakaway kick** briefly boosts the command — bypassing the max-speed cap — until the
wheels break free.

## Safety mechanisms

* The MCU stops the motors 500 ms after the last received command; the agent only keeps sending motion
  while it receives fresh `drive` commands (`DRIVE_TIMEOUT_MS`).
* Navigation pauses on manual driving, emergency stop, or after `NAV_LINK_TIMEOUT_S` without a server link.
* The agent never sends a non-zero firmware version field in motor frames (that would start the MCU's OTA
  update mode).
