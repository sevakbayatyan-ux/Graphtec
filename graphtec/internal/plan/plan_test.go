package plan

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"graphteccutter/internal/importer"
)

func svg(p *Plan, path string) {
	b := p.Bounds.Grow(0.5)
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="%f %f %f %f" width="1200" style="background:#fff">`, b.Min.X, -b.Max.Y, b.W(), b.H())
	col := map[string]string{"cut": "#000", "border": "#e11", "line": "#e11", "box": "#e80", "inside": "#08f"}
	for _, it := range p.Items {
		c := col[it.Kind]
		if it.Small {
			c = "#f0f"
		}
		var pts []string
		for _, q := range it.Pts {
			pts = append(pts, fmt.Sprintf("%.3f,%.3f", q.X, -q.Y))
		}
		tag := "polyline"
		if it.Closed {
			tag = "polygon"
		}
		fmt.Fprintf(&sb, `<%s points="%s" fill="none" stroke="%s" stroke-width="0.03"/>`, tag, strings.Join(pts, " "), c)
	}
	for _, m := range p.Marks {
		fmt.Fprintf(&sb, `<rect x="%f" y="%f" width="%f" height="%f" fill="none" stroke="#0a0" stroke-width="0.04"/>`, m.Box.Min.X, -m.Box.Max.Y, m.Box.W(), m.Box.H())
	}
	sb.WriteString("</svg>")
	os.WriteFile(path, []byte(sb.String()), 0644)
}

func TestPlans(t *testing.T) {
	for _, f := range []string{"onyx.xml", "12x50.ai"} {
		b, _ := os.ReadFile("../../testdata/" + f)
		d, err := importer.Open(f, b)
		if err != nil {
			t.Fatal(err)
		}
		o := Defaults()
		o.Weed.Border = true
		o.Weed.Lines = "vertical"
		o.Weed.Inside = true
		o.Weed.InsideMin = 0.3
		if f == "12x50.ai" {
			o.Weed.Lines = "both"
			o.Weed.LineSpacing = 3
		}
		p := Build(d, o)
		t.Logf("%s: items=%d shapes=%d weed=%d small=%d cut=%.1fin travel=%.1fin bounds=%.2f,%.2f-%.2f,%.2f", f, len(p.Items), p.Shapes, p.WeedCount, p.Small, p.CutLen, p.TravelLen, p.Bounds.Min.X, p.Bounds.Min.Y, p.Bounds.Max.X, p.Bounds.Max.Y)
		svg(p, "/tmp/plan_"+f+".svg")
		o2 := Defaults()
		o2.Weed.Boxes = true
		svg(Build(d, o2), "/tmp/plan_boxes_"+f+".svg")
	}
}
