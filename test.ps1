# SwiftGet: build everything and run ALL checks. A stage is finished only when
# this prints "ALL CHECKS PASSED".
#
#   powershell -ExecutionPolicy Bypass -File test.ps1            (everything except the internet check)
#   powershell -ExecutionPolicy Bypass -File test.ps1 -Internet  (also downloads a real 75 MB file from go.dev)

#   Two halves that do not depend on each other can run at the same time in two windows:
#   test.ps1 -Part engine   and   test.ps1 -Part app      (both must pass)

param([switch]$Internet, [ValidateSet('all', 'engine', 'app')][string]$Part = 'all')
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
$env:Path = "D:\Tools\go\bin;D:\Tools\w64devkit\bin;$env:Path"
$env:PLAYWRIGHT_BROWSERS_PATH = 'D:\Tools\playwright-browsers'
$out = Join-Path $PSScriptRoot 'test-output'
New-Item -ItemType Directory -Force $out | Out-Null

function Step($name, [scriptblock]$block) {
    Write-Host "`n=== $name ===" -ForegroundColor Cyan
    & $block
    if ($LASTEXITCODE -ne 0) { Write-Host "FAILED: $name" -ForegroundColor Red; exit 1 }
}

if ($Part -ne 'app') {
Step 'Code check (go vet)' { go vet ./... }
Step 'Engine tests' { go test -count=1 ./... }
Step 'Engine tests with the race detector (finds timing bugs)' { $env:CGO_ENABLED = '1'; go test -race -count=1 ./engine/ ./catcher/ ./grab/ ./bridge/ ./video/ ./bt/ ./tray/ ./meter/ ./installer/ ./search/ ./internal/guard/; $env:CGO_ENABLED = '' }
Step 'Grab from page: the real Word and Excel open the saved files' {
    $s = Join-Path $out ('grab-sample-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
    $env:SAMPLE_OUT = $s
    go test -count=1 -run TestZZSample ./grab/
    $env:SAMPLE_OUT = ''
    if ($LASTEXITCODE -ne 0) { return }
    powershell -NoProfile -ExecutionPolicy Bypass -File .\check-office.ps1 -Folder $s
}
}
if ($Part -eq 'engine') { Write-Host "`nENGINE HALF PASSED" -ForegroundColor Green; exit 0 }
Step 'Build SwiftGet.exe' { go build -tags desktop,production -ldflags "-w -s -H windowsgui" -o build\SwiftGet.exe . }
Step 'SwiftGet.exe has its own icon' {
    Add-Type -AssemblyName System.Drawing
    $b = ([System.Drawing.Icon]::ExtractAssociatedIcon((Resolve-Path build\SwiftGet.exe))).ToBitmap()
    $n = 0  # pixels of the light blue lines on the graphite tile
    for ($y = 0; $y -lt $b.Height; $y++) { for ($x = 0; $x -lt $b.Width; $x++) { $c = $b.GetPixel($x, $y); if ($c.R -gt 130 -and $c.R -lt 200 -and $c.B -gt 210) { $n++ } } }
    $dark = $b.GetPixel(3, [int]($b.Height / 2))
    if ($n -gt $b.Width * $b.Height * 0.04 -and $dark.A -gt 200 -and $dark.R -lt 70 -and $dark.B -lt 80) { Write-Host "icon OK ($n light blue pixels)"; $global:LASTEXITCODE = 0 } else { Write-Host "icon missing ($n light blue pixels, edge $dark)"; $global:LASTEXITCODE = 1 }
}
Step 'Build SwiftGet-Setup.exe (with yt-dlp and FFmpeg inside)' { powershell -NoProfile -ExecutionPolicy Bypass -File .\build-setup.ps1 }
Step 'SwiftGet-Setup.exe installs, its video tools work by themselves, uninstalls' {
    powershell -NoProfile -ExecutionPolicy Bypass -File .\check-setup.ps1 -Folder (Join-Path $out ('setup-' + (Get-Date -Format 'yyyyMMdd-HHmmss')))
}
Step 'Build test helpers' { go build -o build\uiharness.exe .\cmd\uiharness; if ($LASTEXITCODE -eq 0) { go build -o build\testsite.exe .\cmd\testsite } }
Step 'Window and Chrome extension tests (robot clicks through the screen and a real Chrome)' { npx playwright test }

# The fake website's port: the first one Windows lets us use (it reserves others after each restart).
$sp = 0
foreach ($try in 8765, 18765, 28765, 38765) {
    try { $l = New-Object System.Net.Sockets.TcpListener ([System.Net.IPAddress]::Loopback), $try; $l.Start(); $l.Stop(); $sp = $try; break } catch { }
}
if (-not $sp) { Write-Host 'FAILED: no free port for the fake website' -ForegroundColor Red; exit 1 }

Step 'Real SwiftGet.exe window: starts, downloads by itself, closes safely' {
    $d = Join-Path $out ('smoke-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
    New-Item -ItemType Directory -Force "$d\data" | Out-Null
    @{ downloadDir = "$d\dl"; connections = 8; maxActive = 3; scanFiles = $true; askWhere = $false; noMeter = $true; keepOnFullScreen = $true; welcomed = $true } | ConvertTo-Json | Set-Content "$d\data\settings.json" -Encoding ascii
    $site = Start-Process build\testsite.exe -ArgumentList '-port', "$sp" -PassThru -WindowStyle Hidden
    try {
        Start-Sleep -Milliseconds 500
        $env:SWIFTGET_DATA = "$d\data"
        $env:SWIFTGET_SELFTEST = "http://127.0.0.1:$sp/file/20971520/smoke.bin"
        $p = Start-Process build\SwiftGet.exe -PassThru
        $env:SWIFTGET_SELFTEST = ''; $env:SWIFTGET_DATA = ''
        $end = (Get-Date).AddSeconds(60)
        while (-not (Test-Path "$d\data\selftest.txt") -and (Get-Date) -lt $end -and -not $p.HasExited) { Start-Sleep -Milliseconds 300 }
        $p.Refresh()
        if ($p.MainWindowTitle -ne 'SwiftGet') { throw "window title is '$($p.MainWindowTitle)'" }
        if (-not (Test-Path "$d\data\selftest.txt")) { throw 'the real window never reported the finished download' }
        $report = Get-Content "$d\data\selftest.txt" -Raw
        Write-Host "  window says: $report"
        $ready = Select-String -Path "$d\data\swiftget.log" -Pattern 'window ready (\d+) ms' | Select-Object -First 1
        if (-not $ready) { throw 'swiftget.log does not say when the window was ready' }
        Write-Host "  window ready $($ready.Matches[0].Groups[1].Value) ms after the start (from swiftget.log)"
        if ($report -notmatch '^ok: smoke\.bin') { throw 'unexpected report' }
        $want = (Invoke-WebRequest "http://127.0.0.1:$sp/sha/20971520" -UseBasicParsing).Content
        $got = (Get-FileHash "$d\dl\Other\smoke.bin" -Algorithm SHA256).Hash.ToLower()
        if ($got -ne $want) { throw "file fingerprint wrong: $got vs $want" }
        Write-Host '  file fingerprint matches'

        # The door for the Chrome extension: only the extension may use it.
        $ext = @{ Origin = 'chrome-extension://fcjiocjnfcpjningeabidaiokhbeilch' }
        $door = $null
        # (Only this copy's door: your own SwiftGet may be open too.)
        $mine = @(Get-NetTCPConnection -State Listen -OwningProcess $p.Id -ErrorAction SilentlyContinue).LocalPort
        foreach ($port in (7810, 17810, 27810 | Where-Object { $mine -contains $_ })) {
            try {
                $r = Invoke-RestMethod "http://127.0.0.1:$port/hello" -Method Post -Headers $ext -Body '{}' -ContentType 'application/json' -TimeoutSec 3
                if ($r.app -eq 'SwiftGet') { $door = $port; break }
            } catch { }
        }
        if (-not $door) { throw 'the extension door is not open' }
        Write-Host "  extension door open on port $door"
        $refused = $false
        try { Invoke-WebRequest "http://127.0.0.1:$door/hello" -Method Post -Body '{}' -ContentType 'application/json' -UseBasicParsing -TimeoutSec 3 | Out-Null }
        catch { $refused = $_.Exception.Response.StatusCode.value__ -eq 403 }
        if (-not $refused) { throw 'the door answered a stranger' }
        Write-Host '  strangers are refused'
        $body = @{ url = "http://127.0.0.1:$sp/file/5242880/from-chrome.bin"; referrer = "http://127.0.0.1:$sp/page"; fileName = 'from-chrome.bin' } | ConvertTo-Json
        $added = Invoke-RestMethod "http://127.0.0.1:$door/add" -Method Post -Headers $ext -Body $body -ContentType 'application/json'
        if (-not $added.id) { throw 'the door did not take the download' }
        $f = "$d\dl\Other\from-chrome.bin"
        $end = (Get-Date).AddSeconds(30)
        while (-not (Test-Path $f) -and (Get-Date) -lt $end) { Start-Sleep -Milliseconds 300 }
        Start-Sleep -Milliseconds 500
        $want = (Invoke-WebRequest "http://127.0.0.1:$sp/sha/5242880" -UseBasicParsing).Content
        if (-not (Test-Path $f) -or (Get-FileHash $f -Algorithm SHA256).Hash.ToLower() -ne $want) { throw 'download handed over by the extension door is missing or wrong' }
        Write-Host '  a download handed over like the extension does arrived with the right fingerprint'
        # "Grab this page" from the extension: the page is taken and the window opens it.
        $page = @{ url = "http://127.0.0.1:$sp/article"; title = 'Coffee'; html = '<html><body><article><h1>Coffee</h1><p>Grown in the highlands of Ethiopia for a very long time.</p></article></body></html>' } | ConvertTo-Json
        $g = Invoke-RestMethod "http://127.0.0.1:$door/grab" -Method Post -Headers $ext -Body $page -ContentType 'application/json'
        if (-not $g.id) { throw 'the door did not take the page for Grab' }
        Write-Host '  a page sent like the extension does was taken for Grab'
        # X keeps SwiftGet running by the clock (window hidden); starting it again
        # brings that window back and makes no second copy (user request, 7 Dec).
        [void]$p.CloseMainWindow()
        Start-Sleep -Seconds 2
        $p.Refresh()
        if ($p.HasExited) { throw 'closing the window quit SwiftGet (it should keep running by the clock)' }
        if ($p.MainWindowHandle -ne [IntPtr]::Zero) { throw 'the window did not hide' }
        Write-Host '  X hides the window, SwiftGet keeps running'
        $env:SWIFTGET_DATA = "$d\data"
        $again = Start-Process build\SwiftGet.exe -PassThru
        if (-not $again.WaitForExit(10000)) { Stop-Process $again.Id -Force; throw 'a second SwiftGet kept running' }
        $end = (Get-Date).AddSeconds(10)
        do { Start-Sleep -Milliseconds 300; $p.Refresh() } while ($p.MainWindowHandle -eq [IntPtr]::Zero -and (Get-Date) -lt $end)
        if ($p.MainWindowHandle -eq [IntPtr]::Zero) { throw 'starting SwiftGet again did not bring its window back' }
        Write-Host '  starting it again shows the same window, no second copy'
        $q = Start-Process build\SwiftGet.exe -ArgumentList '/quit' -PassThru
        $env:SWIFTGET_DATA = ''
        [void]$q.WaitForExit(10000)
        if (-not $p.WaitForExit(20000)) { Stop-Process $p.Id -Force; throw 'SwiftGet did not close within 20 s' }
        $saved = Get-Content "$d\data\downloads.json" -Raw | ConvertFrom-Json
        if ($saved.downloads[0].status -ne 'done') { throw 'list not saved on close' }
        Write-Host '  closed safely and saved its list'
        $global:LASTEXITCODE = 0
    } catch {
        Write-Host "  $_" -ForegroundColor Red
        if ($p -and -not $p.HasExited) { Stop-Process $p.Id -Force }
        $global:LASTEXITCODE = 1
    } finally {
        Stop-Process $site.Id -ErrorAction SilentlyContinue
    }
}

Step 'Real SwiftGet.exe crashes: it starts again by itself, keeps a report, never loops' {
    $d = Join-Path $out ('crash-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
    New-Item -ItemType Directory -Force "$d\data" | Out-Null
    @{ downloadDir = "$d\dl"; askWhere = $false; noMeter = $true; scanFiles = $false; welcomed = $true } | ConvertTo-Json | Set-Content "$d\data\settings.json" -Encoding ascii
    $exe = (Resolve-Path build\SwiftGet.exe).Path
    $mine = { Get-Process SwiftGet -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe } }
    $again = $null
    try {
        $env:SWIFTGET_DATA = "$d\data"; $env:SWIFTGET_CRASHTEST = '6s'
        $p = Start-Process $exe -PassThru
        $env:SWIFTGET_CRASHTEST = ''; $env:SWIFTGET_DATA = ''
        if (-not $p.WaitForExit(40000)) { throw 'it did not crash on purpose' }
        if ($p.ExitCode -ne 2) { throw "it ended with code $($p.ExitCode), not as a crash (2)" }
        Write-Host '  crashed on purpose (exit code 2)'
        $end = (Get-Date).AddSeconds(30)
        do {
            Start-Sleep -Milliseconds 300
            $again = & $mine | Where-Object { $_.Id -ne $p.Id -and $_.MainWindowTitle -eq 'SwiftGet' } | Select-Object -First 1
        } while (-not $again -and (Get-Date) -lt $end)
        if (-not $again) { throw 'SwiftGet was not started again after the crash' }
        Write-Host '  started again by itself, with its window'
        $rep = Get-Content "$d\data\crash.log" -Raw -ErrorAction SilentlyContinue
        if ($rep -notmatch 'crash test \(SWIFTGET_CRASHTEST\)' -or $rep -notmatch 'goroutine') { throw "crash.log lacks the details: $rep" }
        Write-Host '  crash.log has the details'
        $log = Get-Content "$d\data\swiftget.log" -Raw
        if ($log -notmatch 'started again after a crash') { throw 'swiftget.log does not say it was started again' }
        # Quit for real: everything ends (the watcher too), and nothing comes back.
        $env:SWIFTGET_DATA = "$d\data"
        $q = Start-Process $exe -ArgumentList '/quit' -PassThru
        $env:SWIFTGET_DATA = ''
        [void]$q.WaitForExit(10000)
        if (-not $again.WaitForExit(25000)) { throw 'it did not close after /quit' }
        Start-Sleep -Seconds 3
        $left = @(& $mine)
        if ($left.Count) { throw "after Quit, $($left.Count) SwiftGet program(s) still run (a watcher or a restart)" }
        Write-Host '  Quit closes it for good: no watcher left, not started again'
        $global:LASTEXITCODE = 0
    } catch {
        Write-Host "  $_" -ForegroundColor Red
        & $mine | Stop-Process -Force -ErrorAction SilentlyContinue
        $global:LASTEXITCODE = 1
    }
}

if ($Internet) {
    Step 'Real internet download (go.dev, checked against its published fingerprint)' {
        go run .\cmd\netcheck -out (Join-Path $out 'net')
    }
    Step 'Real search (YouTube and the Internet Archive) and a real YouTube channel' { $env:SWIFTGET_INTERNET = '1'; go test -count=1 -run TestRealInternet -v ./search/ ./video/ ./engine/; $env:SWIFTGET_INTERNET = '' }
}

if ($Part -eq 'app') { Write-Host "`nAPP HALF PASSED" -ForegroundColor Green; exit 0 }
Write-Host "`nALL CHECKS PASSED" -ForegroundColor Green
