# Installs sshdrop for the current user and adds it to PATH. No admin rights needed.
param([string]$Dir = "$env:LOCALAPPDATA\Programs\sshdrop", [switch]$NoPath)
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force $Dir | Out-Null
foreach ($f in 'sshdrop.exe', 'conpty.dll', 'OpenConsole.exe', 'THIRD-PARTY-NOTICES.txt') {
    $to = Join-Path $Dir $f
    # Files in use by open sessions cannot be overwritten, but can be renamed.
    if (Test-Path $to) { Move-Item -Force $to "$to.$([DateTime]::Now.Ticks).old" }
    Copy-Item (Join-Path $PSScriptRoot $f) $to
    Unblock-File $to
}
Get-ChildItem $Dir -Filter *.old | ForEach-Object { try { Remove-Item $_.FullName -ErrorAction Stop } catch {} }
if (-not $NoPath) {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    $old = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
    if (($old -split ';' | ForEach-Object { $_.TrimEnd('\') }) -notcontains $Dir) {
        $new = if ($old) { $old.TrimEnd(';') + ';' + $Dir } else { $Dir }
        $key.SetValue('Path', $new, 'ExpandString')
        [Environment]::SetEnvironmentVariable('SSHDROP_REFRESH', $null, 'User') # tell Windows about it
    }
    $key.Close()
}
if (-not (Test-Path "$env:SystemRoot\System32\OpenSSH\ssh.exe")) {
    Write-Warning 'OpenSSH Client is missing. Run as administrator: Add-WindowsCapability -Online -Name OpenSSH.Client~~~~0.0.1.0'
}
Write-Output "Installed to $Dir. Open a new terminal and run: sshdrop user@host"
