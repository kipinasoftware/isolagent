# Builds isolagent for native Windows (Hyper-V): bin\isolagent.exe, the
# guest agent bin\agentd (a Linux binary) and the image builder's initrd
# .out\initrd.cpio. Needs Go, and the Linux parts that `make windows-assets`
# builds in WSL first: the Alpine files in assets\ and the guest kernel
# assets\kernel-hyperv\vmlinux.
#
#	powershell -ExecutionPolicy Bypass -File scripts\build-windows.ps1

$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$src = Join-Path $repo 'src'

function Invoke-Go {
	& go @args
	if ($LASTEXITCODE -ne 0) { throw "go $args failed" }
}

$rootfs = Get-ChildItem (Join-Path $repo 'assets\alpine-minirootfs-*-x86_64.tar.gz') -ErrorAction SilentlyContinue | Sort-Object Name | Select-Object -Last 1
$apks = @(Get-ChildItem (Join-Path $repo 'assets\apk\*.apk') -ErrorAction SilentlyContinue)
if (-not $rootfs -or $apks.Count -eq 0) {
	throw "no Alpine files in assets\: run 'make windows-assets' in WSL, in this repository, first"
}

New-Item -ItemType Directory -Force (Join-Path $repo 'bin'), (Join-Path $repo '.out') | Out-Null

# --version prints the release, as the Makefile has it.
$release = git -C $repo describe --tags --always --dirty 2>$null
Write-Host "isolagent.exe"
Invoke-Go -C $src build -ldflags "-X main.release=$release" -o (Join-Path $repo 'bin\isolagent.exe') ./cmd/isolagent

Write-Host "agentd (linux/amd64)"
$env:GOOS = 'linux'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
try {
	Invoke-Go -C $src build -trimpath '-ldflags=-s -w' -o (Join-Path $repo 'bin\agentd') ./guest/agentd
} finally {
	Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED
}

Write-Host "initrd"
$initrdArgs = @('-rootfs', $rootfs.FullName)
foreach ($apk in $apks) { $initrdArgs += '-rootfs', $apk.FullName }
$initrdArgs += '-init', (Join-Path $repo 'bin\agentd'), '-o', (Join-Path $repo '.out\initrd.cpio')
Invoke-Go -C $src run ./cmd/mkinitrd @initrdArgs

if (-not (Test-Path (Join-Path $repo 'assets\kernel-hyperv\vmlinux'))) {
	Write-Warning "no assets\kernel-hyperv\vmlinux: run 'make windows-assets' in WSL before isolagent build or run"
}
Write-Host "done: $(Join-Path $repo 'bin\isolagent.exe')"
