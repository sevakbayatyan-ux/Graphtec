@echo off
echo This pretends to be the Graphtec FC8600 on this PC (port 9100).
echo In Graphtec Cutter, open Settings and set the cutter address to 127.0.0.1:9100
echo Jobs it receives are saved as pictures in the received-jobs folder.
echo Close this window to stop the simulator.
"%~dp0graphsim.exe" -addr 127.0.0.1:9100 -out "%~dp0received-jobs"
pause
