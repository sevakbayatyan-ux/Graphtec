package app

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

const sq = `<cut-list units="inches" width="4" height="4"><cut-path layer="Cut"><point x="1" y="1"/><point x="1" y="3"/><point x="3" y="3"/><point x="3" y="1"/><point x="1" y="1"/></cut-path></cut-list>`

// New files start from the defaults in Settings, not from the last job.
func TestDefaultsForNewFiles(t *testing.T) {
	dir := t.TempDir()
	// a 1.6.2 settings file where the last job's border and shift had stuck
	old := `{"addr":"127.0.0.1:1","defaults":{"weed":{"border":true,"borderMargin":0.7,"lineSpacing":6},"offX":3,"position":"center","gapH":0.984,"gapV":0.984,"scaleX":1,"scaleY":1,"rows":1,"cols":1,"layers":{"Cut":true}}}`
	os.WriteFile(filepath.Join(dir, "graphteccutter.json"), []byte(old), 0o644)
	a := New(dir)
	if d := a.settings.Defaults; d.Weed.Border || d.OffX != 0 || d.Position != "" || !d.Layers["Cut"] {
		t.Fatalf("old leftovers kept: %+v", d)
	}
	post := func(h func(*App) (int, string)) {
		if c, b := h(a); c != 200 {
			t.Fatal(c, b)
		}
	}
	s := a.settings
	s.Defaults.GapH, s.Defaults.GapV, s.Defaults.Weed.Border, s.Defaults.Weed.BorderMargin = 0.5, 0.4, true, 0.3
	post(func(a *App) (int, string) {
		b, _ := json.Marshal(s)
		w := httptest.NewRecorder()
		a.hSettings(w, httptest.NewRequest("POST", "/", bytes.NewReader(b)))
		return w.Code, w.Body.String()
	})
	j, err := a.open("a.xml", []byte(sq))
	if err != nil {
		t.Fatal(err)
	}
	// change this job only
	o := j.Opt
	o.Weed.Border, o.GapH, o.OffX, o.Position = false, 2, 5, "left"
	post(func(a *App) (int, string) {
		b, _ := json.Marshal(map[string]any{"options": o})
		w := httptest.NewRecorder()
		a.hOptions(w, httptest.NewRequest("POST", "/", bytes.NewReader(b)))
		return w.Code, w.Body.String()
	})
	// restart, open the next file
	b := New(dir)
	k, err := b.open("b.xml", []byte(sq))
	if err != nil {
		t.Fatal(err)
	}
	if k.Opt.GapH != 0.5 || k.Opt.GapV != 0.4 || !k.Opt.Weed.Border || k.Opt.Weed.BorderMargin != 0.3 || k.Opt.OffX != 0 || k.Opt.Position != "" {
		t.Fatalf("defaults not used: %+v", k.Opt)
	}
}
