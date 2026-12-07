package grab

import (
	"strings"
	"testing"
)

func TestPartNames(t *testing.T) {
	cases := []struct {
		name, base string
		n          int
	}{
		{"Phantom_Blade_Zero_--_fitgirl-repacks.site_--_.part01.rar", "Phantom_Blade_Zero_--_fitgirl-repacks.site", 1},
		{"game.part57.rar", "game", 57},
		{"game.r00", "game", 0},
		{"game.7z.003", "game", 3},
		{"setup-fitgirl-02.bin", "setup-fitgirl", 2},
	}
	for _, c := range cases {
		base, n, ok := partOf(c.name)
		if !ok || base != c.base || n != c.n {
			t.Errorf("%s: %q %d %v", c.name, base, n, ok)
		}
	}
	for _, no := range []string{"readme.txt", "setup.exe", "fg-optional-bonus.bin", "photo.jpg"} {
		if _, _, ok := partOf(no); ok {
			t.Errorf("%s was taken for a part", no)
		}
	}
	if got := SetName("Phantom_Blade_Zero_--_fitgirl-repacks.site_--_"); got != "Phantom Blade Zero" {
		t.Errorf("set name %q", got)
	}
	if !IsFileHost("https://datanodes.to/abc/x.rar") || !IsFileHost("https://www.mediafire.com/file/x") || IsFileHost("https://example.com/x.rar") {
		t.Error("file hosts are not told apart")
	}
}

// A FitGirl-style list: parts on two hosts, in mixed order, plus extras.
// Each host's parts become one set, in part order; FuckingFast's names come
// from after the #.
func TestPartsAreGroupedIntoSets(t *testing.T) {
	var b strings.Builder
	b.WriteString("<html><body><main><h1>Links</h1>")
	for _, n := range []string{"03", "01", "02"} {
		b.WriteString(`<p><a href="https://datanodes.to/id` + n + `/Tea_Quest_--_fitgirl-repacks.site_--_.part` + n + `.rar">part</a></p>`)
	}
	for _, n := range []string{"01", "02"} {
		b.WriteString(`<p><a href="https://fuckingfast.co/ff` + n + `#Tea_Quest_--_fitgirl-repacks.site_--_.part` + n + `.rar">ff</a></p>`)
	}
	b.WriteString(`<p><a href="https://datanodes.to/x1/fg-selective-english.bin">en</a> <a href="https://datanodes.to/x2/fg-optional-bonus.bin">bonus</a>`)
	b.WriteString(`<a href="https://example.com/other.part01.rar">lonely part</a></p></main></body></html>`)
	p, err := Parse("https://paste.example/?abc", strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Sets) != 2 {
		t.Fatalf("sets: %+v", p.Sets)
	}
	dn, ff := p.Sets[0], p.Sets[1]
	if dn.Name != "Tea Quest" || dn.Host != "datanodes.to" || !dn.HostPage || len(dn.Items) != 5 {
		t.Fatalf("datanodes set %+v", dn)
	}
	var names []string
	for _, i := range dn.Items {
		names = append(names, p.Items[i].Name)
	}
	want := "Tea_Quest_--_fitgirl-repacks.site_--_.part01.rar Tea_Quest_--_fitgirl-repacks.site_--_.part02.rar Tea_Quest_--_fitgirl-repacks.site_--_.part03.rar fg-selective-english.bin fg-optional-bonus.bin"
	if strings.Join(names, " ") != want {
		t.Fatalf("order: %v", names)
	}
	if ff.Host != "fuckingfast.co" || len(ff.Items) != 2 || p.Items[ff.Items[0]].Name != "Tea_Quest_--_fitgirl-repacks.site_--_.part01.rar" ||
		!strings.Contains(p.Items[ff.Items[0]].URL, "#Tea_Quest") {
		t.Fatalf("fuckingfast set %+v / %+v", ff, p.Items[ff.Items[0]])
	}
	for _, it := range p.Items {
		if strings.Contains(it.URL, "example.com/other") && (it.Set != "" || it.HostPage) {
			t.Fatalf("a lonely part on a normal site was put in a set: %+v", it)
		}
	}
}

// A PrivateBin paste only shows its links after its script ran: a plain
// read must be followed by the hidden browser.
func TestLockedPasteIsSpotted(t *testing.T) {
	if !lockedPaste("https://paste.fitgirl-repacks.site/?2a8#key", []byte(`<script>var privatebin = {}</script>`)) {
		t.Fatal("PrivateBin page not spotted")
	}
	if lockedPaste("https://example.com/page", []byte(`<p>hello</p>`)) {
		t.Fatal("a normal page was taken for a locked paste")
	}
}

func TestSamePartsOnOtherHostsAreBackups(t *testing.T) {
	var b strings.Builder
	b.WriteString("<html><body><main><h1>Links</h1>")
	for _, n := range []string{"01", "02"} {
		b.WriteString(`<p><a href="https://datanodes.to/id` + n + `/Tea_Quest.part` + n + `.rar">dn</a></p>`)
		b.WriteString(`<p><a href="https://fuckingfast.co/ff` + n + `#Tea_Quest.part` + n + `.rar">ff</a></p>`)
	}
	b.WriteString(`<p><a href="https://datanodes.to/z/Other_Game.part01.rar">x</a><a href="https://datanodes.to/z2/Other_Game.part02.rar">y</a></p>`)
	b.WriteString("</main></body></html>")
	p, err := Parse("https://paste.example/?abc", strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	var dn, other *Set
	for i := range p.Sets {
		if p.Sets[i].Name == "Tea Quest" && p.Sets[i].Host == "datanodes.to" {
			dn = &p.Sets[i]
		}
		if p.Sets[i].Name == "Other Game" {
			other = &p.Sets[i]
		}
	}
	if dn == nil || other == nil || strings.Join(dn.Backups, ",") != "fuckingfast.co" || len(other.Backups) != 0 {
		t.Fatalf("%+v", p.Sets)
	}
	m := p.MirrorsOf(dn.Items[1])
	if len(m) != 1 || m[0] != "https://fuckingfast.co/ff02#Tea_Quest.part02.rar" {
		t.Fatalf("mirrors %v", m)
	}
}
