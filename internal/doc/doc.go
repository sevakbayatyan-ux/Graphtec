// Package doc is the opened drawing: cut paths in inches (Y up), layers,
// and registration marks.
package doc

import (
	"sort"

	"graphteccutter/internal/geom"
)

type Path struct {
	geom.Poly
	Layer string `json:"layer"`
	Color string `json:"color"` // display colour, #rrggbb
	Fill  bool   `json:"fill"`
	// Stroke: drawn as a line only (not filled); Width is its stroke width, inches.
	Stroke bool    `json:"stroke"`
	Width  float64 `json:"width"`
	// Part: in a combined job, which of Doc.Parts the path belongs to (1 = the
	// first, 0 = none).
	Part int `json:"part,omitempty"`
}

// Mark is a registration mark found in the file.
type Mark struct {
	At    geom.Pt   `json:"at"`   // the mark's reference corner / centre
	Box   geom.Rect `json:"box"`  // its outline for drawing
	Kind  string    `json:"kind"` // "onyx", "cm3"
	Layer string    `json:"layer"`
	Poly  []geom.Pt `json:"-"`
}

type Layer struct {
	Name   string `json:"name"`
	Color  string `json:"color"`
	Count  int    `json:"count"`
	Marks  bool   `json:"marks"`  // a registration-mark layer: never cut
	Hidden bool   `json:"hidden"` // e.g. an empty helper layer
}

type Doc struct {
	Name     string            `json:"name"`
	Format   string            `json:"format"` // "Onyx cut list", "Illustrator", "PDF"
	Paths    []Path            `json:"-"`
	Marks    []Mark            `json:"marks"`
	Layers   []Layer           `json:"layers"`
	Page     geom.Rect         `json:"page"`
	Warnings []string          `json:"warnings"`
	Info     map[string]string `json:"info"`
	Parts    []string          `json:"parts,omitempty"` // combined job: the name of each job in it
}

// Finish builds the layer list (in first-seen order) from the paths.
func (d *Doc) Finish(markLayers map[string]bool) {
	idx := map[string]int{}
	d.Layers = d.Layers[:0]
	add := func(name, color string, marks bool) int {
		i, ok := idx[name]
		if !ok {
			i = len(d.Layers)
			idx[name] = i
			d.Layers = append(d.Layers, Layer{Name: name, Color: color, Marks: marks})
		}
		return i
	}
	for _, p := range d.Paths {
		i := add(p.Layer, p.Color, false)
		d.Layers[i].Count++
	}
	for name := range markLayers {
		i := add(name, "#f59e0b", true)
		d.Layers[i].Marks = true
	}
	for _, m := range d.Marks {
		if i, ok := idx[m.Layer]; ok {
			d.Layers[i].Count++
		}
	}
	sort.SliceStable(d.Layers, func(a, b int) bool { return !d.Layers[a].Marks && d.Layers[b].Marks })
	if d.Info == nil {
		d.Info = map[string]string{}
	}
}

// Bounds of all cut paths.
func (d *Doc) Bounds() geom.Rect {
	r := geom.EmptyRect()
	for _, p := range d.Paths {
		r.AddRect(p.Bounds())
	}
	return r
}
