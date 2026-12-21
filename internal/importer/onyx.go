package importer

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"graphteccutter/internal/doc"
	"graphteccutter/internal/geom"
)

// Onyx / Postershop cut list:
//
//	<cut-list units="inches" source="Postershop" job=… width=… height=… device=…>
//	  <cut-option name="MarkThickness" value="0.03"/>
//	  <reg-mark type="onyx" x=… y=…/>
//	  <cut-path layer="Cut"> <point x y/> <spline x0 y0 x1 y1 x2 y2 x3 y3/> … </cut-path>
type onyxList struct {
	Units    string `xml:"units,attr"`
	Rotation string `xml:"rotation,attr"` // only in the newer (Creekside) lists
	Source   string `xml:"source,attr"`
	Job      string `xml:"job,attr"`
	Width    string `xml:"width,attr"`
	Height   string `xml:"height,attr"`
	Device   string `xml:"device,attr"`
	Printer  string `xml:"printer,attr"`
	Media    string `xml:"media,attr"`
	Options  []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"cut-option"`
	Marks []struct {
		Type string  `xml:"type,attr"`
		X    float64 `xml:"x,attr"`
		Y    float64 `xml:"y,attr"`
	} `xml:"reg-mark"`
	Paths []onyxPath `xml:"cut-path"`
}

type onyxPath struct {
	Layer string    `xml:"layer,attr"`
	Items []onyxSeg `xml:",any"`
}

type onyxSeg struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
}

func (s onyxSeg) f(name string) float64 {
	for _, a := range s.Attrs {
		if a.Name.Local == name {
			v, _ := strconv.ParseFloat(strings.TrimSpace(a.Value), 64)
			return v
		}
	}
	return 0
}

var layerColors = []string{"#21cbcb", "#ef4444", "#22c55e", "#eab308", "#d946ef", "#3b82f6", "#c08040"}

func ReadOnyx(name string, data []byte) (*doc.Doc, error) {
	var cl onyxList
	if err := xml.Unmarshal(data, &cl); err != nil {
		return nil, fmt.Errorf("not an Onyx cut list: %v", err)
	}
	if len(cl.Paths) == 0 && len(cl.Marks) == 0 {
		return nil, fmt.Errorf("the cut list has no cut paths")
	}
	scale := 1.0
	switch strings.ToLower(cl.Units) {
	case "mm", "millimeters", "millimetres":
		scale = 1 / 25.4
	case "cm":
		scale = 1 / 2.54
	case "points", "pt":
		scale = 1.0 / 72
	case "hundredths_mm":
		scale = 1 / 2540.0
	case "tenths_mm":
		scale = 1 / 254.0
	case "thousandths_inch", "mils":
		scale = 1 / 1000.0
	}
	// The newer lists (with rotation="…") count x across from the first mark,
	// which the cutter puts at its front right, and y along the feed (seen
	// in capture 4.pcapng: Onyx sends cutter Y = x − x0, X = y − y0). The
	// program's drawing has x growing to the right of that origin's left, so
	// x is turned round here; the print then shows the way it lies on the cutter.
	sx := scale
	if cl.Rotation != "" {
		sx = -scale
	}
	d := &doc.Doc{Name: name, Format: "Onyx cut list", Info: map[string]string{}}
	if cl.Job != "" {
		d.Info["Job"] = cl.Job
	}
	if cl.Media != "" {
		d.Info["Media"] = cl.Media
	}
	if cl.Printer != "" {
		d.Info["Printer"] = cl.Printer
	}
	if cl.Device != "" {
		d.Info["Onyx cutter"] = cl.Device
	}
	for _, o := range cl.Options {
		d.Info["Onyx "+o.Name] = o.Value
	}
	colorOf := map[string]string{}
	for _, p := range cl.Paths {
		layer := p.Layer
		if layer == "" {
			layer = "Cut"
		}
		if _, ok := colorOf[layer]; !ok {
			colorOf[layer] = layerColors[len(colorOf)%len(layerColors)]
		}
		var pts []geom.Pt
		cur := geom.Pt{}
		flush := func() {
			if len(pts) >= 2 {
				closed := pts[0].Near(pts[len(pts)-1], 0.0005)
				if closed {
					pts = pts[:len(pts)-1]
				}
				pts = geom.Simplify(pts, 0.00002)
				if !closed || len(pts) >= 3 {
					d.Paths = append(d.Paths, doc.Path{Poly: geom.Poly{Pts: pts, Closed: closed}, Layer: layer, Color: colorOf[layer]})
				}
			}
			pts = nil
		}
		for _, s := range p.Items {
			switch s.XMLName.Local {
			case "point":
				q := geom.Pt{s.f("x") * sx, s.f("y") * scale}
				pts = append(pts, q)
				cur = q
			case "spline":
				p0 := geom.Pt{s.f("x0") * sx, s.f("y0") * scale}
				if len(pts) == 0 {
					pts = append(pts, p0)
				} else if !p0.Near(cur, 0.0005) {
					pts = append(pts, p0)
				}
				p1 := geom.Pt{s.f("x1") * sx, s.f("y1") * scale}
				p2 := geom.Pt{s.f("x2") * sx, s.f("y2") * scale}
				p3 := geom.Pt{s.f("x3") * sx, s.f("y3") * scale}
				pts = geom.Cubic(p0, p1, p2, p3, geom.CubicTol(p0, p1, p2, p3, flatTol), pts)
				cur = p3
			case "move", "moveto":
				flush()
				q := geom.Pt{s.f("x") * sx, s.f("y") * scale}
				pts = []geom.Pt{q}
				cur = q
			case "line", "lineto":
				q := geom.Pt{s.f("x") * sx, s.f("y") * scale}
				pts = append(pts, q)
				cur = q
			}
		}
		flush()
	}
	skipped := map[string]int{}
	for _, m := range cl.Marks {
		// Only corner ("onyx") and middle ("file") marks are registration
		// marks. Others such as "StartMark" (the ▶ next to the barcode) are
		// printed for Onyx's own use and must not be read by the cutter.
		switch strings.ToLower(m.Type) {
		case "", "onyx", "file":
		default:
			skipped[m.Type]++
			continue
		}
		at := geom.Pt{m.X * sx, m.Y * scale}
		r := 0.125
		d.Marks = append(d.Marks, doc.Mark{At: at, Box: geom.Rect{Min: geom.Pt{at.X - r, at.Y - r}, Max: geom.Pt{at.X + r, at.Y + r}}, Kind: "onyx", Layer: "Reg marks"})
	}
	for t, n := range skipped {
		d.Warnings = append(d.Warnings, fmt.Sprintf("%d extra mark ignored (%s) — not a registration mark", n, t))
	}
	w, _ := strconv.ParseFloat(cl.Width, 64)
	h, _ := strconv.ParseFloat(cl.Height, 64)
	d.Page = geom.Rect{Max: geom.Pt{w * scale, h * scale}}
	if sx < 0 {
		d.Page = geom.Rect{Min: geom.Pt{-w * scale, 0}, Max: geom.Pt{0, h * scale}}
	}
	marks := map[string]bool{}
	if len(d.Marks) > 0 {
		marks["Reg marks"] = true
	}
	d.Finish(marks)
	return d, nil
}

// Open picks the reader by file contents / extension.
func Open(name string, data []byte) (*doc.Doc, error) {
	ext := strings.ToLower(filepath.Ext(name))
	head := data[:min(len(data), 2048)]
	switch {
	case bytes.Contains(head, []byte("<cut-list")):
		return ReadOnyx(name, data)
	case bytes.Contains(head, []byte("%PDF")):
		f := "PDF"
		if ext == ".ai" {
			f = "Illustrator"
		}
		return ReadPDF(name, data, f)
	case ext == ".ai":
		return nil, fmt.Errorf("this Illustrator file was saved without PDF compatibility — in Illustrator use File → Save As, and tick \"Create PDF Compatible File\"")
	case ext == ".xml":
		return ReadOnyx(name, data)
	}
	return nil, fmt.Errorf("unknown file type %q — open an Onyx cut list (.xml), an Illustrator file (.ai) or a PDF", ext)
}
