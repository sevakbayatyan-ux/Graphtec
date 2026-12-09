package plan

import (
	"graphteccutter/internal/clipper"
	"graphteccutter/internal/geom"
)

const clipScale = 100000.0 // inches -> clipper integer units (0.00001")

func toPath(pts []geom.Pt) clipper.Path {
	p := make(clipper.Path, len(pts))
	for i, q := range pts {
		p[i] = &clipper.IntPoint{X: clipper.CInt(q.X * clipScale), Y: clipper.CInt(q.Y * clipScale)}
	}
	return p
}

func fromPath(p clipper.Path) []geom.Pt {
	out := make([]geom.Pt, len(p))
	for i, q := range p {
		out[i] = geom.Pt{X: float64(q.X) / clipScale, Y: float64(q.Y) / clipScale}
	}
	return out
}

// strokeOutline turns a stroked line into the outline of its stroke.
func strokeOutline(it Item, width float64) []Item {
	co := clipper.NewClipperOffset()
	et := clipper.EtOpenButt
	if it.Closed {
		et = clipper.EtClosedLine
	}
	co.AddPath(toPath(it.Pts), clipper.JtMiter, et)
	res := co.Execute(width / 2 * clipScale)
	var out []Item
	for _, p := range res {
		if len(p) < 3 {
			continue
		}
		o := it
		o.Pts = fromPath(p)
		o.Closed = true
		out = append(out, o)
	}
	if len(out) == 0 {
		return []Item{it}
	}
	return out
}

// weld merges overlapping closed shapes on the same layer into one outline
// (counters stay holes). Open lines are kept as they are.
func weld(cuts []Item) []Item {
	var out []Item
	byLayer := map[string][]int{}
	var layers []string
	for i, c := range cuts {
		if !c.Closed {
			out = append(out, c)
			continue
		}
		if _, ok := byLayer[c.Layer]; !ok {
			layers = append(layers, c.Layer)
		}
		byLayer[c.Layer] = append(byLayer[c.Layer], i)
	}
	for _, l := range layers {
		idx := byLayer[l]
		sub := make([]Item, len(idx))
		for k, i := range idx {
			sub[k] = cuts[i]
		}
		t := buildTree(sub)
		cl := clipper.NewClipper(clipper.IoNone)
		for k, it := range sub {
			pts := it.Pts
			ccw := geom.Poly{Pts: pts, Closed: true}.Area() > 0
			wantCCW := t.depth[k]%2 == 0 // outlines CCW, counters CW
			if ccw != wantCCW {
				rev := make([]geom.Pt, len(pts))
				for a := range pts {
					rev[a] = pts[len(pts)-1-a]
				}
				pts = rev
			}
			cl.AddPath(toPath(pts), clipper.PtSubject, true)
		}
		res, ok := cl.Execute1(clipper.CtUnion, clipper.PftNonZero, clipper.PftNonZero)
		if !ok {
			for _, it := range sub {
				out = append(out, it)
			}
			continue
		}
		for _, p := range res {
			if len(p) < 3 {
				continue
			}
			out = append(out, Item{Pts: fromPath(p), Closed: true, Kind: "cut", Layer: l, Color: sub[0].Color, Src: -1, Group: -1})
		}
	}
	return out
}
