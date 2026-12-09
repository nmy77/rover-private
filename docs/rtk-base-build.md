# Building your own RTK base station

Instead of paying for an NTRIP subscription (or relying on a trial that expires), you can run your own
base station. A fixed GNSS receiver on a known/surveyed spot streams RTCM3 corrections, your server relays
them to the rover, and the rover computes a centimetre RTK fix. Because the base matches the rover's exact
signals and sits a few hundred metres away, this gives the most reliable fix and costs nothing to run.

This guide uses the exact setup that is known to work with this project; any RTK-capable receiver that can
output RTCM3 works the same way.

## How it fits together

```
Base receiver (LC29H BS)                Rover (EarthRover, LTE)
   │ UART, RTCM3                            ▲ RTCM3 over the WebSocket
   ▼                                        │
Raspberry Pi  ── str2str ──► TCP :5000 ──► server app.py (RTK_SOURCE=tcp://…) ──► rover
   (on your LAN)                 (your LAN)        (home / NAS)              (internet / LTE)
```

The rover never talks to the base directly: the server pulls RTCM from the base over the LAN and forwards it
to every rover that has RTK switched on.

## Hardware

| Component | What was used | Notes |
|---|---|---|
| Base receiver | **Waveshare LC29H(BS) GPS/RTK HAT** | `BS` = dedicated base; dual-band L1+L5, matches the rover's `LC29H(DA)`. `AA` also works (it can output RTCM). `DA`/`EA` can be put in base mode too. |
| Host computer | **Raspberry Pi Zero W** | Any Raspberry Pi works. The Zero is enough — it only runs `str2str`. |
| Antenna | **Active multi-band (L1+L5) GNSS antenna** | Ships with the HAT. A survey/ground-plane antenna outdoors is better. |
| RTC backup battery | *optional* **ML1220** (rechargeable) | Only speeds up hot-starts; not needed for an always-powered base. Do **not** fit a non-rechargeable CR1220 — the HAT charges the cell. |

The base runs continuously on mains power, so the battery HAT / power bank used while bench-testing is not
needed.

## Antenna placement — the single biggest factor

The base antenna needs a **clear, open view of the sky**, just like the rover. By a window it only sees part
of the sky and suffers multipath (reflections), which keeps the rover stuck in *float*. For a stable
**fixed** solution:

* Mount the antenna **outdoors** (roof, balcony, outside window ledge). The antenna has a cable, so the Pi can
  stay indoors.
* Put a **metal ground plane** under a patch antenna (a sheet of metal, a tin lid) to cut multipath.
* The position must be **fixed and permanent** — survey-in assumes the antenna does not move.

## 1. Assemble

1. Set the HAT's **A/B/C jumper to `B`** (`Pi ↔ LC29H`), so the module's UART connects to the Pi's
   `/dev/serial0` (GPIO 14/15).
2. Mount the HAT on the Pi's 40-pin header.
3. Connect the GNSS antenna to the HAT's u.FL/IPEX connector and place it with sky view (see above).

Power on: a red LED lights (power) and green LEDs blink (UART traffic / PPS once the module tracks).

## 2. Raspberry Pi OS (headless)

1. Flash **Raspberry Pi OS Lite** with Raspberry Pi Imager; in its settings enable **SSH**, set the **Wi-Fi**
   credentials, a hostname (e.g. `rtkbase`) and a user.
2. Boot and `ssh user@rtkbase.local`.
3. `sudo apt update && sudo apt full-upgrade -y`

Give the Pi a **static IP / DHCP reservation** on your router so `RTK_SOURCE` keeps pointing at it.

## 3. Enable the UART for the HAT

1. `sudo raspi-config` → *Interface Options → Serial Port*:
   * *login shell over serial?* → **No**
   * *serial hardware enabled?* → **Yes**
2. Add to `/boot/firmware/config.txt` (frees the stable PL011 UART for the GPIO header):
   ```
   enable_uart=1
   dtoverlay=disable-bt
   ```
3. `sudo reboot`. The module is now on **`/dev/serial0`** (= `/dev/ttyAMA0`) at **115200 baud**.

## 4. Verify the module streams RTCM

