# Troubleshooting

Start with the agent log on the rover:

```sh
adb shell tail -n 100 /tmp/roveragent.log
adb shell cat /tmp/rover-private.log      # start.sh / launch.sh messages
```

and the server log (`docker compose logs -f rover`, or the uvicorn console).

## Rover stays offline

| Log message | Cause / fix |
|---|---|
| `SERVER_URL or ROVER_TOKEN missing` | `/userdata/rover/agent.env` missing or empty – re-run the deploy script |
| `link down: websocket: bad handshake` | Wrong path (must end in `/ws/rover`) or wrong token (server log shows `403`) |
| `x509: certificate signed by unknown authority` | `ca.pem` missing or not a real CA bundle – see [install-rover.md](install-rover.md#3-ca-bundle-required-for-wss) and check `SSL_CERT_FILE` |
| `dial tcp …: i/o timeout` / `connection refused` | Server not reachable from the rover's network: DNS, firewall, router port forwarding, wrong IP/port |
| nothing in the log | Private mode is not active: run `start.sh`; check `ps | grep roveragent` |

LEDs green and no agent process after a reboot means the rover runs the stock firmware – install the
autostart hook or run `start.sh` again.

## Dashboard

* **"This page is not served over HTTPS" banner / no video / microphone error** – open the dashboard over
  `https://` (or `http://localhost`). Browsers disable WebCodecs and `getUserMedia` on plain HTTP.
* **"This browser does not support WebCodecs"** – use a current Chrome, Edge or another Chromium browser.
  Safari/Firefox support varies.
* **New UI features do not appear after an update** – hard-reload (Ctrl+F5). On Synology make sure the
  mounted `static/` folder was updated and restart the `rover-server` container.

## Cameras

* **"Waiting for video…" forever** – check the agent log for `camstream` errors. `adb shell killall camstream`
  makes the agent restart it.
* **Corrupted picture after a resolution change** – fixed in current versions (the decoder is reset on a new
  SPS); update both camstream and the dashboard.
* **Front and rear swapped** – set `CAMSTREAM_DEV0=1` and `CAMSTREAM_DEV1=0` in `agent.env`.
* **Choppy video on LTE** – lower the preset; check RSRP in the telemetry (below −110 dBm is weak). The
  `dropped` counter shows frames the server dropped for a slow browser.

## Audio

* **Nothing heard from the rover** – the 🎧 switch must be on, power saving off, and the browser tab must
  have been interacted with (autoplay policy).
* **Talk does nothing** – allow microphone access for the site; HTTPS is required.
* **Echo** – lower the speaker volume; the rover applies echo cancellation, but a very loud speaker next to
  the microphone still leaks.

## Navigation

* **Rover circles around a waypoint** – the arrival radius is smaller than the GPS error; use 2.5 m or more.
* **Rover heads in a wrong direction at the start** – calibrate the compass; the GPS heading correction
  needs a few metres of straight driving. If it turns the opposite way consistently, set
  `NAV_COMPASS_SIGN=-1`.
* **Mission pauses by itself** – manual input, STOP, or a link loss longer than `NAV_LINK_TIMEOUT_S`.

## LTE

* `wwan0` missing – check the SIM (data enabled, PIN disabled) and reboot the rover once after inserting it.
* Signal and operator are shown in the telemetry; `adb shell "echo -e 'AT+QENG=\"servingcell\"\r' >
  /dev/ttyUSB2"` gives raw details.
* 3G is switched off in many countries; the modem uses LTE (or 2G as a fallback where still available).

## Synology

* **Caddy fails to start: port already allocated** – DSM uses 80/443; use the Synology compose file
  (8080/8443) and translate the ports on the router.
* **The domain opens the DSM login page** – the router still forwards 443 to DSM's port; forward WAN 443 →
  NAS 8443.
* **Certificate errors from Caddy** – WAN port 80 must reach NAS 8080 for the Let's Encrypt HTTP challenge.
