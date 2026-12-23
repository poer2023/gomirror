$ErrorActionPreference = "Stop"

New-Item -ItemType Directory -Force -Path build | Out-Null

# Requires Go 1.25+ and a MinGW-w64 / LLVM-MinGW C++ toolchain in PATH (e.g. via MSYS2 or scoop install mingw)
$env:CGO_ENABLED = "1"
$env:GOOS = "windows"
$env:GOARCH = "amd64"

Write-Host "Building GoMirror for Windows (D3D11 + MediaFoundation + UI Automation)..."
go build -ldflags="-H windowsgui -s -w" -o build\gomirror.exe .\cmd\gomirror
Write-Host "Built build\gomirror.exe"
