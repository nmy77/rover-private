"""
rover-private server - relay, dashboard and storage for EarthRover Mini+ rovers running roveragent.

  rover (roveragent)  --wss-->  /ws/rover   (Bearer ROVER_TOKEN)
  browser             --wss-->  /ws/ui      (session cookie after logging in with DASH_PASSWORD)

The server only relays messages, counts data usage, stores GPS tracks and snapshots, relays RTK
corrections, and switches cameras/audio off when nobody is watching.
Run:  uvicorn app:app --host 0.0.0.0 --port 8080   (behind a TLS reverse proxy such as Caddy)
"""
import asyncio
import base64
import math
import hashlib
import hmac
import json
import os
import secrets
import time
from datetime import date
from pathlib import Path
from urllib.parse import unquote, urlparse

from fastapi import FastAPI, Request, WebSocket, WebSocketDisconnect
from fastapi.responses import FileResponse, HTMLResponse, JSONResponse, RedirectResponse, Response
from fastapi.staticfiles import StaticFiles

BASE = Path(__file__).parent
DATA = Path(os.environ.get("DATA_DIR", BASE / "data"))
DATA.mkdir(parents=True, exist_ok=True)

ROVER_TOKENS = {}  # id -> token; "*" = shared token for all rovers
for part in os.environ.get("ROVER_TOKEN", "").split(","):
    part = part.strip()
    if not part:
        continue
    if ":" in part:
        rid, tok = part.split(":", 1)
        ROVER_TOKENS[rid.strip()] = tok.strip()
    else:
        ROVER_TOKENS["*"] = part
DASH_PASSWORD = os.environ.get("DASH_PASSWORD", "")
SECRET = os.environ.get("SECRET") or secrets.token_hex(16)
AUTO_OFF_SEC = float(os.environ.get("AUTO_OFF_SEC", "20"))
IDLE_TEL_HZ = float(os.environ.get("IDLE_TEL_HZ", "0.1"))  # telemetry with no viewer (0.1 = every 10 s)
COOKIE = "rover_session"
MAPY_API_KEY = os.environ.get("MAPY_API_KEY", "").strip()  # optional: mapy.com map tiles (basic/outdoor/aerial)
RTK_SOURCE = os.environ.get("RTK_SOURCE", "").strip()  # ntrip://user:pass@host:2101/MOUNT or tcp://host:port
RTK_DEFAULT = os.environ.get("RTK_DEFAULT", "off").lower() in ("1", "on", "yes", "true")
RTK_GGA_SEC = float(os.environ.get("RTK_GGA_SEC", "10"))  # how often to send the rover position to the caster (VRS)
SNAPS = DATA / "snaps"

if not ROVER_TOKENS or not DASH_PASSWORD:
    raise SystemExit("Set ROVER_TOKEN and DASH_PASSWORD (see server/.env.example)")

app = FastAPI(title="Rover Private")
app.mount("/static", StaticFiles(directory=BASE / "static"), name="static")

# ---------------------------------------------------------------- auth


def _sign(v: str) -> str:
    return hmac.new(SECRET.encode(), v.encode(), hashlib.sha256).hexdigest()


def make_session() -> str:
    exp = str(int(time.time()) + 30 * 86400)
    return f"{exp}.{_sign(exp)}"


def session_ok(c: str | None) -> bool:
    if not c or "." not in c:
        return False
    exp, sig = c.split(".", 1)
    return hmac.compare_digest(sig, _sign(exp)) and exp.isdigit() and int(exp) > time.time()


def rover_auth_ok(rid: str, auth: str | None) -> bool:
    if not auth or not auth.startswith("Bearer "):
        return False
    tok = auth[7:].strip()
    want = ROVER_TOKENS.get(rid) or ROVER_TOKENS.get("*")
    return bool(want) and hmac.compare_digest(tok, want)


# ---------------------------------------------------------------- state


