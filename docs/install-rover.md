# Installing on the rover

Everything is installed into `/userdata/rover` over ADB. The read-only rootfs is never modified.

## Prerequisites

* A running server reachable from the rover (see [deploy-server.md](deploy-server.md)) and its
  `ROVER_TOKEN`.
* `adb` (Android platform-tools) on your PC.
* `dist/roveragent` and `dist/camstream` – from the GitHub Releases page or built yourself
  ([building.md](building.md)). Verify downloads against `SHA256SUMS`.

## 1. Connect over ADB

The rover runs `adbd` on TCP port 5555.

* **Wi-Fi:** join the rover's Wi-Fi hotspot, then `adb connect 192.168.11.1:5555`
* **USB:** connect the cable and use `adb devices`

Check: `adb shell cat /userdata/device_id` prints the rover id (e.g. `frodobot_xxxxxx`).

## 2. Configure the agent

```sh
cp rover/scripts/agent.env.example rover/scripts/agent.env
```

Edit at least:

| Key | Value |
|---|---|
| `SERVER_URL` | `wss://<your-domain>/ws/rover` (production) or `ws://<PC-IP>:8080/ws/rover` (local test) |
| `ROVER_TOKEN` | the same token as in the server's `.env` |
| `SSL_CERT_FILE` | keep `/userdata/rover/ca.pem` when using `wss://` |

All other options are documented in the file itself.

## 3. CA bundle (required for `wss://`)

The rover has no CA certificate store, so TLS verification of your server's certificate fails with
`x509: certificate signed by unknown authority` unless you provide a bundle. Download the Mozilla CA bundle
and save it as `rover/scripts/ca.pem`:

```sh
curl -o rover/scripts/ca.pem https://curl.se/ca/cacert.pem
# or: python -c "import certifi, shutil; shutil.copy(certifi.where(), 'rover/scripts/ca.pem')"
```

> Download it on a normal network. Corporate proxies or antivirus "HTTPS inspection" may inject their own
> root certificates into such files.

## 4. Deploy

```sh
rover/unix/deploy.sh          # Linux/macOS, Wi-Fi   (deploy.sh usb for USB)
rover\windows\deploy.bat      # Windows,     Wi-Fi   (deploy.bat usb for USB)
```

Set `ADB=/path/to/adb` if `adb` is not on your `PATH`. The script uploads the binaries under temporary
names and renames them, so it is safe to run while an older version is running; it then kills the running
agent so the new one is started by the launcher.

## 5. Start private mode

```sh
adb shell sh /userdata/rover/start.sh
adb shell tail -f /tmp/roveragent.log
```

You should see `link up` in the log and the rover appears as **online** in the dashboard.

`start.sh` bind-mounts the launcher over the stock `frodobot.bin`, disables the vendor reverse tunnel
(set `KEEP_CHISEL=1` to keep it) and lets the stock supervisor loop start `roveragent`.

## 6. Autostart after reboot (optional)

```sh
adb shell sh /userdata/rover/autostart_install.sh
```

This uses a boot hook of the stock init scripts (`/data/cfg/rockchip_test/power_lost_test.sh`). The
installer checks that `/data` is writable and that no Rockchip test reboot loop is present before writing
anything. After this, the rover boots straight into private mode; the dashboard's **Reboot rover** button
can be used safely.

Remove it with:

```sh
adb shell sh /userdata/rover/autostart_remove.sh
```

On Windows, `rover\windows\start_rover.bat` connects, shows the configured server and runs `start.sh` – handy
if you do not use autostart.

## Reverting to the stock firmware

* Without autostart: simply **reboot** the rover, or run `adb shell sh /userdata/rover/stop.sh`.
* With autostart: run `autostart_remove.sh`, then reboot.
* To remove everything: `adb shell rm -rf /userdata/rover` (after removing autostart).

## Using LTE

Insert a data SIM (without a PIN, or with the PIN removed). The stock connection manager brings up `wwan0`
automatically; a reboot after inserting the SIM is the most reliable way. The agent reports operator,
signal and data counters in the dashboard. Because the rover connects outwards, LTE works behind
carrier-grade NAT – only the server needs a public address.

## Collecting diagnostics

```sh
adb shell "sh /userdata/rover/discover.sh > /userdata/rover/discover.txt"
adb pull /userdata/rover/discover.txt
```

The output contains boot scripts, mounts, processes, devices and network configuration. **Review it before
sharing** – it includes your device id and network details.
