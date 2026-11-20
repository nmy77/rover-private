@echo off
REM Local test server on Windows (plain HTTP, no TLS).
REM For a rover on LTE you need a public address with TLS - see docs/deploy-server.md.
cd /d %~dp0
if not exist .venv python -m venv .venv
call .venv\Scripts\activate
pip install -q -r requirements.txt
if "%ROVER_TOKEN%"=="" set ROVER_TOKEN=testtoken
if "%DASH_PASSWORD%"=="" set DASH_PASSWORD=password
if "%SECRET%"=="" set SECRET=local-test
uvicorn app:app --host 0.0.0.0 --port 8080 --ws-ping-interval 120 --ws-ping-timeout 60
