"""End-to-end test: server + `roveragent -sim`. Logs in, switches a camera on, drives, requests a snapshot.

Usage: python tests/e2e_test.py [http://127.0.0.1:8080]   (server started with DASH_PASSWORD=password)
"""
import asyncio, json, os, sys, time, urllib.request, urllib.parse, http.cookiejar
import websockets

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:8080"

def login():
    cj = http.cookiejar.CookieJar()
    op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))
    op.open(BASE + "/login", data=urllib.parse.urlencode({"password": os.environ.get("DASH_PASSWORD", "password")}).encode())
    return "; ".join(f"{c.name}={c.value}" for c in cj)

async def main():
    cookie = login()
    assert "rover_session" in cookie, cookie
    uri = BASE.replace("http", "ws") + "/ws/ui"
    async with websockets.connect(uri, additional_headers={"Cookie": cookie}, max_size=None) as ws:
        hello = json.loads(await ws.recv())
        print("hello:", hello["rover"], hello["online"])
        await ws.send(json.dumps({"t": "sub", "cams": ["front", "rear"]}))
        await ws.send(json.dumps({"t": "cam", "cam": "front", "on": True, "w": 640, "h": 360, "fps": 10, "kbps": 300}))
        t0 = time.time(); vids = 0; keys = 0; vbytes = 0; tel = None; jpeg = None; drove = False; pos0 = None
        while time.time() - t0 < 12:
            m = await asyncio.wait_for(ws.recv(), 5)
            if isinstance(m, bytes):
                if m[1] & 2:
                    jpeg = len(m) - 8
                else:
                    vids += 1; vbytes += len(m); keys += m[1] & 1
                continue
            o = json.loads(m)
            if o["t"] == "tel":
                tel = o
                g = o["gps"]
                if g["fix"] > 0 and pos0 is None:
                    pos0 = (g["lat"], g["lon"])
            if time.time() - t0 > 3 and not drove:
                drove = True
                async def drive():
                    for _ in range(30):
                        await ws.send(json.dumps({"t": "drive", "lin": 1, "ang": 0}))
                        await asyncio.sleep(0.1)
                    await ws.send(json.dumps({"t": "snap", "cam": "rear", "w": 640, "h": 360, "q": 70}))
                asyncio.create_task(drive())
        await ws.send(json.dumps({"t": "cam", "cam": "front", "on": False}))
        g = tel["gps"]
        moved = ((g["lat"] - pos0[0]) ** 2 + (g["lon"] - pos0[1]) ** 2) ** .5 * 111000 if pos0 else 0
        print(f"video frames={vids} keyframes={keys} bytes={vbytes} (~{vbytes*8/12/1000:.0f} kb/s)")
        print("jpeg snapshot bytes:", jpeg)
        print("tel mcu:", json.dumps(tel["mcu"])[:200])
        print("cams:", tel["cams"])
        print(f"moved ~{moved:.1f} m; srv:", tel.get("srv"))
        assert vids > 50 and keys >= 1 and jpeg and moved > 1.5 and tel["mcu"]["online"]
        print("E2E OK")

asyncio.run(main())
