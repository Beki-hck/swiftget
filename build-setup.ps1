# Makes build\SwiftGet-Setup.exe and build\SwiftGet.zip (the download) from build\SwiftGet.exe. Used by test.ps1 and by GitHub's build.
# Inside: SwiftGet.exe, the small uninstaller, the Chrome extension, yt-dlp, FFmpeg and the licences.
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
$p = 'cmd\setup\payload'
function Check($what) { if ($LASTEXITCODE -ne 0) { Write-Host "Could not make: $what"; exit 1 } }

Copy-Item build\SwiftGet.exe "$p\SwiftGet.exe" -Force
if (Test-Path "$p\extension") { Remove-Item -Recurse -Force "$p\extension" }
Copy-Item -Recurse extension "$p\extension"
foreach ($f in 'LICENSE', 'THIRD_PARTY_NOTICES.txt') { if (Test-Path $f) { Copy-Item $f "$p\$f" -Force } }
$v = (Select-String -Path main.go -Pattern 'const version = "(.+)"').Matches[0].Groups[1].Value
Set-Content -Path "$p\version.txt" -Value $v -Encoding ascii
go run .\cmd\gettools
Check 'the video tools (yt-dlp, FFmpeg)'
go build -trimpath -tags uninstaller -ldflags "-w -s -H windowsgui" -o "$p\uninstall.exe" .\cmd\setup
Check 'the uninstaller'
go build -trimpath -ldflags "-w -s -H windowsgui" -o build\SwiftGet-Setup.exe .\cmd\setup
Check 'SwiftGet-Setup.exe'
# SwiftGet.zip: what people download. The setup program and one short page of help.
Copy-Item 'cmd\setup\Read me first.txt' build\ -Force
if (Test-Path build\SwiftGet.zip) { Remove-Item build\SwiftGet.zip -Force }
Compress-Archive -Path build\SwiftGet-Setup.exe, 'build\Read me first.txt' -DestinationPath build\SwiftGet.zip
Write-Host ("SwiftGet-Setup.exe {0} OK ({1:N0} MB)" -f $v, ((Get-Item build\SwiftGet-Setup.exe).Length / 1MB))
exit 0
