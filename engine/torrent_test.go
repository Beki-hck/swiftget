package engine

import "testing"

func TestMagnetOf(t *testing.T) {
	got := MagnetOf("7e752f3632b403129f397be0ef2790cd3d34fb03", "Tea Quest & Co")
	want := "magnet:?xt=urn:btih:7e752f3632b403129f397be0ef2790cd3d34fb03&dn=Tea+Quest+%26+Co"
	if got != want {
		t.Fatalf("MagnetOf = %q, want %q", got, want)
	}
}

func TestFileMap(t *testing.T) {
	tor := &Torrent{Files: []TFile{
		{Path: "a", Size: 800, Want: true, Done: 800},
		{Path: "b", Size: 800, Want: false},
		{Path: "c", Size: 1600, Want: true, Done: 400},
	}}
	m := fileMap(tor)
	count := map[byte]int{}
	for _, c := range m {
		count[c]++
	}
	// a = 40 squares done, b = 40 not wanted, c = 80 squares of which 20 done.
	if count[2] != 60 || count[0] != 100 || m[0] != 2 || m[39] != 2 || m[40] != 0 || m[80] != 2 || m[159] != 0 {
		t.Fatalf("map %v (counts %v)", m, count)
	}
}
