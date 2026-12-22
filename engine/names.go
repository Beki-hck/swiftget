package engine

import (
	"fmt"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// fileNameFrom picks a file name: first from the server's Content-Disposition
// header, then from the address, then from the content type.
var looseName = regexp.MustCompile(`(?i)\bfilename\s*=\s*(?:"([^"]*)"|([^;]+))`)

func fileNameFrom(contentDisposition, finalURL, contentType string) string {
	name := ""
	if contentDisposition != "" {
		if _, params, err := mime.ParseMediaType(contentDisposition); err == nil {
			name = params["filename"] // ParseMediaType already decodes filename*=UTF-8''...
		} else if m := looseName.FindStringSubmatch(contentDisposition); m != nil {
			name = strings.TrimSpace(m[1] + m[2]) // filename=sales guide.pdf (no quotes, or odd letters)
		}
	}
	if name == "" {
		if u, err := url.Parse(finalURL); err == nil {
			p := u.Path
			if un, err := url.PathUnescape(p); err == nil {
				p = un
			}
			base := path.Base(p)
			if base != "/" && base != "." {
				name = base
			}
		}
	}
	name = cleanFileName(name)
	if name == "" {
		name = "download"
	}
	if filepath.Ext(name) == "" {
		if ext := extFor(contentType); ext != "" {
			name += ext
		}
	}
	return name
}

var commonExt = map[string]string{
	"text/html": ".html", "text/plain": ".txt", "application/pdf": ".pdf",
	"application/zip": ".zip", "application/json": ".json", "image/jpeg": ".jpg",
	"image/png": ".png", "image/gif": ".gif", "image/webp": ".webp", "video/mp4": ".mp4",
	"video/webm": ".webm", "audio/mpeg": ".mp3", "audio/mp4": ".m4a",
	"application/x-msdownload": ".exe", "application/x-msi": ".msi",
	"application/vnd.microsoft.portable-executable": ".exe",
}

func extFor(contentType string) string {
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	return commonExt[mt]
}

var reservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// cleanFileName makes a name safe for Windows: no forbidden characters, no
// trailing dots or spaces, no reserved device names, not too long.
func cleanFileName(name string) string {
	if !utf8.ValidString(name) {
		name = strings.ToValidUTF8(name, "_")
	}
	var b strings.Builder
	for _, r := range name {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteRune('_')
		} else {
			b.WriteRune(r)
		}
	}
	name = strings.TrimSpace(b.String())
	name = strings.TrimRight(name, ". ")
	name = strings.TrimLeft(name, " ")
	stem := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	if reservedNames[stem] {
		name = "_" + name
	}
	// Keep the whole path well under Windows' old 260-character limit.
	if len(name) > 150 {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		cut := name[:150-len(ext)]
		for !utf8.ValidString(cut) {
			cut = cut[:len(cut)-1]
		}
		name = cut + ext
	}
	return name
}

// uniqueName returns name, or "name (1).ext", "name (2).ext" ... so that it
// does not clash with a file on disk or with a name in taken.
func uniqueName(dir, name string, taken map[string]bool) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 0; ; i++ {
		cand := name
		if i > 0 {
			cand = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		full := filepath.Join(dir, cand)
		if taken[strings.ToLower(full)] {
			continue
		}
		if exists(full) || exists(full+partSuffix) {
			continue
		}
		return cand
	}
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Category is the sub-folder a file type goes into.
func Category(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".mkv", ".webm", ".avi", ".mov", ".wmv", ".flv", ".m4v", ".mpg", ".mpeg", ".3gp", ".ts":
		return "Videos"
	case ".mp3", ".m4a", ".aac", ".flac", ".wav", ".ogg", ".opus", ".wma":
		return "Music"
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".svg", ".tif", ".tiff", ".heic", ".avif":
		return "Pictures"
	case ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".txt", ".csv", ".epub", ".odt", ".rtf", ".md":
		return "Documents"
	case ".exe", ".msi", ".msix", ".appx", ".bat", ".cmd", ".apk":
		return "Programs"
	case ".zip", ".rar", ".7z", ".tar", ".gz", ".bz2", ".xz", ".iso", ".img":
		return "Compressed"
	}
	return "Other"
}

// isCategory reports whether s is one of the names Category returns.
func isCategory(s string) bool {
	for _, c := range Categories {
		if c == s {
			return true
		}
	}
	return false
}

// Categories are all the types of file, in the order the window lists them.
var Categories = []string{"Videos", "Music", "Pictures", "Documents", "Programs", "Compressed", "Other", "Torrents"}

// isRisky reports file types that can run code when opened.
func isRisky(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".exe", ".msi", ".msix", ".appx", ".bat", ".cmd", ".com", ".scr", ".pif", ".vbs", ".vbe",
		".js", ".jse", ".wsf", ".wsh", ".ps1", ".hta", ".lnk", ".jar", ".reg", ".cpl",
		".docm", ".xlsm", ".pptm", ".dotm", ".xltm":
		return true
	}
	return false
}
