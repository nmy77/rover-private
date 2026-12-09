# Precise positioning (RTK) and localisation

## What determines the accuracy

| Mode | Typical horizontal accuracy | What is needed |
|---|---|---|
| GPS (fix type 1) | 1.5–3 m | open sky |
| SBAS / EGNOS (fix type 2) | ~1 m | open sky; the LC29H(AA) uses EGNOS automatically in Europe |
| RTK float (fix type 5) | 0.2–0.5 m | RTK-capable module + correction data |
| RTK fixed (fix type 4) | 1–3 cm | RTK-capable module + correction data from a base ≤ ~10 km away + open sky |

The dashboard shows the fix type and the estimated accuracy in the 🛰 pill, and draws an accuracy circle
around the rover (blue = SBAS, yellow = RTK float, green = RTK fixed).

## Which GPS module does my rover have?

The EarthRover Mini+ uses a Quectel **LC29H**. Only the **BA, DA and EA** variants can compute RTK; the
**AA** variant cannot (it supports SBAS instead). `roveragent` asks the module for its firmware version at
start-up; the result is shown in the telemetry panel as *GPS module: LC29H(xx) · RTK yes/no* and in the agent
log (`gps: module …`).

If your rover reports `AA`, corrections have no effect – the improved navigation (below) still helps.

## Getting correction data

The server connects to one correction source and relays the RTCM3 stream to every rover with the
**📡 RTK corrections** switch on (about 1–3 MB per hour per rover over LTE). Configure it in `server/.env`:

```sh
# NTRIP caster (network or single base)
RTK_SOURCE=ntrip://user:password@caster.example.com:2101/MOUNTPOINT
# or raw RTCM3 over TCP, e.g. your own base station
RTK_SOURCE=tcp://192.168.1.50:5000
```

Special characters in the user name or password must be URL-encoded (`@` → `%40`, `:` → `%3A`).
The server periodically sends the rover position to the caster (`RTK_GGA_SEC`), which network (VRS)
casters require.

### Option 1 – your own base station (recommended)

A second LC29H in base mode, e.g. **LC29H(BS)**, with a multi-band antenna under open sky produces
corrections that exactly match the rover's L1/L5 signals. Accuracy degrades with distance
(≈ 1 cm + 1 mm per km); within a few km of home you get a reliable RTK fix, and it costs nothing to run.

The short version: a Raspberry Pi reads the base over UART and publishes the RTCM3 stream on TCP with
RTKLIB `str2str`, then `RTK_SOURCE=tcp://<pi-ip>:5000`. A full step-by-step build — hardware, Raspberry Pi
setup, `str2str` service, survey-in and verification — is in
**[rtk-base-build.md](rtk-base-build.md)**.

Optionally share your base on RTK2go so others can use it too.

### Option 2 – a national or commercial network

* **Slovakia: SKPOS** (`skpos.gku.sk`) – paid NTRIP network service with VRS. Use the RTCM 3.x mountpoint.
  Check that the stream contains the signals the LC29H uses (GPS L1/L5, Galileo E1/E5a, BeiDou B1I/B2a);
  networks that only provide L1/L2 give slower or no fixes with this receiver.
* Other countries: national services (e.g. CZEPOS, APOS, SAPOS), or commercial networks (GEODNET, …).

### Option 3 – community casters

RTK2go (`rtk2go.com:2101`, user name = your e-mail address) and Centipede list free bases. Pick a base
close to where the rover drives (preferably < 10 km) that broadcasts MSM messages for several
constellations.

## Navigation improvements (all modules)

Independent of RTK, the waypoint navigation uses:

* **GPS latency compensation** – the 1 Hz position is extrapolated to the current moment along the heading.
* **Compass-primary heading** – the calibrated magnetometer plus a north offset learned from the GPS
  course is the main source and works at any speed, even standing still. The course is derived from RTK
  **position deltas** (not the NMEA RMC course field, which the receiver drops at low speed). The telemetry
  shows the heading source (`compass`, `motion`) and the compass-calibration/gyroscope state. See
  [architecture.md](architecture.md#navigation-and-heading) for the full design.
* **Arc following with a breakaway kick** – the rover keeps a forward component while turning (drives in an
  arc) so the wheels roll, and briefly boosts a stalled command to break static friction, which lets it
  start on concrete/pavement where an in-place pivot would stall.
* **Line following** – the rover follows the straight line between waypoints (pure pursuit) instead of
  just pointing at the next waypoint; the status line shows the distance from the line.
* **Pass detection** – a waypoint also counts as reached when the rover has driven past it, so it never
  circles around a point that GPS noise moved. The final waypoint uses half the arrival radius.

Choose the arrival radius according to the accuracy: 1–1.5 m with SBAS, 0.3–0.5 m with an RTK fix.

Simulator results (square of 15 m, tests/nav_test.py, true position):

| | Distance from planned path (rms) | Stop error at the final waypoint |
|---|---|---|
| previous version, SBAS | 0.59 m | 1.11 m |
| this version, SBAS | 0.39 m | 0.6–0.7 m |
| this version, RTK fixed | 0.11 m | 0.13 m |

Real-world results depend on the sky view, the GPS antenna placement and the surface (wheel slip).

## Maps

With `MAPY_API_KEY` set, the map offers Mapy.com layers: **aerial** (with labels, native zoom 19 in
Slovakia, Czechia, Austria, Poland and more), **basic** and **outdoor**, in addition to OpenStreetMap. The
aerial layer makes it easy to place waypoints precisely on paths. The key is passed to the browser to load
tiles; tile requests count against your Mapy.com quota.
