// netcheck downloads a real file from the internet with the SwiftGet engine
// and checks it against the fingerprint the website publishes. It uses the
// official Go download page, which lists a SHA-256 for every file.
//
//	netcheck -out <folder>
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"swiftget/engine"
)

func main() {
	out := flag.String("out", "", "folder for the test download (deleted afterwards)")
	conns := flag.Int("conns", 16, "connections")
	limit := flag.Int("seconds", 0, "only measure the speed for this many seconds, then stop")
	urlFlag := flag.String("url", "", "download this link instead (no fingerprint check)")
	flag.Parse()
	if *urlFlag != "" || *limit > 0 {
		measure(*out, *urlFlag, *conns, *limit)
		return
	}
	if *out == "" {
		fmt.Println("give -out")
		os.Exit(2)
	}

	var rel []struct {
		Version string `json:"version"`
		Files   []struct {
			Filename string `json:"filename"`
			OS       string `json:"os"`
			Arch     string `json:"arch"`
			Kind     string `json:"kind"`
			SHA256   string `json:"sha256"`
			Size     int64  `json:"size"`
		} `json:"files"`
	}
	resp, err := http.Get("https://go.dev/dl/?mode=json")
	if err != nil {
		fail("could not read go.dev: %v", err)
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil || len(rel) == 0 {
		fail("bad answer from go.dev: %v", err)
	}
	resp.Body.Close()
	var url, want string
	var size int64
	for _, f := range rel[0].Files {
		if f.OS == "windows" && f.Arch == "amd64" && f.Kind == "archive" {
			url, want, size = "https://go.dev/dl/"+f.Filename, f.SHA256, f.Size
		}
	}
	if url == "" {
		fail("no file found on go.dev")
	}

	m, err := engine.New(engine.Options{DataDir: filepath.Join(*out, "data")})
	if err != nil {
		fail("%v", err)
	}
	defer m.Close()
	if _, err := m.SetSettings(engine.Settings{DownloadDir: filepath.Join(*out, "dl"), Connections: *conns, MaxActive: 1, ScanFiles: true}); err != nil {
		fail("%v", err)
	}
	fmt.Printf("Downloading %s (%.0f MB) with %d connections...\n", url, float64(size)/1048576, *conns)
	start := time.Now()
	id, err := m.Add(url)
	if err != nil {
		fail("%v", err)
	}
	d, ok := m.Wait(id, 20*time.Minute)
	secs := time.Since(start).Seconds()
	if !ok || d.Status != engine.StatusDone {
		fail("did not finish: %s %s", d.Status, d.Error)
	}
	fmt.Printf("Finished in %.1f s (%.1f MB/s), %d parts, %d reconnects, scan: %s\n",
		secs, float64(d.Size)/1048576/secs, len(d.Segments), d.Retries, d.Scan)
	if d.SHA256 != want {
		fail("FINGERPRINT WRONG: got %s, go.dev says %s", d.SHA256, want)
	}
	fmt.Println("Fingerprint matches go.dev: the file is exactly right.")
	m.Close()
	_ = os.RemoveAll(filepath.Join(*out, "dl"))
}

// measure downloads for a while and prints the speed every 2 seconds.
func measure(out, url string, conns, limit int) {
	if url == "" {
		url = "https://go.dev/dl/go1.27.4.windows-amd64.zip"
	}
	if limit <= 0 {
		limit = 30
	}
	_ = os.RemoveAll(out)
	m, err := engine.New(engine.Options{DataDir: filepath.Join(out, "data")})
	if err != nil {
		fail("%v", err)
	}
	if _, err := m.SetSettings(engine.Settings{DownloadDir: filepath.Join(out, "dl"), Connections: conns, MaxActive: 1}); err != nil {
		fail("%v", err)
	}
	id, _ := m.Add(url)
	start := time.Now()
	var last int64
	for i := 0; i < limit/2; i++ {
		time.Sleep(2 * time.Second)
		d, _ := m.Get(id)
		now := d.Downloaded()
		s := m.Snapshot()
		active := 0
		if len(s.Downloads) > 0 {
			active = len(s.Downloads[0].Workers)
		}
		fmt.Printf("%4.0fs  %6.2f MB/s now  %6.2f MB/s average  %d parts  %d connections working  %d reconnects  %s\n",
			time.Since(start).Seconds(), float64(now-last)/2/1048576, float64(now)/time.Since(start).Seconds()/1048576,
			len(d.Segments), active, d.Retries, d.Status)
		last = now
		if d.Status == engine.StatusDone || d.Status == engine.StatusError {
			fmt.Println(d.Error)
			break
		}
	}
	m.Close()
	_ = os.RemoveAll(out)
}

func fail(f string, a ...any) {
	fmt.Printf("FAILED: "+f+"\n", a...)
	os.Exit(1)
}
