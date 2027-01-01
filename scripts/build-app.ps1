# 打桌面版：先编译服务端，再编译内嵌它的壳（cgo 需要 gcc）
# 用法：pwsh -File scripts\build-app.ps1
# 产物：dist\fanqie-desktop.exe
param(
    [string]$Version = "7.5.1"
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$env:Path = "C:\Program Files\Go\bin;C:\msys64\mingw64\bin;" + $env:Path
$env:CGO_ENABLED = "1"
$env:CC = "gcc"
$env:CXX = "g++"

New-Item -ItemType Directory -Force -Path "cmd\fanqie-app\bin", "dist" | Out-Null

Write-Host "1/2 编译服务端..."
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags "-s -w -X main.serverVersion=$Version" -o "cmd\fanqie-app\bin\fanqie-server.exe" .\cmd\fanqie-server
if ($LASTEXITCODE -ne 0) { throw "服务端编译失败" }

Write-Host "2/2 编译桌面壳..."
$env:CGO_ENABLED = "1"
go build -trimpath -ldflags "-H windowsgui -s -w" -o "dist\fanqie-desktop.exe" .\cmd\fanqie-app
if ($LASTEXITCODE -ne 0) { throw "桌面壳编译失败" }

$size = [math]::Round((Get-Item "dist\fanqie-desktop.exe").Length / 1MB, 2)
Write-Host "完成：dist\fanqie-desktop.exe ($size MB)"