```sh
stty -F /dev/serial0 115200 raw
timeout 3 cat /dev/serial0 | hexdump -C | head
```

Look for the RTCM3 preamble byte **`d3`** recurring (e.g. `d3 00 13`, `d3 00 76`). That is a valid RTCM3
stream — the BS module already outputs corrections. If you only see random bytes, try another baud
(`-b 460800`, `-b 9600`) until you see `d3` frames or readable `$GNGGA` NMEA.

## 5. Serve the RTCM over TCP (RTKLIB `str2str`)

Build `str2str` from source (no package on Pi OS):

```sh
sudo apt install -y git build-essential
git clone https://github.com/tomojitakasu/RTKLIB
cd "$(dirname "$(find ~/RTKLIB -name makefile -path '*str2str*gcc*' | head -1)")"
make          # a few minutes on a Pi Zero — harmless warnings are normal
sudo cp str2str /usr/local/bin/
```

Run it:

```sh
str2str -in serial://ttyAMA0:115200 -out tcpsvr://:5000
```

A `[CW---]` status with a rising byte counter (≈ 4–5 kB/s) means the serial input is connected and RTCM is
being served on TCP port 5000. Check from another machine on the LAN:
`nc <pi-ip> 5000 | hexdump -C | head` → the `d3` frames again.

## 6. Run it as a service

So the base survives a reboot and an SSH logout, stop the foreground `str2str` (Ctrl-C) and install a
systemd unit:

```sh
sudo tee /etc/systemd/system/rtkbase.service > /dev/null << 'EOF'
[Unit]
Description=LC29H RTK base - str2str RTCM over TCP
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/str2str -in serial://ttyAMA0:115200 -out tcpsvr://:5000
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
sudo systemctl daemon-reload
sudo systemctl enable --now rtkbase
sudo systemctl status rtkbase
```

## 7. Give the base a position (survey-in)

For a **fixed** solution the stream must contain the base coordinates (RTCM 1005/1006). The LC29H(BS) sets
these from its own position, so configure **survey-in** (self-survey over N seconds to an accuracy limit),
or program known ECEF coordinates. The Quectel commands are `$PQTMCFGSVIN` (survey-in / fixed) and
`$PQTMSAVEPAR` (persist), sent to `/dev/serial0`; the exact syntax and checksum depend on the module's
firmware (query it with `$PQTMVERNO`), so follow the *LC29H GNSS Protocol Specification* for your version.
Optionally disable the NMEA/PAIR output on that UART so the stream is pure RTCM.

A quick autonomous survey-in gives centimetre **relative** accuracy immediately; it may be off by one or two
metres in **absolute** terms until it is surveyed against a known point. For returning the rover to its own
waypoints (set in the same frame) the relative accuracy is what matters.

## 8. Point the server at your base

In `server/.env`, replace the correction source with your base and remove the old NTRIP line:

```sh
RTK_SOURCE=tcp://<pi-ip>:5000
```

Restart the server so it reloads the variable (`rtk = RTKRelay(RTK_SOURCE)` runs once at start-up). With
Docker, **recreate** the container (`docker compose down && docker compose up -d`) — a plain restart does not
re-read `.env`.

## 9. Verify the fix

Switch **📡 RTK corrections** on in the dashboard and watch the 🛰 pill:

1. `GPS · ±3 m` → corrections not used yet.
2. `RTK float · ±0.5 m` → corrections in use, converging.
3. `RTK fixed · ±1–3 cm` → done.

The accuracy circle on the map shrinks to a dot at *fixed*. If it stalls at *float*, the usual cause is the
**base antenna sky view** (move it outdoors) — both the base and the rover need open sky. Keep the base within
~10 km of where the rover drives.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Dashboard still shows `caster 401` after switching to `tcp://` | The server did not reload `.env` — recreate the container, don't just restart. |
| `prijímam/receiving` but rover stays `GPS · ±3 m` | Base has no usable position / no 1005, or the base antenna has no fix — give it sky view and survey-in. |
| Rover reaches `float` but never `fixed` | Poor sky view on base or rover, baseline too long, or a correction source without L1/L5 MSM messages. |
| Only random bytes on `/dev/serial0` | Wrong baud, or UART not freed (missing `dtoverlay=disable-bt`). |
