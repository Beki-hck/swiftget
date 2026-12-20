# Runs the real SwiftGet-Setup.exe into a folder of its own (never the installed SwiftGet):
# installs, checks that the video tools inside really work by themselves, updates, uninstalls.
param([Parameter(Mandatory)][string]$Folder)
$ErrorActionPreference = 'Stop'
$key = 'HKCU:\Software\SwiftGetTest\Uninstall\SetupCheck'
$env:SWIFTGET_SETUP_TEST = $Folder
$d = Join-Path $Folder 'SwiftGet'
function Must($ok, $what) { if (-not $ok) { throw "NOT TRUE: $what" }; Write-Host "  $what" }
function Run($exe, $arguments) {
    $p = Start-Process $exe -ArgumentList $arguments -PassThru
    if (-not $p.WaitForExit(120000)) { Stop-Process $p.Id -Force; throw "$exe did not finish" }
    if ($p.ExitCode -ne 0) { throw "$exe failed ($($p.ExitCode))" }
}
try {
    New-Item -ItemType Directory -Force $Folder | Out-Null
    # Like a person does: unpack the download, run the setup program in it.
    Expand-Archive build\SwiftGet.zip "$Folder\download"
    Must ((@(Get-ChildItem "$Folder\download").Name -join ', ') -eq 'Read me first.txt, SwiftGet-Setup.exe') 'SwiftGet.zip holds the setup program and the help page, nothing else'
    Run "$Folder\download\SwiftGet-Setup.exe" '/quiet'
    Must ((Get-FileHash "$d\SwiftGet.exe").Hash -eq (Get-FileHash build\SwiftGet.exe).Hash) 'SwiftGet.exe is installed'
    Must (Test-Path "$d\extension\manifest.json") 'the Chrome extension is installed'
    Must ((Get-Item "$d\Uninstall SwiftGet.exe").Length -lt 10MB) 'the uninstaller is small'
    Must ((Get-ItemProperty $key).EstimatedSize -gt 100000) 'Windows is told its size'
    # Only Windows' own folders: nothing from this PC may help the tools.
    $path = $env:Path; $env:Path = "$env:SystemRoot\System32"
    try {
        $yt = & "$d\tools\yt-dlp.exe" --version
        Must ($yt -match '^\d{4}\.\d{2}\.\d{2}') "yt-dlp $yt runs"
        & "$d\tools\ffmpeg.exe" -hide_banner -loglevel error -f lavfi -i testsrc=duration=1:size=320x240 -f lavfi -i sine=duration=1 -c:v libx264 -c:a aac -y "$Folder\made.mp4"
        Must ((Get-Item "$Folder\made.mp4").Length -gt 5000) 'ffmpeg runs and makes a video'
    } finally { $env:Path = $path }
    # An open SwiftGet is closed first (the old one must not go on running). Not on GitHub's computers: no desktop.
    $open = $null
    if (-not $env:CI) {
        $env:SWIFTGET_DATA = "$Folder\data"
        New-Item -ItemType Directory -Force $env:SWIFTGET_DATA | Out-Null
        @{ downloadDir = "$Folder\dl"; welcomed = $true } | ConvertTo-Json | Set-Content "$Folder\data\settings.json" -Encoding ascii
        $open = Start-Process "$d\SwiftGet.exe" -PassThru
        Start-Sleep 4
        Must (-not $open.HasExited) 'the installed SwiftGet starts'
    }
    Run (Resolve-Path build\SwiftGet-Setup.exe).Path '/quiet'
    if ($open) { Must ($open.WaitForExit(1000)) 'an open SwiftGet is closed before it is replaced' }
    Must (@(Get-ChildItem "$d" -Recurse -Filter *.old).Count -eq 0) 'installing over it works'
    # The uninstaller's last box may stay open for a while: here the file is held for 5 seconds.
    $hold = [IO.File]::Open("$d\Uninstall SwiftGet.exe", 'Open', 'Read', 'Read')
    Run "$d\Uninstall SwiftGet.exe" '/quiet'
    Start-Sleep 5; $hold.Close()
    $end = (Get-Date).AddSeconds(15)
    while ((Test-Path $d) -and (Get-Date) -lt $end) { Start-Sleep -Milliseconds 300 }
    Must (-not (Test-Path $d) -and -not (Test-Path $key)) 'uninstalling leaves nothing behind'
    exit 0
} catch { Write-Host "  $_" -ForegroundColor Red; if ($open -and -not $open.HasExited) { Stop-Process $open.Id -Force }; exit 1 }
