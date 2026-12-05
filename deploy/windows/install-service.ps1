#Requires -RunAsAdministrator
param(
    [string]$BinaryPath = "C:\Program Files\Vraxter\vraxter.exe",
    [string]$HomeDir    = "C:\ProgramData\Vraxter",
    [string]$ObsListen  = "127.0.0.1:9090",
    [string]$ServiceName = "VraxterKernel",
    [switch]$Uninstall
)

$ErrorActionPreference = "Stop"

if ($Uninstall) {
    if (Get-Service -Name $ServiceName -ErrorAction SilentlyContinue) {
        Stop-Service -Name $ServiceName -Force -ErrorAction SilentlyContinue
        sc.exe delete $ServiceName | Out-Null
        Write-Host "Service '$ServiceName' removed."
    } else {
        Write-Host "Service '$ServiceName' not found."
    }
    exit 0
}

if (-not (Test-Path $BinaryPath)) {
    throw "Vraxter binary not found at '$BinaryPath'. Install and verify release signatures first."
}

New-Item -ItemType Directory -Force -Path $HomeDir | Out-Null
# Restrict home directory ACLs to SYSTEM and Administrators only
icacls $HomeDir /inheritance:r /grant:r "SYSTEM:(OI)(CI)F" "Administrators:(OI)(CI)F" | Out-Null

$binArgs = "`"$BinaryPath`" --home `"$HomeDir`" up --profile production --obs-listen $ObsListen"

if (Get-Service -Name $ServiceName -ErrorAction SilentlyContinue) {
    Stop-Service -Name $ServiceName -Force -ErrorAction SilentlyContinue
    sc.exe config $ServiceName binPath= $binArgs start= auto | Out-Null
} else {
    New-Service -Name $ServiceName -BinaryPathName $binArgs -DisplayName "Vraxter Sovereign Trust Kernel" -Description "Hardened Vraxter execution trust kernel daemon (production profile)" -StartupType Automatic | Out-Null
}

sc.exe failure $ServiceName reset= 86400 actions= restart/5000/restart/15000/restart/30000 | Out-Null
Start-Service -Name $ServiceName
Write-Host "Service '$ServiceName' installed and started with --profile production."
