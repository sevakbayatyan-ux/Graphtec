package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net/http/httptest"
	"testing"

	"graphteccutter/internal/geom"
	"graphteccutter/internal/plan"
)

func rectXML(w, h float64) []byte {
	return []byte(fmt.Sprintf(`<cut-list units="inches" width="%f" height="%f"><cut-path layer="Cut"><point x="0" y="0"/><point x="0" y="%f"/><point x="%f" y="%f"/><point x="%f" y="0"/><point x="0" y="0"/></cut-path></cut-list>`, w, h, h, w, h, w))
}

// open a w × h box (as it stands on the board)
func openBox(t *testing.T, a *App, name string, w, h float64) *Job {
	t.Helper()
	j, err := a.open(name, rectXML(w, h))
	if err != nil {
		t.Fatal(err)
	}
	j.Opt.Rotate, j.Opt.Ref = 0, nil
	a.rebuild(j)
	return j
}

func boxes(j *Job, kind string) []geom.Rect {
	m := map[[2]int]*geom.Rect{}
	var out []geom.Rect
	for _, it := range j.Plan.Items {
		if it.Kind != kind {
			continue
		}
		b := geom.Poly{Pts: it.Pts}.Bounds()
		if kind != "cut" {
			out = append(out, b)
			continue
		}
		k := [2]int{it.Part, it.Copy}
		if m[k] == nil {
			r := geom.EmptyRect()
			m[k] = &r
		}
		m[k].AddRect(b)
	}
	for _, r := range m {
		out = append(out, *r)
	}
	return out
}

// every pair at least gap apart, everything on the media
func check(t *testing.T, bs []geom.Rect, gap, media float64) {
	t.Helper()
	for i, a := range bs {
		if a.Max.X > 1e-6 || a.Min.X < -media-1e-6 || a.Min.Y < -1e-6 {
			t.Fatalf("off the media: %+v", a)
		}
		for _, b := range bs[i+1:] {
			dx := math.Max(a.Min.X-b.Max.X, b.Min.X-a.Max.X)
			dy := math.Max(a.Min.Y-b.Max.Y, b.Min.Y-a.Max.Y)
			if math.Max(dx, dy) < gap-1e-6 {
				t.Fatalf("closer than %.3f: %+v %+v", gap, a, b)
			}
		}
	}
}

func setOpt(t *testing.T, a *App, f func(o *plan.Options)) {
	t.Helper()
	o := a.job(a.cur).Opt
	f(&o)
	b, _ := json.Marshal(map[string]any{"options": o})
	w := httptest.NewRecorder()
	a.hOptions(w, httptest.NewRequest("POST", "/", bytes.NewReader(b)))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
}

func newApp(t *testing.T) *App {
	a := New(t.TempDir())
	a.settings.Media = Media{W: 24, L: 200}
	a.settings.Defaults.GapH, a.settings.Defaults.GapV = 0.5, 0.5
	return a
}

func TestCombineTickets(t *testing.T) {
	a := newApp(t)
	e := openBox(t, a, "E1 Elegance.xml", 10.33, 0.62)
	d := openBox(t, a, "E2 Desire.xml", 17.3, 6.58)
	l := openBox(t, a, "E3 logo.xml", 7.63, 6.29)
	c, err := a.combine([]int{e.ID, d.ID, l.ID})
	if err != nil {
		t.Fatal(err)
	}
	if h := c.Plan.Bounds.H(); math.Abs(h-13.37) > 0.01 {
		t.Fatalf("feed length %.3f, want 13.37", h)
	}
	check(t, boxes(c, "cut"), 0.5, 24)
	if len(c.Doc.Parts) != 3 || a.cur != c.ID || len(a.jobs) != 4 {
		t.Fatal("jobs", c.Doc.Parts, a.cur, len(a.jobs))
	}
	// a border goes around each job, the gap stays between the borders
	setOpt(t, a, func(o *plan.Options) { o.Weed.Border = true; o.Weed.Lines = "both" })
	bs := boxes(c, "border")
	if len(bs) != 3 {
		t.Fatal("borders", len(bs))
	}
	check(t, bs, 0.5, 24)
	for _, it := range c.Plan.Items { // weed lines stay in their own job's border
		if it.Kind != "line" {
			continue
		}
		in := false
		for _, b := range bs {
			in = in || b.Grow(1e-6).Contains(geom.Poly{Pts: it.Pts}.Bounds())
		}
		if !in {
			t.Fatalf("weed line outside every border: %v", it.Pts)
		}
	}
	setOpt(t, a, func(o *plan.Options) { o.Weed.Border = false; o.Weed.Lines = "" })
	// quantity on one of the jobs: the combined job follows
	a.cur = e.ID
	setOpt(t, a, func(o *plan.Options) { o.Rows, o.Cols = 2, 2 })
	if n := len(boxes(c, "cut")); n != 6 {
		t.Fatal("pieces after quantity", n)
	}
	check(t, boxes(c, "cut"), 0.5, 24)
	// closing a job takes it out
	a.dropMemberTest(l.ID)
	if n := len(boxes(a.job(c.ID), "cut")); n != 5 {
		t.Fatal("pieces after closing one", n)
	}
}