class Usage:
    """Data counter (bytes received from the rover = LTE uplink) per day."""

    def __init__(self):
        self.path = DATA / "usage.json"
        try:
            self.d = json.loads(self.path.read_text())
        except Exception:
            self.d = {}
        self._dirty = False

    def add(self, rid: str, kind: str, n: int):
        day = date.today().isoformat()
        r = self.d.setdefault(rid, {}).setdefault(day, {})
        r[kind] = r.get(kind, 0) + n
        self._dirty = True

    def today(self, rid: str) -> dict:
        return self.d.get(rid, {}).get(date.today().isoformat(), {})

    def month(self, rid: str) -> int:
        m = date.today().isoformat()[:7]
        return sum(sum(v.values()) for k, v in self.d.get(rid, {}).items() if k.startswith(m))

    def flush(self):
        if self._dirty:
            self.path.write_text(json.dumps(self.d))
            self._dirty = False


usage = Usage()


class Rover:
    def __init__(self, rid: str, ws: WebSocket):
        self.id = rid
        self.ws = ws
        self.tel: dict = {}
        self.track: list = []  # [lat, lon, ts]
        self.connected_at = time.time()
        self.send_lock = asyncio.Lock()
        self.last_snap: dict[int, bytes] = {}
        self.no_viewer_since: float | None = time.time()
        self.cams_off_sent = False
        self.rtk_on = rtk_pref.get(rid, RTK_DEFAULT)
        self.rtk_bytes = 0

    async def send(self, obj: dict):
        async with self.send_lock:
            await self.ws.send_text(json.dumps(obj))

    async def send_bytes(self, b: bytes):
        async with self.send_lock:
            await self.ws.send_bytes(b)


RTK_PREF_FILE = DATA / "rtk.json"
try:
    rtk_pref: dict[str, bool] = json.loads(RTK_PREF_FILE.read_text())
except Exception:
    rtk_pref = {}

rovers: dict[str, Rover] = {}
uis: dict[WebSocket, dict] = {}  # ws -> {"rover": id, "cams": set()}


def load_track(rid: str) -> list:
    p = DATA / f"track_{rid}_{date.today().isoformat()}.jsonl"
    out = []
    if p.exists():
        for line in p.read_text().splitlines()[-5000:]:
            try:
                out.append(json.loads(line))
            except Exception:
                pass
    return out


def add_track(r: Rover, gps: dict):
    if not gps or gps.get("fix", 0) <= 0 or gps.get("age", 99) > 5:
        return
    pt = [round(gps["lat"], 7), round(gps["lon"], 7), int(time.time())]
    if r.track:
        la, lo = r.track[-1][0], r.track[-1][1]
        # store a point after ~2 m of motion (0.3 m at RTK-level accuracy)
        step = 0.3 if 0 < (gps.get("acc") or 9) < 0.3 else 2.0
        dy = (pt[0] - la) * 111320
        dx = (pt[1] - lo) * 111320 * math.cos(math.radians(la))
        if math.hypot(dx, dy) < step:
            return
    r.track.append(pt)
    r.track = r.track[-5000:]
    with open(DATA / f"track_{r.id}_{date.today().isoformat()}.jsonl", "a") as f:
        f.write(json.dumps(pt) + "\n")


async def ui_broadcast(rid: str, obj=None, binary: bytes | None = None, cam: int | None = None):
    """Non-blocking broadcast - each browser has its own queue; a slow client drops video until
    the next keyframe, which does not slow the others down."""
    txt = json.dumps(obj) if obj is not None else None
    for st in list(uis.values()):
        if st.get("rover") != rid:
            continue
        q: asyncio.Queue = st["q"]
        if binary is not None:
            if cam is None or cam not in st["cams"]:
                continue
            if cam == 2:  # audio - no waiting for a keyframe, drop on saturation
                if q.qsize() < 60:
                    q.put_nowait(binary)
                continue
            key = bool(binary[1] & 3)
            if st["wait_key"].get(cam) and not key:
                continue
            if q.qsize() > 40:
                st["wait_key"][cam] = True
                continue
            st["wait_key"][cam] = False
            q.put_nowait(binary)
        else:
            if q.qsize() < 200:
                q.put_nowait(txt)


