# Using the dashboard

Open `https://<your-domain>/` and log in with `DASH_PASSWORD`. If several rovers are connected, pick one in
the selector at the top left.

## Header

| Pill | Meaning |
|---|---|
| online/offline | WebSocket link between rover and server |
| 🔋 | Battery % and voltage |
| 📶 | LTE mode, signal bars, RSRP |
| 🛰 | GPS satellites and fix type |
| ⇅ | Data received from the rover today / this month (≈ LTE uplink) |
| POWER SAVING | Shown while power-saving mode is active |

## Cameras

* The switch turns a camera on or off. Cameras start **off** and switch off automatically when no browser
  watches the rover for `AUTO_OFF_SEC`.
* The preset selector changes resolution, frame rate and bitrate on the fly.
* 📷 takes a single JPEG snapshot – the cheapest way to look around on LTE. It is shown as a still image over
  the video (with download and *live view* buttons) and saved on the server (*📁 Saved snapshots*).
* Approximate data use per camera: Eco ≈ 55 MB/h, Standard ≈ 160 MB/h, Quality ≈ 360 MB/h, HD ≈ 680 MB/h.

## Driving

* Joystick (mouse/touch) or **W A S D** / arrow keys. **Space** = emergency stop.
* *Max. speed* limits the speed for manual driving.
* The rover stops automatically if no command arrives for 0.5 s (e.g. when the link drops or the browser
  tab loses focus).

## Light, telemetry

* *Light* toggles the headlight.
* *Telemetry* sets the update rate (every 5 s … 2× per second). The telemetry panel shows MCU state, battery,
  wheel RPM, compass heading, GPS, LTE quality, CPU temperature, uptime and the number of viewers.

## Audio

Requires HTTPS and microphone permission in the browser.

* **🎧 Listen to rover** – streams the rover microphone (with echo cancellation). The slider sets the gain.
* **🔊 Rover speaker** – switches the speaker amplifier on; the slider sets the volume.
* **🎙 Talk** – hold the button or the **T** key (or tick *toggle* for click-on/click-off). Talking switches
  the speaker on automatically. The browser microphone is released after 20 s of silence.
* Audio uses about 16–24 kb/s per direction.

## Waypoint navigation

Panel *🧭 Route (waypoints)* next to the telemetry:

1. **✏ Plan route**, then click on the map to add waypoints (the Mapy.com aerial layer helps to place them
   exactly on a path). Drag a waypoint to move it; right-click deletes
   it. Click **✔ Done** when finished. 🗑 deletes all waypoints.
2. Choose the **speed** and the **arrival radius**: 1–1.5 m with normal GPS/SBAS, 0.3–0.5 m with an RTK fix.
3. **▶ Start**. The status line shows the current waypoint, the distance, the heading error and the distance
   from the planned line.
4. **⏸ Pause** / **▶ Resume**, **■ Abort**.

The mission pauses automatically when you drive manually or press STOP, and after `NAV_LINK_TIMEOUT_S`
(default 15 s) without a server connection. The rover stops at the last waypoint.

Tips:

* The rover follows the straight line between waypoints. A waypoint also counts as reached when the rover
  drives past it; the final waypoint uses half the radius for a precise stop.
* Heading comes mainly from the calibrated compass plus a north offset learned from the GPS course, so it
  is reliable at any speed. The course itself is computed from RTK position deltas, which works even at low
  speed where the GPS stops reporting a course.
* **Calibrate the compass first** (*Service → Compass calibration start*, turn the rover through at least
  one full 360° — slowly, or drive a wide circle — then *end*). After calibration the first drive goes
  straight for a moment ("aligning") to learn the north offset from GPS; let it do that.
* On concrete or pavement the rover may need a higher *Max speed* to start: it drives in an arc and applies
  a short breakaway kick, but a very low speed cap leaves little headroom to overcome static friction.
* Keep waypoints at least a few metres apart and stay on open ground with a clear sky view.
* Always supervise the rover – there is no obstacle detection.

## Positioning and RTK

* The 🛰 pill shows the fix type (GPS, SBAS, RTK float, RTK fix), the estimated accuracy and the number of
  satellites. The map draws an accuracy circle in the same colour.
* The telemetry panel shows the GPS module variant (*LC29H(xx) · RTK yes/no*) and the state of the correction
  stream.
* **📡 RTK corrections** (visible when the server has `RTK_SOURCE`) switches the correction stream for this
  rover on or off. It uses about 1–3 MB per hour. See [rtk.md](rtk.md).
* With `MAPY_API_KEY` configured, the layer button (top right of the map) switches between OpenStreetMap and
  the Mapy.com aerial, basic and outdoor maps; the choice is remembered in the browser.

## Power saving

The *🔋 Power saving* switch asks for confirmation and then:

* sends telemetry only once per minute,
* halves the speed (manual and navigation),
* forces both cameras to 320×180 / 5 fps and small snapshots,
* disables audio,
* reduces keep-alive traffic so the LTE modem can stay in its low-power state longer.

The setting is stored on the rover and survives agent restarts; switch it off to restore normal operation.

## Map and history

* *follow* keeps the map centred on the rover.
* *⌫ hide track* clears the track in your browser window only.
* *Service → 🗑 Delete movement history* permanently deletes the stored track files of this rover on the
  server.

## Service

* *Compass calibration (start/end)*
* *Restart agent* – restarts `roveragent` (and `camstream`).
* *Reboot rover* – full reboot. Without the autostart hook the rover comes back in **stock** mode.
