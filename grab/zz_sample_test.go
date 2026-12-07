package grab

import (
	"context"
	"fmt"
	"os"
	"testing"
)

// TestZZSample writes a full sample to $SAMPLE_OUT (only when set), so a
// person, Word and Excel can look at real output. test.ps1 uses it.
func TestZZSample(t *testing.T) {
	out := os.Getenv("SAMPLE_OUT")
	if out == "" {
		t.Skip("set SAMPLE_OUT to a folder to write a sample")
	}
	srv := site(t)
	p, err := Fetch(context.Background(), nil, srv.URL+"/article")
	if err != nil {
		t.Fatal(err)
	}
	formats := []string{"docx", "md"}
	if Browser() != "" {
		formats = append(formats, "pdf")
	}
	r := Save(context.Background(), nil, p, Choice{Folder: out, Text: true, Formats: formats, Tables: []int{0}, TableFormats: []string{"xlsx", "csv"}},
		func(Item, string) error { return nil })
	if len(r.Problems) > 0 {
		t.Fatal(r.Problems)
	}
	fmt.Println("sample written:", len(r.Saved), "files")
}