func (a *App) dropMemberTest(id int) {
	for i, j := range a.jobs {
		if j.ID == id {
			a.jobs = append(a.jobs[:i], a.jobs[i+1:]...)
			break
		}
	}
	a.dropMember(id)
}

// moved by hand: kept until the gaps change; undo goes back
func TestCombineByHand(t *testing.T) {
	a := newApp(t)
	x := openBox(t, a, "a.xml", 5, 4)
	y := openBox(t, a, "b.xml", 6, 3)
	c, err := a.combine([]int{x.ID, y.ID})
	if err != nil {
		t.Fatal(err)
	}
	h0 := c.Plan.Bounds
	if _, _, err := a.applyEdit(c, editBody{Op: "move", IDs: []int{0}, DX: 0, DY: 7}); err != nil {
		t.Fatal(err)
	}
	h1 := c.Plan.Bounds.H()
	setOpt(t, a, func(o *plan.Options) { o.Weed.Border = true })
	setOpt(t, a, func(o *plan.Options) { o.Weed.Border = false })
	if math.Abs(c.Plan.Bounds.H()-h1) > 1e-6 {
		t.Fatal("hand-made arrangement lost")
	}
	a.cur = x.ID
	setOpt(t, a, func(o *plan.Options) { o.Cols = 2 })
	if !c.Comb.Stale || len(boxes(c, "cut")) != 2 {
		t.Fatal("changed under the operator's hands")
	}
	a.cur = c.ID
	if _, _, err := a.applyEdit(c, editBody{Op: "undo"}); err != nil {
		t.Fatal(err)
	}
	if c.Comb.Stale || len(boxes(c, "cut")) != 3 {
		t.Fatal("undo did not go back to the automatic layout")
	}
	a.cur = x.ID
	setOpt(t, a, func(o *plan.Options) { o.Cols = 1 })
	if c.Plan.Bounds != h0 {
		t.Fatal("not back to the start", c.Plan.Bounds, h0)
	}
	// moved, then new gaps: laid out again with them
	a.cur = c.ID
	a.applyEdit(c, editBody{Op: "move", IDs: []int{0}, DX: 0, DY: 7})
	setOpt(t, a, func(o *plan.Options) { o.GapH, o.GapV = 1, 1 })
	check(t, boxes(c, "cut"), 1, 24)
	// a whole job duplicated is a piece of its own
	a.applyEdit(c, editBody{Op: "duplicate", IDs: []int{0}})
	if len(c.Doc.Parts) != 3 || len(boxes(c, "cut")) != 3 {
		t.Fatal("duplicate", c.Doc.Parts)
	}
}

func TestCombineErrors(t *testing.T) {
	a := newApp(t)
	x := openBox(t, a, "a.xml", 5, 4)
	y := openBox(t, a, "big.xml", 30, 26)
	if _, err := a.combine([]int{x.ID}); err == nil {
		t.Fatal("one job combined")
	}
	if _, err := a.combine([]int{x.ID, y.ID}); err == nil || len(a.jobs) != 2 {
		t.Fatal("too wide accepted")
	}
}

func TestNestRandom(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for n := 2; n < 60; n += 7 {
		var ps []plan.Size
		area := 0.0
		for i := 0; i < n; i++ {
			s := plan.Size{W: 0.5 + r.Float64()*12, H: 0.5 + r.Float64()*20}
			ps = append(ps, s)
			area += s.W * s.H
		}
		sp, l, _, ok := plan.Nest(ps, 24, 0.5, 0.25)
		if !ok {
			t.Fatal("no fit")
		}
		var bs []geom.Rect
		for i, s := range sp {
			w, h := ps[i].W, ps[i].H
			if s.Turn {
				w, h = h, w
			}
			bs = append(bs, geom.Rect{Min: geom.Pt{X: -s.X - w, Y: s.Y}, Max: geom.Pt{X: -s.X, Y: s.Y + h}})
			if s.Y+h > l+1e-6 {
				t.Fatal("length wrong")
			}
		}
		check(t, bs, 0.25, 24)
		t.Logf("%d pieces: %.1f in, %.0f%% used", n, l, 100*area/(24*l))
	}
}
