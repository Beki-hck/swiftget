# SwiftGet

A fast, free and open-source download manager for Windows.

### [⬇ Download SwiftGet.zip](../../releases/latest/download/SwiftGet.zip)

> [!IMPORTANT]
> **Windows may show a blue box: "Windows protected your PC".** To carry on, click **More info**, then **Run anyway**.
>
> Windows shows it because SwiftGet is not signed. A signing certificate costs money every year, and SwiftGet is free, so I don't pay for one. You don't have to take my word for it: all the code is on this page, GitHub builds the download from it, and you can [check that your copy is the real one](#check-your-download).

> [!NOTE]
> **SwiftGet is new, and one person makes it.** It has mostly been tested on Windows 11 with Chrome. It should work on Windows 10 and in browsers like Brave and Edge, but they have had little or no testing, so you may run into errors. It does not run on Mac or Linux. If something breaks, please [tell me](#your-privacy-and-reporting-a-problem).

## What it can do

### Downloads
- **Fast:** up to 32 connections per file, and a finished connection helps the slowest part left.
- **Reliable:** pause and resume, automatic retries, and it picks up where it stopped after a crash or restart.
- **Refresh link:** when a link runs out, paste a fresh one (or click the download again in Chrome) and it carries on from where it stopped.
- **Optional virus scan:** SwiftGet can check every finished download with Windows Defender. It's off if you want it off, just switch it in Settings.
- **Batch lists:** `photo[001-200].jpg` becomes 200 downloads.

### Videos
- Paste a link from more than 1,000 sites (through [yt-dlp](https://github.com/yt-dlp/yt-dlp)). Choose the quality, subtitles, the thumbnail or just a piece of the video.
- **Playlists and channels:** tick the videos you want, pick one quality, and they're saved numbered in a folder.
- **Live streams:** record them, and stop by hand or after a set time.
- **A download button on videos** in Chrome, with the qualities listed.

### Torrents
- Magnet links and .torrent files. **Tick only the files you want** (with "Only English" to skip language packs), even while it downloads.
- **Watch while it downloads:** a film starts playing before it's finished.

### Games in many parts
- Paste the page that lists the parts and choose **Download all game parts**. SwiftGet gets every part for you: Chrome presses the download buttons and waits out the timers, so you only step in for a CAPTCHA.
- **Learns new sites:** if SwiftGet can't find the download button on a site, it asks you to click it once in Chrome. It remembers that button and presses it by itself for the next parts from that site.
- **"I'm not a robot" checks stay yours:** SwiftGet brings the page to the front, you do the check, and it carries on from there.

### Find and save
- **Search in the app:** YouTube, the Internet Archive and torrent search plugins (like qBittorrent's), all from one box.
- **Save a page:** a web page's text, pictures, tables and files as Word, PDF, Markdown or Excel, or an offline copy of a whole site. Watch a page for changes.
- **"On this page":** click the Chrome extension and it shows the best few things to download from the page you're on.

### From your phone
- **Phone remote:** scan a QR code and see, pause, resume or add downloads from your phone over your home Wi-Fi, and save finished files to the phone.
- **Telegram bot (optional):** your own bot to add links, check progress and get a message when a download is done, from anywhere.

### Handy extras
- Speed limits, a schedule ("only between 01:00 and 07:00"), and "shut down when done".
- Groups, folders by file type, rules per site, history, backup and restore.
- Waits while you play a full-screen game, and keeps the PC awake while it downloads.
- Unpacks .zip, .7z and .rar by itself if you want.

## Download and install

### [⬇ Download SwiftGet.zip](../../releases/latest/download/SwiftGet.zip)

For Windows 10 and 11 (64-bit). Everything it needs is inside.

1. Open **SwiftGet.zip** and double-click **SwiftGet-Setup.exe**.
2. Click **Install**, then **Start SwiftGet**.

If Windows shows a blue box after step 1, click **More info**, then **Run anyway** ([why it appears](#swiftget)).

The green **Code → Download ZIP** button on this page gives you the source code, not the app.

### Check your download

You can skip this. It is for anyone who wants to be sure their file is exactly the one GitHub built.

Every file has a fingerprint (also called a checksum or SHA-256): a long line of letters and numbers worked out from everything inside it. If even one byte of the file changes, the fingerprint changes too.

1. Open the **Start** menu, type `PowerShell` and open it.
2. Paste this line and press Enter (change the folder if you saved the file somewhere else):

   ```powershell
   (Get-FileHash "$HOME\Downloads\SwiftGet.zip").Hash.ToLower()
   ```

3. Compare the result with the `SwiftGet.zip` line on the [release page](../../releases/latest). If they are the same, your file is the real one. If they differ, delete the file and download it again from here. Make sure you compare with the release you downloaded.

### Add it to Chrome

The first time SwiftGet starts, a guide walks you through this and tells you when it worked. You do it once:

1. In Chrome, open `chrome://extensions`.
2. Switch on **Developer mode** (top right) and leave it on.
3. Click **Load unpacked** and choose the `extension` folder inside SwiftGet's folder. (The guide copies its address for you.)

The steps are also in SwiftGet under **Settings → Chrome**. When SwiftGet is updated, the extension updates itself too.

*Why not from the Chrome Web Store?* The store does not allow extensions that download YouTube videos.

If you also have IDM, turn off IDM's Chrome integration so the two don't both catch the same download.

### Videos

For video downloads, SwiftGet uses two free programs: **yt-dlp** and **FFmpeg**. Both are installed with it, in the `tools` folder next to SwiftGet.exe, with a note about who makes them, their licences and their source code. SwiftGet keeps yt-dlp up to date by itself.

## Your privacy, and reporting a problem

SwiftGet has no account, no tracking and no ads in the app. It sends nothing about you anywhere. Once a day it looks on GitHub for a newer SwiftGet and asks before installing it. You can switch that off in **Settings → General**.

It does keep a **log** on your PC (`%AppData%\SwiftGet\swiftget.log`, at most about 2 MB): which downloads started, finished or failed and why, and any crashes. Links in it keep only the site and the file's path; passwords, cookies and logins never go in. It stays on your PC.

If something goes wrong, open **Settings → General → Make a problem report**. It saves one small `.zip` on your Desktop with the log and a list of unfinished downloads. You decide whether to send it to anyone (for example, attach it to an [issue](../../issues)).

## Build it yourself

You need [Go](https://go.dev/dl/) (the version named in `go.mod`) on Windows.

```powershell
go build -tags desktop,production -ldflags "-w -s -H windowsgui" -o build\SwiftGet.exe .
powershell -ExecutionPolicy Bypass -File build-setup.ps1
```

The second line makes `build\SwiftGet-Setup.exe` and `build\SwiftGet.zip`. It puts yt-dlp and FFmpeg inside, and downloads them from their official pages if needed (about 115 MB).

The full test run (engine tests, window tests with Playwright, and a check of the real SwiftGet.exe):

```powershell
powershell -ExecutionPolicy Bypass -File test.ps1
```

`test.ps1` expects Go, gcc (for the race detector) and the Playwright browsers in `D:\Tools`. Change the first lines of the script if yours are elsewhere.

### Updates are signed

SwiftGet installs an update only if it is signed with the maker's secret key. The matching public key is `updateKey` in `main.go`. If you publish your own changed version, make your own key and put its public half in `main.go`:

```powershell
go run ./cmd/updatekey new -key C:\private\swiftget-update.key
go run ./cmd/updatekey sign -key C:\private\swiftget-update.key -version 0.9.2 -url https://github.com/<you>/swiftget/releases/download/v0.9.2/SwiftGet-Setup.exe -setup build\SwiftGet-Setup.exe
```

### How the code is laid out

| Folder | What it does |
|---|---|
| `engine/` | Downloads: many connections, pause/resume, retries, FTP, torrents and videos in the list |
| `bridge/` | What the window may ask for, plus the phone remote and Telegram bot |
| `frontend/dist/` | The window (plain HTML, CSS and JavaScript) |
| `extension/` | The Chrome extension |
| `catcher/` | The local door the extension talks to (127.0.0.1 only) |
| `grab/` | Reading and saving web pages, game parts, follow links, offline copies, Word/Excel/PDF writing |
| `video/` | yt-dlp and FFmpeg |
| `bt/` | Torrents (built on [anacrolix/torrent](https://github.com/anacrolix/torrent)) |
| `search/` | In-app search (YouTube, Internet Archive, qBittorrent search plugins) |
| `cmd/setup/` | The installer |
| `e2e/`, `internal/testpage/`, `cmd/uiharness/` | Tests and the pretend websites they use |

## Help make it better

Bug fixes and improvements are welcome, and so is building your own version on top of SwiftGet.

1. **Fork** this project (the button at the top right makes your own copy).
2. Make your change and try it. `test.ps1` runs the tests.
3. Open a **pull request** and say what you changed and why. I look at each one before it goes in.

Not a programmer? A clear [bug report](../../issues) helps just as much: say what you did, what happened and which Windows and browser you use.

## Please use it fairly

SwiftGet is a tool. Download only what you have the right to download. SwiftGet does not get around DRM (Netflix and similar) or paid "premium" limits, and you solve CAPTCHAs yourself.

## Licence

SwiftGet is free software under the [GNU General Public License v3](LICENSE). You may use, change and share it. If you share a changed version, you must share its source code under the same licence.

The libraries it includes keep their own licences: see [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt).
