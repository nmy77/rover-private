"""Minimal fake NTRIP caster for testing the RTK relay: answers "ICY 200 OK" and sends a dummy
RTCM3-framed packet every second. Usage: python tests/fake_caster.py [port]   (default 2101)
Server: RTK_SOURCE=ntrip://user:pass@127.0.0.1:2101/TEST
"""
import asyncio, sys

PORT = int(sys.argv[1]) if len(sys.argv) > 1 else 2101


async def handle(rd, wr):
    req = b""
    while b"\r\n\r\n" not in req:
        chunk = await rd.read(1024)
        if not chunk:
            return
        req += chunk
    first = req.split(b"\r\n", 1)[0].decode(errors="replace")
    print("request:", first, "| auth:", b"Authorization" in req)
    if "/TEST" not in first:
        wr.write(b"SOURCETABLE 200 OK\r\n\r\nENDSOURCETABLE\r\n")
        await wr.drain()
        wr.close()
        return
    wr.write(b"ICY 200 OK\r\n")
    await wr.drain()

    async def reader():
        while True:
            d = await rd.read(1024)
            if not d:
                return
            if d.startswith(b"$GPGGA"):
                print("GGA from relay:", d.decode().strip())

    asyncio.create_task(reader())
    try:
        while True:
            payload = bytes(120)
            wr.write(bytes([0xD3, 0x00, len(payload)]) + payload + b"\x00\x00\x00")
            await wr.drain()
            await asyncio.sleep(1)
    except Exception:
        pass


async def main():
    srv = await asyncio.start_server(handle, "127.0.0.1", PORT)
    print("fake caster on", PORT)
    async with srv:
        await srv.serve_forever()

asyncio.run(main())
