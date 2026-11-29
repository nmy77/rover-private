# Deploying the server

The server is one Python file plus static files. It needs to be reachable by the rover (outbound from the
rover) and by your browser. In production put it behind TLS – the included Caddy setup gets a Let's Encrypt
certificate automatically.

## Configuration (`server/.env`)

```sh
cd server
cp .env.example .env
```

| Variable | Description |
|---|---|
| `ROVER_TOKEN` | Rover authentication. One shared token, or `id1:token1,id2:token2` for one token per rover |
| `DASH_PASSWORD` | Dashboard login password |
| `SECRET` | Cookie signing key (`openssl rand -hex 32`); if empty, a random one is generated at every start and users are logged out on restart |
| `AUTO_OFF_SEC` | Cameras/audio off after this many seconds without a viewer (default 20) |
| `IDLE_TEL_HZ` | Telemetry rate without viewers (default 0.1 = every 10 s) |
| `DOMAIN` | Public DNS name used by Caddy for the certificate |
| `DATA_DIR` | Where tracks/snapshots/usage are stored (`/data` in the container) |
| `MAPY_API_KEY` | Optional Mapy.com API key – adds aerial/basic/outdoor map layers |
| `RTK_SOURCE` | Optional correction source: `ntrip://user:pass@host:2101/MOUNT` or `tcp://host:port` ([rtk.md](rtk.md)) |
| `RTK_DEFAULT` | `on` = corrections on for rovers that have no saved choice yet (default `off`) |
| `RTK_GGA_SEC` | Interval for sending the rover position to the caster (default 10 s) |

## Option A – local test (no TLS)

```sh
server/run_local.sh       # Linux/macOS
server\run_local.bat      # Windows
```

Open `http://localhost:8080` (password `password` unless you set `DASH_PASSWORD`). On the rover use
`SERVER_URL=ws://<PC-IP>:8080/ws/rover` and `ROVER_TOKEN=testtoken`; the rover and PC must be on the same
network (e.g. the PC joined to the rover's hotspot or both on your Wi-Fi).

> Video and the microphone only work on `localhost` or HTTPS. Opening `http://<PC-IP>:8080` from another
> device shows a warning banner instead of video.

## Option B – VPS / cloud VM (Azure, Hetzner, AWS, …)

1. Create a small Linux VM (1 vCPU / 1 GB RAM is plenty) with Docker and the compose plugin.
2. Open inbound TCP **80** and **443** (on Azure: the VM's network security group).
3. Create a DNS `A` record for `DOMAIN` pointing at the VM's public IP (on Azure you can also use the free
   `<label>.<region>.cloudapp.azure.com` name of the public IP).
4. Copy the `server/` folder to the VM, create `.env`, then:

```sh
docker compose up -d --build
docker compose logs -f
```

Open `https://<DOMAIN>/`. On the rover: `SERVER_URL=wss://<DOMAIN>/ws/rover`.

Azure alternatives: Azure Container Apps or App Service for Containers also work (they terminate TLS for
you – run only the `rover` service, enable WebSockets, and set the idle timeout high enough). A plain VM is
the simplest and cheapest option.

**Data usage note:** the server is in the data path for video. Cloud egress is billed by some providers;
viewing one camera at the *Standard* preset is roughly 150 MB per hour.

## Option C – Synology NAS (Container Manager)

DSM already uses ports 80 and 443, so Caddy listens on **8080/8443** and the router translates the public
ports.

1. Create a shared folder, e.g. `/docker/rover`, and copy the contents of `server/` into it.
2. Rename `docker-compose.synology.yml` to `docker-compose.yml`, create `.env` (with `DOMAIN` set to your
   DDNS name, e.g. `yourname.synology.me`).
3. Router port forwarding to the NAS:

   | WAN port | NAS port | Purpose |
   |---|---|---|
   | 80 | 8080 | Let's Encrypt HTTP challenge, redirect to HTTPS |
   | 443 | 8443 | Dashboard and rover connection |

   If DSM's own web interface or Web Station currently owns WAN 80/443, move them. Do **not** enable a Web
   Station portal for this project.
4. Container Manager → **Project** → **Create** → path `/docker/rover` → use the existing
   `docker-compose.yml` → build and start.
5. Open `https://<DOMAIN>/`. For LAN testing, `http://<NAS-IP>:8090` also works (no video – not HTTPS).

**Updating:** `app.py` and `static/` are mounted into the container, so copy the new files over the old
ones and restart the `rover-server` container. Container Manager's *Build* action does not reliably
rebuild an existing image; the mounts avoid that problem. After a `Dockerfile` or `requirements.txt` change,
delete the `rover-server:latest` image and build the project again.

## Behind another reverse proxy

Any proxy works if it forwards WebSocket upgrades on `/ws/rover` and `/ws/ui` and allows idle connections
of at least 3 minutes (the server pings every 120 s to keep the LTE radio asleep most of the time). Run
uvicorn with `--proxy-headers --forwarded-allow-ips '*'` (already set in the Dockerfile).

## Security checklist

* Use long random values for `ROVER_TOKEN`, `DASH_PASSWORD` and `SECRET`.
* Always use HTTPS in production; never expose the plain HTTP port (8090 on Synology) to the internet.
* Keep `data/` private – it contains location history and camera snapshots.
* Rotate `ROVER_TOKEN` (server `.env` and rover `agent.env`) if a rover is lost or given away.
