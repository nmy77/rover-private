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

* Joystick (mouse/touch), **W A S D** / arrow keys, or a **game controller** (see *Gamepad* below).
  **Space** = emergency stop.
* *Max. speed* limits the speed for manual driving.
* The rover stops automatically if no command arrives for 0.5 s (e.g. when the link drops or the browser
  tab loses focus).

## Gamepad (controller)

A Bluetooth or USB game controller paired with the **computer** (not the rover) is read by the browser
through the Gamepad API and sends the same `drive` commands as the on-screen joystick. When a controller is
connected, a 🎮 pill appears in the header and a live readout line below the driving controls shows the axis
values and the index of every pressed button.

Default mapping (tested with a Google Stadia controller in Bluetooth mode):

| Control | Action |
|---|---|
| Left stick Y (axis 1) | Forward / backward |
| Right stick X (axis 2) | Turning |
| D-pad up (button 12) | Speed level **+** (raise *Max. speed* by 10 %) |
| D-pad down (button 13) | Speed level **−** |
| A (button 0) | Toggle lights |
| B (button 1) | Emergency stop |

Priority while driving is gamepad > on-screen joystick > keyboard. Releasing the stick stops the rover (the
same 0.5 s watchdog). The speed level and the lights also move the *Max. speed* slider and the *Light*
checkbox on the normal dashboard, and are mirrored by the inner ring in the Cockpit speedometer.

### Remapping for a different controller

Button and axis **indices depend on the controller and the browser**, so another model may report different
numbers. Finding them is easy: connect the controller, open the dashboard, and watch the gamepad readout line
(`🎮 … · a0:0.00 a1:0.00 … · btn N`). Move each stick and press each button to read its axis / index.

Then edit the `Pad` object near the top of `server/static/app.js`:

```js
const Pad = {
  axLin: 1, axAng: 2,          // stick axes: forward-back / turning
  invLin: true, invAng: true,  // flip a direction if the stick drives the wrong way
  btnStop: 1,                  // emergency stop
  btnLight: 0,                 // toggle lights
  btnSpdUp: 12,                // speed level +
  btnSpdDn: 13,                // speed level -
  spdStep: 10,                 // % change of max speed per press
  dead: 0.12,                  // stick dead zone (0..1)
  // ...
};
```

Set each `btn*` to the index shown in the readout for that button and each `ax*` to the axis that moves. If a
stick drives the wrong way, flip the matching `inv*` flag. Reload the dashboard (**Ctrl+Shift+R**) to apply —
these are static files, so no rebuild is needed.

## Cockpit (HUD)

The **🚗 Cockpit** button (top right) opens a full-screen head-up display:

* the **front camera** fills the view,
* the **rear camera** appears as a horizontally mirrored rear-view mirror at the top centre,
* a circular **speedometer** (bottom right) shows the current speed; its inner amber ring and the **⚡ %**
  chip show the **speed level** (the *Max. speed* limiter), with battery, signal and a 💡 icon (lit when the
  headlights are on) below,
* a circular **map** (bottom left) that follows the rover.

**⛶ Fullscreen** uses the browser full-screen mode; **✕ Close** or **Esc** returns to the normal dashboard.
The cockpit reuses the existing camera and map views (moved in and restored on close), so it adds no extra
video decoders and leaves the normal dashboard unchanged. Cameras are switched on when the cockpit opens and
returned to their previous state on close.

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
