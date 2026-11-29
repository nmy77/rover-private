"""Navigation test against the simulator: drives a square of waypoints and reports how closely the
rover passed each waypoint and where it stopped.

Usage: python tests/nav_test.py [http://127.0.0.1:8080] [--rtk] [--side 15] [--radius 1.5]
Requires a server with DASH_PASSWORD=password and `roveragent -sim` connected.
With --rtk the server must have RTK_SOURCE configured (e.g. tests/fake_caster.py).
"""
import argparse, asyncio, json, math, os, time, urllib.request, urllib.parse, http.cookiejar
import websockets

ap = argparse.ArgumentParser()
ap.add_argument("base", nargs="?", default="http://127.0.0.1:8080")
ap.add_argument("--rtk", action="store_true")
ap.add_argument("--side", type=float, default=15)
ap.add_argument("--radius", type=float, default=1.5)
ap.add_argument("--timeout", type=float, default=240)
ap.add_argument("--truth", help="SIM_TRUTH_FILE of the simulator (true position, for exact error statistics)")
a = ap.parse_args()


def login():
    cj = http.cookiejar.CookieJar()
    op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))
    op.open(a.base + "/login", data=urllib.parse.urlencode({"password": os.environ.get("DASH_PASSWORD", "password")}).encode())
    return "; ".join(f"{c.name}={c.value}" for c in cj)


def dist(p, q):
    dy = (q[0] - p[0]) * 111320
    dx = (q[1] - p[1]) * 111320 * math.cos(math.radians(p[0]))
    return math.hypot(dx, dy)


def offset(p, de, dn):
    return [p[0] + dn / 111320, p[1] + de / (111320 * math.cos(math.radians(p[0])))]


def seg_dist(p, a_, b_):
    """distance (m) of p from segment a_-b_"""
    ax, ay = 0.0, 0.0
    bx = (b_[1] - a_[1]) * 111320 * math.cos(math.radians(a_[0])); by = (b_[0] - a_[0]) * 111320
    px = (p[1] - a_[1]) * 111320 * math.cos(math.radians(a_[0])); py = (p[0] - a_[0]) * 111320
    L2 = bx * bx + by * by
    u = max(0, min(1, (px * bx + py * by) / L2)) if L2 else 0
    return math.hypot(px - u * bx, py - u * by)


def truth_stats(wps, t0):
    pts = []
    with open(a.truth) as f:
        for line in f:
            la, lo, _ = map(float, line.split())
            pts.append([la, lo])
    pts = pts[-int((time.time() - t0) * 5) - 10:]  # this mission only (5 samples/s)
    best = [min(dist(p, w) for p in pts) for w in wps]
    segs = list(zip([pts[0]] + wps[:-1], wps))
    xte = [min(seg_dist(p, s0, s1) for s0, s1 in segs) for p in pts]
    rms = math.sqrt(sum(x * x for x in xte) / len(xte))
    print("TRUE closest approach per waypoint (m):", [round(b, 2) for b in best])
    print(f"TRUE distance from planned path: rms {rms:.2f} m, max {max(xte):.2f} m")
    print(f"TRUE stop distance from final waypoint: {dist(pts[-1], wps[-1]):.2f} m")


async def main():
    cookie = login()
    async with websockets.connect(a.base.replace("http", "ws") + "/ws/ui", additional_headers={"Cookie": cookie}, max_size=None) as ws:
        await ws.recv()
        await ws.send(json.dumps({"t": "tel", "hz": 5}))
        await ws.send(json.dumps({"t": "rtk", "on": a.rtk}))

        async def tel():
            while True:
                o = json.loads(await ws.recv()) if True else None
                if isinstance(o, dict) and o.get("t") == "tel":
                    return o

        t = await tel()
        if a.rtk:  # wait for RTK fix
            t0 = time.time()
            while t["gps"]["fix"] != 4 and time.time() - t0 < 40:
                t = await tel()
            print("gps fix:", t["gps"]["fix"], "acc:", t["gps"]["acc"], "rtk:", t["srv"].get("rtk"))
        start = [t["gps"]["lat"], t["gps"]["lon"]]
        s = a.side
        wps = [offset(start, 0, s), offset(start, s, s), offset(start, s, 0), offset(start, 0, 0)]
        await ws.send(json.dumps({"t": "nav", "cmd": "start", "wps": wps, "speed": 0.5, "radius": a.radius}))
        best = [1e9] * len(wps)
        t0 = time.time()
        last = None
        hs = set()
        while time.time() - t0 < a.timeout:
            t = await tel()
            g, n = t["gps"], t["nav"]
            p = [g["lat"], g["lon"]]
            for i, w in enumerate(wps):
                best[i] = min(best[i], dist(p, w))
            hs.add((n.get("hsrc"), n.get("gyro")))
            if n["state"] != last:
                print(f"{time.time() - t0:5.1f}s nav {n['state']} {n.get('msg')}")
                last = n["state"]
            if n["state"] == "done":
                break
        await asyncio.sleep(1.5)
        t = await tel()
        if a.truth:
            truth_stats(wps, t0)
        stop = dist([t["gps"]["lat"], t["gps"]["lon"]], wps[-1])
        print("heading sources seen:", sorted(map(str, hs)))
        print("closest approach per waypoint (m):", [round(b, 2) for b in best])
        print(f"stop distance from final waypoint: {stop:.2f} m, time {time.time() - t0:.0f} s")
        ok = t["nav"]["state"] == "done" and max(best) < max(2.5, a.radius * 2)
        print("NAV OK" if ok else "NAV FAILED")
        raise SystemExit(0 if ok else 1)

asyncio.run(main())
