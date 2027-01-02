# Per-user installer for the unsigned Archway AI desktop preview.
$ErrorActionPreference = 'Stop'
$source = $PSScriptRoot
$target = Join-Path $env:LOCALAPPDATA 'Programs\Archway AI'
$shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) 'Archway AI.lnk'
if (-not (Test-Path (Join-Path $source 'Archway AI.exe'))) { throw 'Extract the full Archway archive first.' }
if (Test-Path $target) { throw 'An installation already exists. Close Archway and run its Uninstall.ps1 first.' }
if ((Read-Host 'Install unsigned Archway AI preview for your user? Type YES') -cne 'YES') { return }
New-Item -ItemType Directory -Path $target -ErrorAction Stop | Out-Null
try {
  Get-ChildItem -LiteralPath $source -Force | Copy-Item -Destination $target -Recurse -Force
  Set-Content -LiteralPath (Join-Path $target '.archway-desktop-install') -Value 'Archway AI desktop preview'
  $shell = New-Object -ComObject WScript.Shell
  $link = $shell.CreateShortcut($shortcut)
  $link.TargetPath = Join-Path $target 'Archway AI.exe'
  $link.WorkingDirectory = $target
  $link.Save()
} catch {
  Write-Warning 'Installation was incomplete. Review the installation directory before retrying.'
  throw
}
Write-Host 'Installed Archway AI. Open it from the Start menu. User data is stored separately.'
