# SwiftGet

A fast, free and open-source download manager for Windows.

- **Fast:** up to 32 connections per file, and a finished connection helps the slowest part left.
- **Reliable:** pause and resume, automatic retries, picks up where it stopped after a crash or restart, and lets you paste a fresh link when an old one runs out.
- **Safe:** Windows Defender checks every finished file, and risky file types get a warning.
- **Videos:** paste a link from more than 1,000 sites (through [yt-dlp](https://github.com/yt-dlp/yt-dlp)). Choose the quality, subtitles or a piece of the video. Playlists, channels and live recording work too.
- **Torrents:** magnet links and .torrent files. Tick only the files you want, and watch a video while it downloads.
- **Games in many parts:** paste the page that lists the parts and choose "Download all game parts". SwiftGet gets every part without you clicking each one.
- **Save a page:** save a web page's text, pictures, tables and files as Word, PDF, Markdown or Excel, or keep an offline copy of a whole site.
- **Chrome extension:** catches your downloads and puts a download button on videos.
- **Extras:** speed limits, a schedule, "shut down when done", batch lists (`photo[001-200].jpg`), groups, history, a phone remote over your home Wi-Fi and an optional Telegram bot.

## Download and install

### [⬇ Download SwiftGet.zip](../../releases/latest/download/SwiftGet.zip)

For Windows 10 and 11 (64-bit). Everything it needs is inside.

1. Open **SwiftGet.zip** and double-click **SwiftGet-Setup.exe**.
2. Click **Install**, then **Start SwiftGet**.

> **Windows might say "Windows protected your PC".** Click **More info → Run anyway**. Windows says this because SwiftGet isn't signed yet: signing costs money I'm not spending until the app pays for itself. SwiftGet is open source, so every line is here, and each download is built by GitHub itself from this code. Its fingerprint (SHA-256) is listed with each [release](../../releases).

The green **Code → Download ZIP** button on this page gives you the source code, not the app.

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
go run ./cmd/updatekey sign -key C:\private\swiftget-update.key -version 0.9.1 -url https://github.com/<you>/swiftget/releases/download/v0.9.1/SwiftGet-Setup.exe -setup build\SwiftGet-Setup.exe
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

## Please use it fairly

SwiftGet is a tool. Download only what you have the right to download. SwiftGet does not get around DRM (Netflix and similar) or paid "premium" limits, and you solve CAPTCHAs yourself.

## Licence

SwiftGet is free software under the [GNU General Public License v3](LICENSE). You may use, change and share it. If you share a changed version, you must share its source code under the same licence.

The libraries it includes keep their own licences: see [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt).
