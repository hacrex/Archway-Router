$ErrorActionPreference = 'Stop'
$target = Join-Path $env:LOCALAPPDATA 'Programs\Archway AI'
$marker = Join-Path $target '.archway-desktop-install'
$shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) 'Archway AI.lnk'
if (-not (Test-Path -LiteralPath $marker -PathType Leaf)) { throw 'No recognized Archway AI installation.' }
if ((Get-Item -LiteralPath $target).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Refusing to remove a redirected directory.' }
if ((Read-Host 'Close Archway first. Remove application files and shortcut (keep user data)? Type YES') -cne 'YES') { return }
Remove-Item -LiteralPath $shortcut -ErrorAction SilentlyContinue
Remove-Item -LiteralPath $target -Recurse -Force
Write-Host 'Removed application. Your history, credentials and gateway data are retained.'
