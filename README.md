# SwiftGet

A fast, free and open-source download manager for Windows.

- **Fast:** up to 32 connections per file, and a finished connection helps the slowest part left.
- **Reliable:** pause and resume, automatic retries, picks up where it stopped after a crash or restart, and lets you paste a fresh link when an old one runs out.
- **Safe:** Windows Defender checks every finished file, and risky file types get a warning.
- **Videos:** paste a link from more than 1,000 sites (through [yt-dlp](https://github.com/yt-dlp/yt-dlp)). Choose the quality, subtitles or a piece of the video. Playlists, channels and live recording work too.
- **Torrents:** magnet links and .torrent files. Tick only the files you want, and watch a video while it downloads.
- **Grab a page:** save a web page's text, pictures, tables and files as Word, PDF, Markdown or Excel, or keep an offline copy of a whole site.
- **Chrome extension:** catches your downloads and puts a download button on videos.
- **Extras:** speed limits, a schedule, "shut down when done", batch lists (`photo[001-200].jpg`), groups, history, a phone remote over your home Wi-Fi and an optional Telegram bot.

## Download and install

1. Go to [Releases](../../releases) and download **SwiftGet-Setup.exe**.
2. Open it.

> **Windows might say "Windows protected your PC".** That's because SwiftGet isn't signed yet. Signing costs money I'm not spending until the app pays for itself. SwiftGet is open source: every line is here, and each download is built by GitHub itself from this code. The fingerprint (SHA-256) is listed with each release. Click **More info → Run anyway**.

### Videos

For video downloads, SwiftGet uses two free programs: **yt-dlp** and **FFmpeg**. Put `yt-dlp.exe` and `ffmpeg.exe` in a folder called `tools` next to SwiftGet.exe. SwiftGet keeps yt-dlp up to date by itself.

### Chrome extension

The Chrome Web Store does not allow extensions that download YouTube videos, so the extension is installed by hand:

1. Open Chrome and type `chrome://extensions` in the address bar.
2. Switch on **Developer mode** (top right).
3. Click **Load unpacked** and choose the `extension` folder inside SwiftGet's folder.

If you also have IDM, turn off IDM's Chrome integration so the two don't both catch the same download.

## Build it yourself

You need [Go](https://go.dev/dl/) (the version named in `go.mod`) on Windows.

```powershell
go build -tags desktop,production -ldflags "-w -s -H windowsgui" -o build\SwiftGet.exe .
```

The full test run (engine tests, window tests with Playwright, and a check of the real SwiftGet.exe):

```powershell
powershell -ExecutionPolicy Bypass -File test.ps1
```

`test.ps1` expects Go, gcc (for the race detector) and the Playwright browsers in `D:\Tools`. Change the first lines of the script if yours are elsewhere.

### How the code is laid out

| Folder | What it does |
|---|---|
| `engine/` | Downloads: many connections, pause/resume, retries, FTP, torrents and videos in the list |
| `bridge/` | What the window may ask for, plus the phone remote and Telegram bot |
| `frontend/dist/` | The window (plain HTML, CSS and JavaScript) |
| `extension/` | The Chrome extension |
| `catcher/` | The local door the extension talks to (127.0.0.1 only) |
| `grab/` | Grab a page, follow links, offline copies, Word/Excel/PDF writing |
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