async def ui_sender(ws: WebSocket, q: asyncio.Queue):
    try:
        while True:
            m = await q.get()
            if m is None:
                return
            if isinstance(m, bytes):
                await ws.send_bytes(m)
            else:
                await ws.send_text(m)
    except Exception:
        pass


def viewers(rid: str) -> int:
    return sum(1 for st in uis.values() if st.get("rover") == rid)


# ---------------------------------------------------------------- HTTP

LOGIN_HTML = """<!doctype html><html lang=en><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1">
<title>Rover - sign in</title><link rel=stylesheet href=/static/style.css>
<body class=login><form method=post action=/login><h1>Rover</h1>
<input type=password name=password placeholder="Password" autofocus><button>Sign in</button>{err}</form></body></html>"""


@app.get("/login", response_class=HTMLResponse)
async def login_page():
    return LOGIN_HTML.format(err="")


@app.post("/login")
async def login(request: Request):
    form = (await request.body()).decode()
    pw = ""
    for kv in form.split("&"):
        if kv.startswith("password="):
            from urllib.parse import unquote_plus

            pw = unquote_plus(kv[9:])
    if not hmac.compare_digest(pw, DASH_PASSWORD):
        await asyncio.sleep(1)
        return HTMLResponse(LOGIN_HTML.format(err="<p class=err>Wrong password</p>"), status_code=401)
    resp = RedirectResponse("/", status_code=303)
    resp.set_cookie(COOKIE, make_session(), httponly=True, samesite="strict", max_age=30 * 86400,
                    secure=request.url.scheme == "https" or request.headers.get("x-forwarded-proto") == "https")
    return resp


@app.get("/logout")
async def logout():
    resp = RedirectResponse("/login", status_code=303)
    resp.delete_cookie(COOKIE)
    return resp


@app.get("/")
async def index(request: Request):
    if not session_ok(request.cookies.get(COOKIE)):
        return RedirectResponse("/login", status_code=303)
    return FileResponse(BASE / "static" / "index.html")


@app.get("/api/config")
async def api_config(request: Request):
    if not session_ok(request.cookies.get(COOKIE)):
        return JSONResponse({"error": "auth"}, status_code=401)
    return {"mapy_key": MAPY_API_KEY, "rtk": bool(RTK_SOURCE)}


@app.get("/api/rovers")
async def api_rovers(request: Request):
    if not session_ok(request.cookies.get(COOKIE)):
        return JSONResponse({"error": "auth"}, status_code=401)
    return [{"id": r.id, "since": r.connected_at, "viewers": viewers(r.id)} for r in rovers.values()]


@app.get("/api/snap/{rid}/{cam}.jpg")
async def api_snap(rid: str, cam: int, request: Request):
    if not session_ok(request.cookies.get(COOKIE)):
        return Response(status_code=401)
    r = rovers.get(rid)
    if not r or cam not in r.last_snap:
        return Response(status_code=404)
    return Response(r.last_snap[cam], media_type="image/jpeg")


@app.get("/api/snaps")
async def api_snaps(request: Request):
    if not session_ok(request.cookies.get(COOKIE)):
        return JSONResponse({"error": "auth"}, status_code=401)
    if not SNAPS.exists():
        return []
    return sorted((p.name for p in SNAPS.glob("*.jpg")), reverse=True)[:200]


@app.get("/snaps/{name}")
async def get_snap(name: str, request: Request):
    if not session_ok(request.cookies.get(COOKIE)):
        return Response(status_code=401)
    p = (SNAPS / name).resolve()
    if p.parent != SNAPS.resolve() or not p.exists():
        return Response(status_code=404)
    return FileResponse(p, media_type="image/jpeg")


# ---------------------------------------------------------------- WebSocket: rover


