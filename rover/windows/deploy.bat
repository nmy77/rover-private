@echo off
REM Deploy rover-private to the rover over ADB (rover Wi-Fi hotspot 192.168.11.1:5555 or USB).
REM Usage:  deploy.bat          (Wi-Fi)
REM         deploy.bat usb      (USB cable)
REM Expects:  ..\..\dist\roveragent, ..\..\dist\camstream   (release binaries or your own build)
REM           ..\scripts\agent.env                          (copy of agent.env.example, filled in)
REM           ..\scripts\ca.pem                             (CA bundle, see docs/install-rover.md)
setlocal
if "%ADB%"=="" set ADB=adb
cd /d %~dp0
set DIST=..\..\dist
set SCR=..\scripts

if not exist "%DIST%\roveragent" ( echo ERROR: %DIST%\roveragent not found & exit /b 1 )
if not exist "%DIST%\camstream"  ( echo ERROR: %DIST%\camstream not found & exit /b 1 )
if not exist "%SCR%\agent.env"   ( echo ERROR: %SCR%\agent.env not found - copy agent.env.example and edit it & exit /b 1 )

if /I not "%1"=="usb" "%ADB%" connect 192.168.11.1:5555
"%ADB%" wait-for-device
"%ADB%" shell mkdir -p /userdata/rover
REM upload under temporary names and rename (works while the old binaries are running)
"%ADB%" push "%DIST%\roveragent" /userdata/rover/roveragent.new
"%ADB%" push "%DIST%\camstream" /userdata/rover/camstream.new
for %%f in (start.sh stop.sh launch.sh noop.sh discover.sh autostart_install.sh autostart_remove.sh agent.env) do "%ADB%" push "%SCR%\%%f" /userdata/rover/%%f
if exist "%SCR%\ca.pem" "%ADB%" push "%SCR%\ca.pem" /userdata/rover/ca.pem
"%ADB%" shell "cd /userdata/rover && mv roveragent.new roveragent && mv camstream.new camstream && sed -i 's/\r$//' *.sh agent.env && chmod 755 roveragent camstream *.sh && md5sum roveragent camstream && (killall roveragent camstream 2>/dev/null; true)"
echo.
echo Done.
echo   Enable private mode:      "%ADB%" shell sh /userdata/rover/start.sh
echo   Agent log:                "%ADB%" shell tail -f /tmp/roveragent.log
echo   Autostart after boot:     "%ADB%" shell sh /userdata/rover/autostart_install.sh
echo   Back to stock firmware:   "%ADB%" shell sh /userdata/rover/stop.sh   (or reboot)
endlocal
