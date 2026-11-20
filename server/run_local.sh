#!/bin/sh
# Local test server on Linux/macOS (plain HTTP, no TLS).
# For a rover on LTE you need a public address with TLS - see docs/deploy-server.md.
set -e
cd "$(dirname "$0")"
[ -d .venv ] || python3 -m venv .venv
. .venv/bin/activate
pip install -q -r requirements.txt
export ROVER_TOKEN="${ROVER_TOKEN:-testtoken}"
export DASH_PASSWORD="${DASH_PASSWORD:-password}"
export SECRET="${SECRET:-local-test}"
exec uvicorn app:app --host 0.0.0.0 --port 8080 --ws-ping-interval 120 --ws-ping-timeout 60