@app.websocket("/ws/rover")
async def ws_rover(ws: WebSocket):
    rid = ws.query_params.get("id", "").strip()[:64]
    if not rid or not rover_auth_ok(rid, ws.headers.get("authorization")):
        await ws.close(code=4401)
        return
    await ws.accept()
    old = rovers.get(rid)
    if old:
        try:
            await old.ws.close()
        except Exception:
            pass
    r = Rover(rid, ws)
    r.track = load_track(rid)
    rovers[rid] = r
    print(f"[rover] {rid} connected from {ws.client}")
    await ui_broadcast(rid, {"t": "rover", "online": True, "id": rid})
    try:
        while True:
            msg = await ws.receive()
            if msg["type"] == "websocket.disconnect":
                break
            if msg.get("bytes") is not None:
                b = msg["bytes"]
                cam = b[0]
                usage.add(rid, "audio" if cam == 2 else "video", len(b))
                if b[1] & 2:  # JPEG snapshot -> store on disk
                    r.last_snap[cam] = b[8:]
                    SNAPS.mkdir(exist_ok=True)
                    fn = f"{rid}_{('front', 'rear')[cam] if cam < 2 else cam}_{time.strftime('%Y%m%d_%H%M%S')}.jpg"
                    (SNAPS / fn).write_bytes(b[8:])
                    await ui_broadcast(rid, {"t": "snapsaved", "cam": ("front", "rear")[cam] if cam < 2 else cam, "file": fn})
                await ui_broadcast(rid, binary=b, cam=cam)
            elif msg.get("text") is not None:
                t = msg["text"]
                usage.add(rid, "tel", len(t))
                try:
                    o = json.loads(t)
                except Exception:
                    continue
                if o.get("t") == "tel":
                    r.tel = o
                    add_track(r, o.get("gps"))
                    o["srv"] = {"today": usage.today(rid), "month": usage.month(rid), "viewers": viewers(rid),
                                "rtk": {"avail": bool(RTK_SOURCE), "on": r.rtk_on, "state": rtk.state,
                                        "bytes": r.rtk_bytes}}
                await ui_broadcast(rid, o)
    except WebSocketDisconnect:
        pass
    finally:
        if rovers.get(rid) is r:
            rovers.pop(rid, None)
            await ui_broadcast(rid, {"t": "rover", "online": False, "id": rid})
        print(f"[rover] {rid} disconnected")


# ---------------------------------------------------------------- WebSocket: dashboard

ALLOWED = {"drive", "stop", "estop", "lamp", "maxspeed", "cam", "idr", "snap", "tel", "imucal", "sys", "spk", "mic", "nav", "eco"}


