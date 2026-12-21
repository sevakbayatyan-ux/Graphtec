package plan

import (
	"math"
	"os"
	"testing"

	"graphteccutter/internal/geom"
	"graphteccutter/internal/importer"
)

// TestRegFrame checks the reg-mark placement against CM3 (capture 3.pcapng):
// the "B" ring of BAREV (drawing x 10.1578–11.2734, y 3.8204–5.6184) was cut
// at cutter X 2.8361–4.6342, Y 39.7423–40.8579 in, marks 10.031 × 50.031 in.
func TestRegFrame(t *testing.T) {
	b, err := os.ReadFile("../../testdata/12x50.ai")
	if err != nil {
		t.Skip(err)
	}
	d, err := importer.Open("12x50.ai", b)
	if err != nil {
		t.Fatal(err)
	}
	o := Defaults()
	o.UseMarks = true
	p := Build(d, o)
	if p.RegJob == nil {
		t.Fatal("no reg job")
	}
	if math.Abs(p.RegJob.DistX*1016-10192) > 1 || math.Abs(p.RegJob.DistY*1016-50832) > 1 {
		t.Fatalf("mark distances %.1f, %.1f steps; CM3 sent 10192, 50832", p.RegJob.DistX*1016, p.RegJob.DistY*1016)
	}
	if math.Abs(p.RegJob.Size*1016-799.6) > 1 {
		t.Fatalf("mark size %.1f; CM3 sent 799.60", p.RegJob.Size*1016)
	}
	found := false
	for _, it := range p.Items {
		if it.Src != 10 {
			continue
		}
		bb := geom.Poly{Pts: it.Pts}.Bounds()
		// cutter X = screen y, cutter Y = -screen x
		x0, x1, y0, y1 := bb.Min.Y, bb.Max.Y, -bb.Max.X, -bb.Min.X
		t.Logf("B ring: X %.4f–%.4f  Y %.4f–%.4f", x0, x1, y0, y1)
		if math.Abs(x0-2.8361) > 0.002 || math.Abs(x1-4.6342) > 0.002 || math.Abs(y0-39.7423) > 0.002 || math.Abs(y1-40.8579) > 0.002 {
			t.Fatal("does not match CM3")
		}
		found = true
	}
	if !found {
		t.Fatal("B ring not found")
	}
}

// TestRegRotate: a turned reg job turns its marks too; the job stays
// between the marks and the origin is the new lower-right mark.
func TestRegRotate(t *testing.T) {
	for _, f := range []string{"../../testdata/onyx.xml", "../../testdata/12x50.ai"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Skip(err)
		}
		d, err := importer.Open(f, b)
		if err != nil {
			t.Fatal(err)
		}
		for _, rot := range []int{0, 90, 180, 270} {
			o := Defaults()
			o.UseMarks, o.Rotate = true, rot
			p := Build(d, o)
			if p.RegJob == nil {
				t.Fatalf("%s: no reg job", f)
			}
			bb := geom.EmptyRect()
			for _, it := range p.Items {
				bb.AddRect(geom.Poly{Pts: it.Pts}.Bounds())
			}
			t.Logf("%s rot %d: marks %d, %.3f × %.3f; job x %.2f..%.2f y %.2f..%.2f", f, rot, p.RegJob.Count, p.RegJob.DistY, p.RegJob.DistX, bb.Min.X, bb.Max.X, bb.Min.Y, bb.Max.Y)
			// the job may reach a little past the marks (CM3 opens 1.25 in behind the origin)
			if bb.Max.X > 1.25 || bb.Min.Y < -1.25 || -bb.Min.X > p.RegJob.DistY+1.25 || bb.Max.Y > p.RegJob.DistX+1.25 {
				t.Fatalf("%s rot %d: job far outside the marks", f, rot)
			}
		}
	}
}

// TestRegOnyxLong: a long Onyx list with middle marks (capture 4.pcapng):
// Onyx sent TB26,114604,52303,0,19100 and the first cut point M5161,876.
func TestRegOnyxLong(t *testing.T) {
	b, err := os.ReadFile("../../testdata/onyx_long.xml")
	if err != nil {
		t.Skip(err)
	}
	d, err := importer.Open("onyx_long.xml", b)
	if err != nil {
		t.Fatal(err)
	}
	o := Defaults()
	o.UseMarks = true
	o.Order = "file"
	p := Build(d, o)
	r := p.RegJob
	if r == nil {
		t.Fatal("no reg job")
	}
	t.Logf("rows %d interval %.4f dist %.4f × %.4f  steps %d %d %d", r.Rows, r.Interval, r.DistX, r.DistY,
		int(r.DistX*1016), int(r.DistY*1016), int(r.Interval*1016))
	if r.Rows != 7 || int(r.DistX*1016) != 114604 || int(r.DistY*1016) != 52303 || int(r.Interval*1016) != 19100 {
		t.Fatal("does not match Onyx")
	}
	q := p.Items[0].Pts[0]
	x, y := q.Y*1016, -q.X*1016
	t.Logf("first point %.1f, %.1f (Onyx M5161,876)", x, y)
	if math.Abs(x-5161.6) > 1 || math.Abs(y-876) > 1 {
		t.Fatal("first point does not match")
	}
}

// Onyx lists can carry a "StartMark" (the ▶ by the barcode). It is not a
// registration mark: only the 4 corner marks must be used.
func TestRegOnyxStartMark(t *testing.T) {
	b, err := os.ReadFile("../../testdata/onyx_startmark.xml")
	if err != nil {
		t.Skip(err)
	}
	d, err := importer.Open("onyx_startmark.xml", b)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Marks) != 4 || len(d.Warnings) != 1 {
		t.Fatalf("marks %d warnings %v", len(d.Marks), d.Warnings)
	}
	o := Defaults()
	o.UseMarks = true
	p := Build(d, o)
	r := p.RegJob
	if r == nil {
		t.Fatal("no reg job")
	}
	t.Logf("rows %d dist %.4f × %.4f", r.Rows, r.DistX, r.DistY)
	if r.Rows != 2 || math.Abs(r.DistX-44.0567) > 0.002 || math.Abs(r.DistY-9.7217) > 0.002 {
		t.Fatal("mark distances wrong")
	}
}
