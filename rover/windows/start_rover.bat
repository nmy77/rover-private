@echo off
REM Enable private mode after a rover reboot (only needed if autostart is not installed).
setlocal
if "%ADB%"=="" set ADB=adb
"%ADB%" connect 192.168.11.1:5555
"%ADB%" wait-for-device
echo === SERVER_URL configured on the rover:
"%ADB%" shell "grep SERVER_URL /userdata/rover/agent.env"
"%ADB%" shell sh /userdata/rover/start.sh
echo.
echo Agent log (Ctrl+C stops the log only, the agent keeps running):
"%ADB%" shell tail -f /tmp/roveragent.log
endlocal