@app.websocket("/ws/ui")
async def ws_ui(ws: WebSocket):
    if not session_ok(ws.cookies.get(COOKIE)):
        await ws.close(code=4401)
        return
    await ws.accept()
    st = {"rover": None, "cams": set(), "q": asyncio.Queue(), "wait_key": {}}
    uis[ws] = st
    sender = asyncio.create_task(ui_sender(ws, st["q"]))

    def pick_default():
        return next(iter(rovers), None)

    async def attach(rid):
        st["rover"] = rid
        r = rovers.get(rid)
        st["q"].put_nowait(json.dumps({
            "t": "hello", "rovers": list(rovers), "rover": rid, "online": bool(r),
            "track": r.track[-3000:] if r else load_track(rid) if rid else [],
            "tel": r.tel if r else None,
        }))

    await attach(ws.query_params.get("rover") or pick_default())
    try:
        while True:
            msg = await ws.receive()
            if msg["type"] == "websocket.disconnect":
                break
            if msg.get("bytes") is not None:
                b = msg["bytes"]
                # 0x10 = audio from the browser microphone -> rover speaker
                if len(b) > 8 and b[0] == 0x10 and len(b) < 1600:
                    r = rovers.get(st["rover"])
                    if r:
                        try:
                            await r.send_bytes(b)
                        except Exception:
                            pass
                continue
            txt = msg.get("text")
            if txt is None:
                continue
            try:
                o = json.loads(txt)
            except Exception:
                continue
            t = o.get("t")
            if t == "clear_track":  # permanent deletion of the motion history (memory + files)
                rid = st["rover"]
                if rid:
                    r = rovers.get(rid)
                    if r:
                        r.track = []
                    n = 0
                    for f in DATA.glob(f"track_{rid}_*.jsonl"):
                        f.unlink(missing_ok=True)
                        n += 1
                    print(f"[track] {rid}: history cleared ({n} files)")
                    await ui_broadcast(rid, {"t": "track_cleared"})
                continue
            if t == "rtk":  # RTK corrections on/off for the selected rover
                rid = st["rover"]
                if rid:
                    rtk_pref[rid] = bool(o.get("on"))
                    RTK_PREF_FILE.write_text(json.dumps(rtk_pref))
                    r = rovers.get(rid)
                    if r:
                        r.rtk_on = rtk_pref[rid]
                    print(f"[rtk] {rid}: corrections {'on' if rtk_pref[rid] else 'off'}")
                continue
            if t == "select":
                st["cams"] = set()
                await attach(o.get("rover"))
                continue
            if t == "sub":  # which cameras this browser wants to receive
                new = {i for i, n in enumerate(("front", "rear", "audio")) if n in (o.get("cams") or [])}
                added = new - st["cams"]
                st["cams"] = new
                for c in added:
                    st["wait_key"][c] = True
                r = rovers.get(st["rover"])
                if r:
                    for c in added:
                        if c < 2:
                            await r.send({"t": "idr", "cam": ("front", "rear")[c]})
                continue
            if t in ALLOWED:
                r = rovers.get(st["rover"])
                if r:
                    try:
                        await r.send(o)
                    except Exception:
                        pass
    except WebSocketDisconnect:
        pass
    finally:
        uis.pop(ws, None)
        st["q"].put_nowait(None)
        sender.cancel()


# ---------------------------------------------------------------- background task


async def housekeeping():
    """When nobody watches a rover for AUTO_OFF_SEC seconds -> turn the cameras off (saves LTE data)."""
    while True:
        await asyncio.sleep(2)
        usage.flush()
        now = time.time()
        for r in list(rovers.values()):
            if viewers(r.id) > 0:
                if r.no_viewer_since is not None or r.cams_off_sent:
                    await r.send({"t": "tel", "hz": 1})  # a viewer is back -> full telemetry
                r.no_viewer_since = None
                r.cams_off_sent = False
                continue
            if r.no_viewer_since is None:
                r.no_viewer_since = now
            cams = (r.tel or {}).get("cams") or {}
            aud = (r.tel or {}).get("audio") or {}
            any_on = any(c.get("on") for c in cams.values()) or aud.get("spk") or aud.get("mic")
            if now - r.no_viewer_since > AUTO_OFF_SEC and (any_on or not r.cams_off_sent):
                for c in ("front", "rear"):
                    try:
                        await r.send({"t": "cam", "cam": c, "on": False})
                    except Exception:
                        pass
                await r.send({"t": "mic", "on": False})
                await r.send({"t": "spk", "on": False})
                await r.send({"t": "stop"})
                await r.send({"t": "tel", "hz": IDLE_TEL_HZ})  # no viewer -> sparse telemetry is enough
                r.cams_off_sent = True
                print(f"[auto-off] {r.id}: no viewer -> cameras off")


# ---------------------------------------------------------------- RTK corrections (NTRIP / TCP)


