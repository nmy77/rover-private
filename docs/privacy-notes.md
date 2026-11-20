# Privacy notes

Why run a private stack? In stock configuration the rover is a cloud device: video, audio, location and
control all go through third-party services. This page summarises, at a high level, what we observed on
our own unit and what private mode changes. Firmware versions differ, so verify on your own rover
(`discover.sh` and `ps` are a good start).

## Observed in the stock firmware

* **Agora** (real-time video/audio SDK) – camera and microphone streams are sent through Agora's network.
* **Vendor cloud / IoT messaging** – telemetry including GPS position and remote commands use a cloud IoT
  service with device certificates stored on the rover.
* **Reverse tunnel** – a `chisel` client keeps a tunnel open to a vendor-operated server, which allows
  remote shell access to the rover.
* **Embedded credentials** – the stock application contains service credentials. We deliberately do not
  publish any of them.
* **Open ADB** – `adbd` listens on TCP 5555 without authentication on the rover's hotspot.

## What private mode changes

* The stock application is not started (it is replaced via a bind mount), so no Agora or vendor-cloud
  connections are made by it.
* The vendor reverse tunnel is stopped (unless you set `KEEP_CHISEL=1`).
* Video, audio, position and control only go to **your** server over TLS, authenticated with your token.
* Location history and snapshots are stored only in your server's `data/` directory, and the movement
  history can be deleted from the dashboard.

## What it does not change

* The rootfs is untouched: after a reboot without the autostart hook, the stock firmware runs again with
  all its connections.
* The LTE modem, SIM and mobile operator see the traffic metadata as usual.
* ADB on the hotspot remains open. Change the hotspot password if others may be in range.
* Other system services (time sync, the modem connection manager) keep running.

## Responsible disclosure

If you find vendor credentials or vulnerabilities in the stock firmware, report them to the vendor instead
of publishing them. See [SECURITY.md](../SECURITY.md) for issues in this project.
