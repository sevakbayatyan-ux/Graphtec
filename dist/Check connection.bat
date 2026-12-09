@echo off
title Graphtec connection check
set OUT=%~dp0connection-check.txt
echo Graphtec connection check  %DATE% %TIME% > "%OUT%"
echo. >> "%OUT%"
echo === This PC's network addresses === >> "%OUT%"
ipconfig | findstr /i "adapter IPv4 Subnet" >> "%OUT%"
echo. >> "%OUT%"
echo === Ping the cutter === >> "%OUT%"
ping -n 2 192.168.1.154 >> "%OUT%"
echo. >> "%OUT%"
echo === Cutter port 9100 === >> "%OUT%"
powershell -NoProfile -Command "$r = Test-NetConnection 192.168.1.154 -Port 9100 -WarningAction SilentlyContinue; '9100: ' + $(if($r.TcpTestSucceeded){'OPEN'}else{'closed / no answer'})" >> "%OUT%"
echo. >> "%OUT%"
echo === Is Graphtec Cutter running? === >> "%OUT%"
tasklist | findstr /i "GraphtecCutter Illustrator" >> "%OUT%"
echo. >> "%OUT%"
echo === Last lines of graphteccutter.log === >> "%OUT%"
powershell -NoProfile -Command "if(Test-Path '%~dp0graphteccutter.log'){ Get-Content '%~dp0graphteccutter.log' -Tail 30 } else { 'no log yet' }" >> "%OUT%"
type "%OUT%"
echo.
echo Saved to connection-check.txt - send that file (or a photo of this window).
pause
