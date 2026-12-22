package bridge

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"swiftget/engine"
)

func TestProblemReport(t *testing.T) {
	a, m := newTestApp(t)
	desk := t.TempDir()
	oldDir, oldShow := ReportDir, ShowReportFile
	shown := ""
	ReportDir = func() string { return desk }
	ShowReportFile = func(p string) error { shown = p; return nil }
	t.Cleanup(func() { ReportDir, ShowReportFile = oldDir, oldShow })

	// A log with a secret link in it, and a crash report.
	data := m.DataDir()
	_ = os.WriteFile(filepath.Join(data, "swiftget.log"), []byte("2026/12/21 10:00:00 FAILED #1 from https://host.example/f.zip?key=TOPSECRET: 403\n"), 0o644)
	_ = os.WriteFile(filepath.Join(data, "crash.log"), []byte("panic: tea spilled\n"), 0o644)
	// Things that must never go in.
	_ = os.WriteFile(filepath.Join(data, "logins.json"), []byte(`{"pass":"LOGINPW"}`), 0o644)
	_ = os.WriteFile(filepath.Join(data, "telegram.json"), []byte(`{"key":"TGKEY"}`), 0o644)
	id, err := m.AddWith(engine.AddOptions{URL: "http://127.0.0.1:1/waiting.zip?sig=LINKSECRET", Cookie: "session=COOKIESECRET"})
	if err != nil {
		t.Fatal(err)
	}

	p, err := a.MakeReport()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(p) != desk || !strings.HasPrefix(filepath.Base(p), "SwiftGet problem report ") || shown != p {
		t.Fatalf("report at %q, shown %q", p, shown)
	}
	z, err := zip.OpenReader(p)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	all := ""
	names := map[string]bool{}
	for _, f := range z.File {
		names[f.Name] = true
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		r.Close()
		all += "\n== " + f.Name + "\n" + string(b)
	}
	for _, n := range []string{"About this report.txt", "swiftget.log", "crash.log"} {
		if !names[n] {
			t.Errorf("the report has no %s", n)
		}
	}
	for _, want := range []string{"SwiftGet: " + Version, "Windows: ", "#" + id, "waiting.zip", "https://host.example/f.zip", "tea spilled"} {
		if !strings.Contains(all, want) {
			t.Errorf("the report has no %q", want)
		}
	}
	for _, secret := range []string{"TOPSECRET", "LINKSECRET", "COOKIESECRET", "LOGINPW", "TGKEY", "sig=", "key="} {
		if strings.Contains(all, secret) {
			t.Errorf("the report has %q in it:\n%s", secret, all)
		}
	}
}
