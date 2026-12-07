package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupRestore(t *testing.T) {
	a, m := newTestApp(t)
	a.Add("http://127.0.0.1:1/one.bin\nhttp://127.0.0.1:1/two.bin")
	s := m.Settings()
	s.TVShows, s.Unzip = true, true
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "backup.json")
	msg, err := a.BackupTo(file)
	if err != nil || !strings.Contains(msg, "2 downloads") {
		t.Fatalf("%q %v", msg, err)
	}
	b, m2 := newTestApp(t)
	msg, err = b.RestoreFrom(file)
	if err != nil || !strings.Contains(msg, "2 downloads") {
		t.Fatalf("%q %v", msg, err)
	}
	if st := m2.Settings(); !st.TVShows || !st.Unzip || len(m2.Snapshot().Downloads) != 2 {
		t.Fatalf("not restored: %+v", st)
	}
	bad := filepath.Join(t.TempDir(), "other.json")
	os.WriteFile(bad, []byte(`{"hello":1}`), 0o644)
	if _, err := b.RestoreFrom(bad); err == nil || !strings.Contains(err.Error(), "not a SwiftGet backup") {
		t.Fatalf("%v", err)
	}
}
