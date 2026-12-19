package importer

import (
	"os"
	"testing"
)

func load(t *testing.T, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOnyx(t *testing.T) {
	d, err := Open("onyx.xml", load(t, "../../testdata/onyx.xml"))
	if err != nil {
		t.Fatal(err)
	}
	b := d.Bounds()
	t.Logf("paths=%d marks=%d layers=%+v bounds=%.3f,%.3f-%.3f,%.3f page=%v", len(d.Paths), len(d.Marks), d.Layers, b.Min.X, b.Min.Y, b.Max.X, b.Max.Y, d.Page)
	if len(d.Paths) != 18 || len(d.Marks) != 4 {
		t.Fatalf("want 18 paths 4 marks")
	}
	closed := 0
	for _, p := range d.Paths {
		if p.Closed {
			closed++
		}
	}
	t.Logf("closed=%d", closed)
}

func TestAI(t *testing.T) {
	d, err := Open("12x50.ai", load(t, "../../testdata/12x50.ai"))
	if err != nil {
		t.Fatal(err)
	}
	b := d.Bounds()
	t.Logf("paths=%d marks=%d layers=%+v bounds=%.3f,%.3f-%.3f,%.3f page=%v info=%v warn=%v", len(d.Paths), len(d.Marks), d.Layers, b.Min.X, b.Min.Y, b.Max.X, b.Max.Y, d.Page, d.Info, d.Warnings)
	for _, m := range d.Marks {
		t.Logf("mark %.3f,%.3f box %.3fx%.3f", m.At.X, m.At.Y, m.Box.W(), m.Box.H())
	}
}
