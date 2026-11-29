# Hardware and protocol notes

These notes describe the EarthRover Mini+ as observed on real units. They are written from our own
measurements and testing; values may differ on other hardware revisions.

## Main board

| Item | Details |
|---|---|
| SoC | Rockchip RV1106 (Cortex-A7, ARMv7 hard-float), uClibc userland |
| Storage | rootfs is **squashfs (read-only)**; `/userdata` is writable; `/data` is a symlink to `/userdata` |
| Stock app | `/usr/bin/frodobot.sh` loops forever running `/usr/bin/frodobot.bin` (Agora + vendor cloud) |
| ADB | `adbd` on TCP 5555 (rover Wi-Fi hotspot, rover address `192.168.11.1`) and over USB |
| Motor MCU | `/dev/ttyS0`, 115200 8N1, UCP protocol (below) |
| GPS | Quectel LC29H on `/dev/ttyS2`, NMEA |
| LTE | Quectel EG25-G, AT port `/dev/ttyUSB2`, data interface `wwan0` (`quectel-CM`) |
| Cameras | 2 × MIPI sensors via the Rockchip ISP (`rkisp`), IQ files in `/etc/iqfiles` |
| Audio | ALSA `hw:0,0`, 16 kHz; speaker amplifier at `/sys/bus/platform/devices/spk-ctl/mode` (`ncn` = on, `shutdown` = off) |
| CA store | **none** – TLS clients need an explicit CA bundle (`SSL_CERT_FILE`) |

## Private mode without touching the rootfs

`start.sh` bind-mounts `/userdata/rover/launch.sh` over `/usr/bin/frodobot.bin`. The stock loop then starts
our launcher instead of the vendor binary. `stop.sh` (or a reboot) removes the bind mounts.

For autostart, the stock init script `/etc/init.d/S99_auto_reboot` sources
`/data/cfg/rockchip_test/power_lost_test.sh` at boot if it exists. Because `/data` points to writable
`/userdata`, `autostart_install.sh` places a small hook there that runs `start.sh`.

## UCP (motor MCU protocol)

Frame layout (little-endian):

```
FD FF | len (u16) | id (u8) | seq (u8) | payload … | CRC16
```

* `len` counts the bytes from `id` to the end of the payload.
* CRC is CRC-16/MODBUS over the whole frame including `FD FF`, stored little-endian.

### Motor command (id `0x02`, 20-byte payload)

| Offset | Type | Field |
|---|---|---|
| 0 | i16 | linear speed = `lin × 100` |
| 2 | i16 | angular speed = `−ang × 100` (positive `ang` = turn left) |
| 4 | u8 | front LED |
| 5 | u8 | rear LED |
| 6 | u16 | firmware version – **must be 0** (non-zero starts the MCU OTA mode) |
| 8… | | reserved (zero) |

The MCU stops the motors when it receives no bytes for 500 ms, so the agent sends a frame at least every
~100 ms.

### Report (id `0x05`)

| Offset | Field |
|---|---|
| +4 | battery % |
| +6 | wheel RPM × 4 (i16) |
| +14 | accelerometer × 3 (Q14) |
| +20 | gyroscope × 3 (÷ 16.4 → °/s) |
| +26 | magnetometer × 3 |
| +32 | heading (°) |
| +34 | power state |
| +35 | voltage × 10 |
| +36 | current × 100 |
| +38 | MCU firmware version |

## Video pipeline (camstream)

VI (ISP) → VPSS → VENC (H.264, CBR) and a JPEG encoder for snapshots, using the Rockchip MPI (`rockit`)
libraries already on the rover.

Lessons learned:

* VENC output lives in a ring buffer: use the virtual address of the packet's memory block and `u32Len`;
  do **not** add `u32Offset` (doing so reads past the buffer → `EFAULT`).
* The ISP must be stopped and started together with the VI channel on every reconfiguration, otherwise a
  resolution change produces no frames (`rkisp-vir0 waiting on params`).
* Vendor libraries print to stdout; the frame pipe uses a duplicated private descriptor.
* The dashboard resets its decoder whenever the SPS changes to avoid artifacts after a resolution change.

## Audio pipeline

* Capture: AI 16 kHz stereo, 640-sample frames, vendor VQE (AEC + AGC, `config_aivqe.json`) → mono →
  Opus 16 kHz (static libopus, fixed-point build).
* Playback: Opus → AO with AGC (`config_aoagc.json`); the amplifier is switched off when the speaker is off.
* Browser: WebCodecs `AudioEncoder`/`AudioDecoder` + `AudioWorklet`, resampled to 16 kHz if needed.

## GPS receiver

The Quectel LC29H outputs NMEA at 1 Hz. The agent enables GGA, RMC and GST, disables the other sentences,
queries the firmware version (`$PQTMVERNO`, `$PAIR021`) to detect the variant, and can set the fix interval
with `$PAIR050` (`GPS_FIX_MS`). RTCM3 corrections for RTK variants are written to the same UART.

## Navigation

See [architecture.md](architecture.md#navigation-and-heading): position extrapolation, compass-primary
heading (calibrated magnetometer + a north offset learned from the GPS course, with the course derived from
RTK position deltas rather than the NMEA RMC field), pure-pursuit arcs with a breakaway kick, and pass
detection. Consumer GPS without RTK is accurate to ~1 m, so arrival radii below 1 m only make sense with an
RTK fix.

## Modem and SIM slots

The LTE modem is a Quectel EG25-G. Its AT port is `/dev/ttyUSB3` (not `ttyUSB2`); `quectel-CM` drives the
data connection over QMI/`wwan0` and does not hold the AT port, so `AT` commands can be sent to `ttyUSB3`
directly. The board has **two physical SIM slots**, but both are wired to the module's UIM1 line, so either
slot can be used for a single SIM — whichever one holds the card works. The module's second UIM line
(`AT+QDSIM=1`) is not connected on this board, so **software dual-SIM / automatic failover is not possible**;
there is no SIM-select GPIO either (confirmed from `/sys/kernel/debug/gpio` and the device tree).

## Battery and charging

The battery is managed by the motor MCU, and Linux exposes no charge state (`/sys/class/power_supply` is
empty). The agent therefore infers charging from the **battery-percentage trend** reported in the UCP report
(id `0x05`): a rise of ≥ 1 % over roughly a minute is treated as charging and surfaced as a *charging* pill
in the dashboard. Voltage and current from the report are shown as-is.
