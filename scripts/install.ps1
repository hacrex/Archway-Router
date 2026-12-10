# Install Archway on Windows (PowerShell 5.1 or later).
#   $env:ARCHWAY_REPO = "owner/archway"; .\install.ps1 [-Service] [-Dir "$env:LOCALAPPDATA\Archway\bin"] [-Version v0.9.0]
#   .\install.ps1 -FromDir .\dist        (use a binary you already built or downloaded)
# Downloads the release, checks its SHA-256, installs archway.exe, runs "archway setup".
param(
  [string]$Dir = "$env:LOCALAPPDATA\Archway\bin",
  [string]$Version = "latest",
  [string]$FromDir = "",
  [switch]$Service
)
$ErrorActionPreference = "Stop"

$arch = if ([Environment]::Is64BitOperatingSystem) { if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" } } else { throw "32-bit Windows is not supported" }
$name = "archway_windows_$arch"
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("archway-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  if ($FromDir) {
    $zip = Join-Path $FromDir "$name.zip"
    if (Test-Path $zip) { Expand-Archive $zip -DestinationPath $tmp }
    else {
      $exe = Join-Path $FromDir "$name.exe"
      if (-not (Test-Path $exe)) { $exe = Join-Path $FromDir "archway.exe" }
      Copy-Item $exe (Join-Path $tmp "archway.exe")
    }
  } else {
    if (-not $env:ARCHWAY_REPO) { throw "Set `$env:ARCHWAY_REPO = 'owner/repo' (the GitHub repository that publishes the releases)" }
    $base = if ($Version -eq "latest") { "https://github.com/$($env:ARCHWAY_REPO)/releases/latest/download" } else { "https://github.com/$($env:ARCHWAY_REPO)/releases/download/$Version" }
    Write-Host "Downloading $name from $($env:ARCHWAY_REPO) ($Version)"
    Invoke-WebRequest "$base/$name.zip" -OutFile (Join-Path $tmp "$name.zip")
    Invoke-WebRequest "$base/checksums.txt" -OutFile (Join-Path $tmp "checksums.txt")
    $line = Get-Content (Join-Path $tmp "checksums.txt") | Where-Object { $_ -match " $name\.zip$" } | Select-Object -First 1
    if (-not $line) { throw "No checksum listed for $name.zip" }
    $want = ($line -split " ")[0].ToLower()
    $got = (Get-FileHash (Join-Path $tmp "$name.zip") -Algorithm SHA256).Hash.ToLower()
    if ($got -ne $want) { throw "Checksum mismatch, refusing to install" }
    Expand-Archive (Join-Path $tmp "$name.zip") -DestinationPath $tmp
  }
  New-Item -ItemType Directory -Force -Path $Dir | Out-Null
  Copy-Item (Join-Path $tmp "archway.exe") (Join-Path $Dir "archway.exe") -Force
  Write-Host "Installed $Dir\archway.exe"
  $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
  if (($userPath -split ";") -notcontains $Dir) {
    [Environment]::SetEnvironmentVariable("Path", "$userPath;$Dir", "User")
    Write-Host "Added $Dir to your PATH. Open a new terminal to use 'archway'."
  }
  & (Join-Path $Dir "archway.exe") setup
  if ($Service) { & (Join-Path $Dir "archway.exe") service install }
} finally {
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
