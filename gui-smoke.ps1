$ErrorActionPreference = 'Stop'
$exe = "D:\AI work\_repos\fanqie-go\dist\fanqie-desktop-1.5.11.exe"
$p = Start-Process -FilePath $exe -PassThru
Start-Sleep -Seconds 6
$alive = -not $p.HasExited
Write-Output ("ALIVE=" + $alive + " PID=" + $p.Id)
if ($alive) { Stop-Process -Id $p.Id -Force }