def nmea_gga(lat: float, lon: float, alt: float = 0.0) -> str:
    """Minimal GGA sentence with the rover position (network/VRS casters need it)."""
    t = time.gmtime()
    hms = f"{t.tm_hour:02d}{t.tm_min:02d}{t.tm_sec:02d}.00"
    la, lo = abs(lat), abs(lon)
    lat_s = f"{int(la):02d}{(la - int(la)) * 60:08.5f}"
    lon_s = f"{int(lo):03d}{(lo - int(lo)) * 60:08.5f}"
    body = (f"GPGGA,{hms},{lat_s},{'N' if lat >= 0 else 'S'},{lon_s},{'E' if lon >= 0 else 'W'},"
            f"1,12,1.0,{alt:.1f},M,0.0,M,,")
    cs = 0
    for ch in body:
        cs ^= ord(ch)
    return f"${body}*{cs:02X}\r\n"


class RTKRelay:
    """A single correction source (an NTRIP caster or a plain TCP source, e.g. your own base) for all
    rovers with RTK enabled. Connected only while at least one such rover is online."""

    def __init__(self, source: str):
        self.src = urlparse(source) if source else None
        self.state = "disabled" if not source else "idle"
        self.bytes = 0

    def wanted(self) -> list[Rover]:
        return [r for r in rovers.values() if r.rtk_on]

    def gga(self) -> bytes | None:
        for r in self.wanted():
            g = (r.tel or {}).get("gps") or {}
            if g.get("fix", 0) > 0:
                return nmea_gga(g["lat"], g["lon"], g.get("alt", 0)).encode()
        return None

    async def connect(self):
        u = self.src
        port = u.port or (2101 if u.scheme == "ntrip" else 0)
        rd, wr = await asyncio.wait_for(asyncio.open_connection(u.hostname, port), 10)
        if u.scheme == "ntrip":
            mount = u.path.lstrip("/")
            hdr = [f"GET /{mount} HTTP/1.0", "User-Agent: NTRIP rover-private/1.1", "Accept: */*",
                   "Connection: close"]
            if u.username:
                cred = f"{unquote(u.username)}:{unquote(u.password or '')}"
                hdr.append("Authorization: Basic " + base64.b64encode(cred.encode()).decode())
            wr.write(("\r\n".join(hdr) + "\r\n\r\n").encode())
            await wr.drain()
            first = (await asyncio.wait_for(rd.readline(), 10)).decode(errors="replace").strip()
            if "200" not in first or first.startswith("SOURCETABLE"):
                wr.close()
                raise ConnectionError(f"caster replied '{first[:60]}' (check the mountpoint/credentials)")
            if first.startswith("HTTP"):
                while (await asyncio.wait_for(rd.readline(), 10)).strip():
                    pass
        return rd, wr

    async def run(self):
        if not self.src:
            return
        backoff = 5
        while True:
            if not self.wanted():
                self.state = "idle"
                await asyncio.sleep(1)
                continue
            wr = None
            try:
                self.state = "connecting"
                rd, wr = await self.connect()
                self.state = "connected"
                print(f"[rtk] connected to {self.src.hostname}")
                backoff = 5
                last_gga = 0.0
                while self.wanted():
                    if self.src.scheme == "ntrip" and time.time() - last_gga > RTK_GGA_SEC:
                        g = self.gga()
                        if g:
                            wr.write(g)
                            await wr.drain()
                            last_gga = time.time()
                    data = await asyncio.wait_for(rd.read(4096), 30)
                    if not data:
                        raise ConnectionError("source closed the connection")
                    self.bytes += len(data)
                    self.state = "receiving"
                    for r in self.wanted():
                        try:
                            await asyncio.wait_for(r.send_bytes(b"\x20" + data), 2)
                            r.rtk_bytes += len(data)
                            usage.add(r.id, "rtk", len(data))
                        except Exception:
                            pass
            except Exception as e:
                self.state = f"error: {e or type(e).__name__}"[:120]
                print(f"[rtk] {self.state}")
                await asyncio.sleep(backoff)
                backoff = min(backoff * 2, 60)
            finally:
                if wr:
                    try:
                        wr.close()
                    except Exception:
                        pass


rtk = RTKRelay(RTK_SOURCE)


@app.on_event("startup")
async def _startup():
    asyncio.create_task(housekeeping())
    asyncio.create_task(rtk.run())
