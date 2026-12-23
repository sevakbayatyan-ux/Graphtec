// Package plan turns an opened drawing into the ordered list of cuts that
// goes to the cutter: placement, cut order, overcut and weeding.
package plan

import (
	"math"
	"sort"
	"strconv"

	"graphteccutter/internal/doc"
	"graphteccutter/internal/geom"
)

type Weed struct {
	Border       bool    `json:"border"`
	BorderAll    bool    `json:"borderAll"`    // with copies: one border around all (default: one per copy)
	BorderMargin float64 `json:"borderMargin"` // inches around the job
	Lines        string  `json:"lines"`        // "", "vertical", "horizontal", "both"
	LineSpacing  float64 `json:"lineSpacing"`  // inches between weed lines
	Clearance    float64 `json:"clearance"`    // how close a weed line may come to a shape
	Boxes        bool    `json:"boxes"`        // a box around each separate object
	BoxMargin    float64 `json:"boxMargin"`
	Inside       bool    `json:"inside"`    // lines inside large counters (O, D, A …)
	InsideMin    float64 `json:"insideMin"` // minimum counter area, sq in
}

type Options struct {
	Layers  map[string]bool `json:"layers"` // layer name -> cut (missing = cut, mark layers never)
	Rotate  int             `json:"rotate"` // 0, 90, 180, 270 (counter-clockwise)
	MirrorX bool            `json:"mirrorX"`
	MirrorY bool            `json:"mirrorY"`
	ScaleX  float64         `json:"scaleX"` // 1 = 100 % (0 is read as 1)
	ScaleY  float64         `json:"scaleY"`
	// FitMedia scales the job (proportionally) to the media width.
	FitMedia bool `json:"fitMedia"`
	// SelectionOnly: only the paths in Only are cut (the rest is shown faded).
	SelectionOnly bool  `json:"selectionOnly"`
	Only          []int `json:"only"`
	// Matrix copies: columns go across (to the left), rows along the feed (up).
	Rows int     `json:"rows"`
	Cols int     `json:"cols"`
	GapH float64 `json:"gapH"` // between columns, inches
	GapV float64 `json:"gapV"` // between rows, inches
	// The cutter's origin is the job's lower-right corner (front-right of the
	// FC8600). Screen coordinates: x right, y up, origin (0,0); the job sits
	// at x <= 0. Cutter X = screen y (along the feed), cutter Y = -screen x
	// (across, to the left).
	OffX float64 `json:"offX"` // along the feed (cutter X), inches
	OffY float64 `json:"offY"` // across (cutter Y), inches
	// Position: "job" (lower right, default) / "left" (lower left of the
	// media) / "center" (centred across the media) / "page" (the artboard's
	// lower-right corner at the origin — CM3 "Use Document Origin").
	Position string  `json:"position"`
	Order    string  `json:"order"`   // "inside", "travel", "file"
	Overcut  float64 `json:"overcut"` // inches
	Weed     Weed    `json:"weed"`
	// Ref: the shapes' box in the drawing when the file was opened. The job
	// is placed by this box, so moving one shape never shifts the others.
	Ref *geom.Rect `json:"ref,omitempty"`
	// Small-piece warning
	SmallArea float64 `json:"smallArea"` // sq in: overall size (bounding box) under this
	SmallSize float64 `json:"smallSize"` // in: stroke width under this

	// Filled in by the program from Settings (not per job):
	MediaW         float64 `json:"mediaW"`         // media width across, inches (0 = unknown)
	LayerByLayer   bool    `json:"layerByLayer"`   // cut each layer completely before the next
	Direction      string  `json:"direction"`      // closed shapes: "doc", "cw", "ccw"
	Weld           bool    `json:"weld"`           // merge overlapping shapes
	StrokeOutlines bool    `json:"strokeOutlines"` // a stroked line becomes the outline of its stroke
	UseMarks       bool    `json:"useMarks"`       // cut by the registration marks (ARMS) when the file has them
}

// Reg describes a registration-mark (ARMS) job: the cutter reads the 4
// marks, then cuts in the marks' frame. The origin is the corner of the
// lower-right mark (the middle of its line), cutter X along the feed.
type Reg struct {
	DistX float64 `json:"distX"` // between the marks along the feed (cutter X), inches
	DistY float64 `json:"distY"` // between the marks across (cutter Y), inches
	Size  float64 `json:"size"`  // mark leg length, inches
	Line  float64 `json:"line"`  // mark line width, inches
	Count int     `json:"count"`
	// Long jobs: more than 2 rows of marks along the feed (corner marks plus
	// middle marks every Interval). The cutter reads them section by section
	// as it cuts (Onyx: TB26).
	Rows     int       `json:"rows"`
	Interval float64   `json:"interval,omitempty"` // between rows along the feed, inches
	RowsAt   []float64 `json:"rowsAt,omitempty"`   // feed position of each row from the origin
}

// RegMarkLine is the line width CM3 marks are drawn with (0.9 mm).
const RegMarkLine = 0.035

// regFrame finds a 4-corner CM3 mark set; ok is false when the file has none.
// boxes are the marks after Rotate / Flip, so a turned job reads the marks
// the way the print is loaded. CM3 marks come as the mark's outline: the
// reference is the middle of the corner's line. Onyx marks come as points
// (empty boxes): the point is the reference.
func regFrame(boxes []geom.Rect, line, size0 float64) (r Reg, origin geom.Pt, ok bool) {
	all := geom.EmptyRect()
	size := 0.0
	n := 0
	points := true
	for _, b := range boxes {
		all.AddRect(b)
		size = math.Max(size, math.Max(b.W(), b.H()))
		if b.W() > 1e-6 || b.H() > 1e-6 {
			points = false
		}
		n++
	}
	if n < 3 || all.W() < 1 || all.H() < 1 {
		return r, origin, false
	}
	if line <= 0 {
		line = RegMarkLine
	}
	inset := line / 2
	if points {
		inset, size = 0, RegMarkSize
		if size0 > 0 {
			size = size0
		}
	}
	// rows of marks along the feed (by the middle of each mark)
	var ys []float64
	for _, b := range boxes {
		ys = append(ys, (b.Min.Y+b.Max.Y)/2)
	}
	sort.Float64s(ys)
	var rows []float64
	for _, y := range ys {
		if len(rows) == 0 || y-rows[len(rows)-1] > 0.5 {
			rows = append(rows, y)
		}
	}
	origin = geom.Pt{X: all.Max.X - inset, Y: all.Min.Y + inset}
	r = Reg{DistX: all.H() - 2*inset, DistY: all.W() - 2*inset, Size: size, Line: line, Count: n, Rows: len(rows)}
	if points && len(rows) >= 2 {
		// points: the first row's two marks set the width (the far row can
		// sit a hair off, as in Onyx lists)
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, b := range boxes {
			if math.Abs(b.Min.Y-rows[0]) <= 0.5 {
				lo, hi = math.Min(lo, b.Min.X), math.Max(hi, b.Max.X)
			}
		}
		if hi > lo {
			r.DistY = hi - lo
			origin.X = hi
		}
	}
	if len(rows) > 2 {
		rows[0], rows[len(rows)-1] = origin.Y, origin.Y+r.DistX
		for _, y := range rows {
			r.RowsAt = append(r.RowsAt, y-origin.Y)
		}
		r.Interval = r.RowsAt[1]
	}
	return r, origin, true
}

// CutTol: how far a cut may stray from the drawing's curve, in inches
// (0.025 mm, one cutter step).
const CutTol = 0.001

// RegMarkSize: the mark leg length when the file does not say (CM3 default, 20 mm).
const RegMarkSize = 0.787

func Defaults() Options {
	return Options{
		Layers: map[string]bool{}, Order: "inside", ScaleX: 1, ScaleY: 1, Rows: 1, Cols: 1, GapH: 0.984, GapV: 0.984,
		Weed:      Weed{BorderMargin: 0.25, LineSpacing: 6, Clearance: 0.1, BoxMargin: 0.125, InsideMin: 1.5},
		SmallArea: 0.006, SmallSize: 0.04,
	}
}

type Item struct {
	Pts    []geom.Pt `json:"pts"`
	Closed bool      `json:"closed"`
	Kind   string    `json:"kind"` // "cut", "border", "line", "box", "inside"
	Layer  string    `json:"layer,omitempty"`
	Color  string    `json:"color,omitempty"`
	Small  bool      `json:"small,omitempty"`
	Dup    bool      `json:"dup,omitempty"` // lies on top of an earlier, identical cut line
	Src    int       `json:"src"`           // index in the drawing's paths (-1 = weeding / welded)
	Group  int       `json:"group"`         // shapes that belong together (letter + counters)
	Copy   int       `json:"copy"`          // matrix copy number (0 = the original)
	Part   int       `json:"part"`          // combined job: which job it belongs to (1 = the first)
}

type Plan struct {
	Items     []Item         `json:"items"`
	Skipped   []Item         `json:"skipped"` // not cut (Selection only): drawn faded
	Marks     []doc.Mark     `json:"marks"`
	Bounds    geom.Rect      `json:"bounds"`
	CutLen    float64        `json:"cutLen"`
	TravelLen float64        `json:"travelLen"`
	Shapes    int            `json:"shapes"`
	WeedCount int            `json:"weedCount"`
	Small     int            `json:"small"`
	Dups      []int          `json:"dups"`              // drawing path indexes of duplicate cut lines
	Ref       geom.Rect      `json:"ref"`               // reference box used
	Place     geom.Transform `json:"place"`             // drawing -> screen coordinates (copy 0)
	RegJob    *Reg           `json:"reg,omitempty"`     // cut by the registration marks
	RegStep   float64        `json:"regStep,omitempty"` // mark job copies: from one copy's marks to the next, along the feed
	RegCopies int            `json:"regCopies,omitempty"`
	Scale     float64        `json:"scale"` // scale used (x), after Fit to media
	ScaleY    float64        `json:"scaleY"`
	Welded    bool           `json:"welded"`
	Layers    []string       `json:"layers"` // layer of each item when cut layer by layer
}

// Build makes the plan.
func Build(d *doc.Doc, o Options) *Plan {
	// registration marks: the job is cut exactly where it is printed, so
	// size, turn, copies and placement are fixed by the marks
	// (Rotate / Flip still work: they turn the marks with the job, as the
	// print is loaded turned)
	regOK := o.UseMarks && len(d.Marks) >= 3
	if regOK {
		// copies of a mark job: printed one after another along the feed,
		// each with its own marks; the cutter reads each copy's marks in turn
		o.ScaleX, o.ScaleY, o.FitMedia = 1, 1, false
		o.Cols, o.OffX, o.OffY, o.Position = 1, 0, 0, "job"
	}
	markLayer := map[string]bool{}
	for _, l := range d.Layers {
		if l.Marks {
			markLayer[l.Name] = true
		}
	}
	only := map[int]bool{}
	for _, id := range o.Only {
		only[id] = true
	}
	// reference box (drawing space)
	ref := geom.EmptyRect()
	if o.Ref != nil {
		ref = *o.Ref
	} else {
		for _, p := range d.Paths {
			if !markLayer[p.Layer] {
				ref.AddRect(p.Bounds())
			}
		}
		if ref.Empty() {
			ref = geom.Rect{}
		}
	}
	sx, sy := o.ScaleX, o.ScaleY
	if sx <= 0 {
		sx = 1
	}
	if sy <= 0 {
		sy = 1
	}
	if o.FitMedia && o.MediaW > 0 {
		r := orientRect(geom.Rect{Min: ref.Min, Max: ref.Max}, orient(o, 1, 1))
		margin := o.OffY
		if o.Weed.Border {
			margin += 2 * o.Weed.BorderMargin
		}
		if w := r.W(); w > 0 {
			sx = (o.MediaW - margin) / w
			sy = sx
		}
	}
	tf := orient(o, sx, sy)
	pl := &Plan{Scale: sx, ScaleY: sy, Ref: ref}
	var reg Reg
	var regO geom.Pt
	if regOK {
		var boxes []geom.Rect
		line := 0.0
		if v, err := strconv.ParseFloat(d.Info["Onyx MarkThickness"], 64); err == nil && v > 0 {
			line = v
		}
		for _, m := range d.Marks {
			b := geom.EmptyRect()
			if m.Kind == "onyx" {
				b.AddPt(tf.Apply(m.At)) // the point itself
			} else {
				b.AddPt(tf.Apply(m.Box.Min))
				b.AddPt(tf.Apply(m.Box.Max))
			}
			boxes = append(boxes, b)
		}
		size0 := 0.0
		if v, err := strconv.ParseFloat(d.Info["Onyx MarkLength"], 64); err == nil && v > 0 {
			size0 = v
		}
		reg, regO, regOK = regFrame(boxes, line, size0)
	}

	var cuts, skipped []Item
	for src, p := range d.Paths {
		if markLayer[p.Layer] {
			continue
		}
		if on, ok := o.Layers[p.Layer]; ok && !on {
			continue
		}
		pts := make([]geom.Pt, len(p.Pts))
		for i, q := range p.Pts {
			pts[i] = tf.Apply(q)
		}
		// at the size it is cut: keep only the points needed to stay within
		// CutTol of the true curve (round curves at any scale, few points)
		pts = geom.Reduce(pts, p.Closed, CutTol)
		it := Item{Pts: pts, Closed: p.Closed, Kind: "cut", Layer: p.Layer, Color: p.Color, Src: src, Group: src, Part: p.Part}
		if o.SelectionOnly && !only[src] {
			skipped = append(skipped, it)
			continue
		}
		if o.StrokeOutlines && p.Stroke && p.Width > 0.001 {
			for _, ol := range strokeOutline(it, p.Width*math.Sqrt(math.Abs(sx*sy))) {
				cuts = append(cuts, ol)
			}
			continue
		}
		cuts = append(cuts, it)
	}
	if o.Weld && len(cuts) > 1 {
		if len(d.Parts) > 0 {
			// combined: never weld one job to another
			byPart := map[int][]Item{}
			for _, it := range cuts {
				byPart[it.Part] = append(byPart[it.Part], it)
			}
			cuts = nil
			for n := 0; n <= len(d.Parts); n++ {
				for _, it := range weld(byPart[n]) {
					it.Part = n
					cuts = append(cuts, it)
				}
			}
		} else {
			cuts = weld(cuts)
		}
		pl.Welded = true
	}
	var marks []doc.Mark
	for _, m := range d.Marks {
		mm := m
		mm.At = tf.Apply(m.At)
		b := geom.EmptyRect()
		b.AddPt(tf.Apply(m.Box.Min))
		b.AddPt(tf.Apply(m.Box.Max))
		mm.Box = b
		marks = append(marks, mm)
	}

	// matrix copies, columns to the left, rows up, spaced by the copy's real
	// size (boxes added later included); with a border per copy the gap is
	// between the borders
	R := orientRect(ref, tf)
	rows, cols := max(1, o.Rows), max(1, o.Cols)
	nMarks := len(marks)
	cp := geom.EmptyRect()
	for _, it := range cuts {
		cp.AddRect(geom.Poly{Pts: it.Pts}.Bounds())
	}
	if cp.Empty() {
		cp = R
	}
	stepX, stepY := cp.W()+o.GapH, cp.H()+o.GapV
	if regOK && len(marks) > 0 {
		// a mark job's copy is the whole printed piece, marks included
		mb := geom.EmptyRect()
		for _, m := range marks {
			mb.AddRect(m.Box)
		}
		mb.AddRect(cp)
		stepY = mb.H() + o.GapV
	}
	perCopyBorder := o.Weed.Border && !o.Weed.BorderAll && rows*cols > 1
	if perCopyBorder {
		stepX += 2 * o.Weed.BorderMargin
		stepY += 2 * o.Weed.BorderMargin
	}
	if rows*cols > 1 {
		base := cuts
		cuts = nil
		for r := 0; r < rows; r++ {
			for c := 0; c < cols; c++ {
				dx, dy := -float64(c)*stepX, float64(r)*stepY
				for _, it := range base {
					cp := it
					cp.Copy = r*cols + c
					cp.Pts = make([]geom.Pt, len(it.Pts))
					for i, q := range it.Pts {
						cp.Pts[i] = geom.Pt{X: q.X + dx, Y: q.Y + dy}
					}
					cuts = append(cuts, cp)
				}
				if regOK && (r > 0 || c > 0) {
					for _, m := range marks[:nMarks] {
						mm := m
						mm.At = geom.Pt{X: m.At.X + dx, Y: m.At.Y + dy}
						mm.Box = geom.Rect{Min: geom.Pt{X: m.Box.Min.X + dx, Y: m.Box.Min.Y + dy}, Max: geom.Pt{X: m.Box.Max.X + dx, Y: m.Box.Max.Y + dy}}
						marks = append(marks, mm)
					}
				}
			}
		}
		if regOK {
			pl.RegStep, pl.RegCopies = stepY, rows
		}
	}
	full := R
	full.Min.X -= float64(cols-1) * stepX
	full.Max.Y += float64(rows-1) * stepY

	tree := buildTree(cuts)
	hole := holes(cuts, tree)
	// letters keep their counters
	for d := 0; d < 64; d++ {
		for i := range cuts {
			if tree.depth[i] == d && hole[i] >= 0 {
				cuts[i].Group = cuts[hole[i]].Group
			}
		}
	}
	// small pieces: thin strokes (width ≈ 2·area / perimeter, the same for
	// letters of the same weight) or a tiny overall size
	for i := range cuts {
		if !cuts[i].Closed || hole[i] >= 0 || cuts[i].Layer == "Weed boxes" {
			continue // counters are holes, not pieces
		}
		poly := geom.Poly{Pts: cuts[i].Pts, Closed: true}
		b := poly.Bounds()
		per := poly.Length()
		area := math.Abs(poly.Area())
		for _, j := range childrenOf(tree, i) {
			if hole[j] != i {
				continue
			}
			q := geom.Poly{Pts: cuts[j].Pts, Closed: true}
			area -= math.Abs(q.Area())
			per += q.Length()
		}
		width := 0.0
		if per > 0 {
			width = 2 * area / per
		}
		if (o.SmallSize > 0 && width < o.SmallSize) || (o.SmallArea > 0 && b.W()*b.H() < o.SmallArea) {
			cuts[i].Small = true
			pl.Small++
		}
	}
	pl.Dups = markDuplicates(cuts)
	var weeds []Item
	if len(d.Parts) > 0 && !o.Weed.BorderAll {
		// a combined job: each job in it (and each copy) is weeded on its own
		type key struct{ copy, part int }
		var keys []key
		sub := map[key][]Item{}
		for _, it := range cuts {
			k := key{it.Copy, it.Part}
			if sub[k] == nil {
				keys = append(keys, k)
			}
			sub[k] = append(sub[k], it)
		}
		for _, k := range keys {
			t := buildTree(sub[k])
			weeds = append(weeds, weeding(sub[k], t, holes(sub[k], t), o.Weed)...)
		}
		perCopyBorder = false
	} else {
		weeds = weeding(cuts, tree, hole, o.Weed)
	}
	if perCopyBorder {
		// replace the one border with a border around each copy
		var keep []Item
		for _, w := range weeds {
			if w.Kind != "border" {
				keep = append(keep, w)
			}
		}
		boxes := map[int]*geom.Rect{}
		for _, it := range cuts {
			b := boxes[it.Copy]
			if b == nil {
				r := geom.EmptyRect()
				b = &r
				boxes[it.Copy] = b
			}
			b.AddRect(geom.Poly{Pts: it.Pts}.Bounds())
		}
		for k := 0; k < rows*cols; k++ {
			if b := boxes[k]; b != nil {
				keep = append(keep, rectItem(b.Grow(o.Weed.BorderMargin), "border"))
			}
		}
		weeds = keep
	}
	for i := range weeds {
		weeds[i].Src, weeds[i].Group = -1, -1
	}

	// placement
	shapes, all := geom.EmptyRect(), geom.EmptyRect()
	for _, it := range cuts {
		shapes.AddRect(geom.Poly{Pts: it.Pts}.Bounds())
	}
	all.AddRect(shapes)
	for _, it := range weeds {
		all.AddRect(geom.Poly{Pts: it.Pts}.Bounds())
	}
	if shapes.Empty() {
		shapes, all = full, full
	}
	padR, padL, padB := all.Max.X-shapes.Max.X, shapes.Min.X-all.Min.X, shapes.Min.Y-all.Min.Y
	dx := -o.OffY - padR - full.Max.X
	dy := o.OffX + padB - full.Min.Y
	switch o.Position {
	case "left":
		if o.MediaW > 0 {
			dx = -o.MediaW + o.OffY + padL - full.Min.X
		}
	case "center":
		if o.MediaW > 0 {
			dx = -o.MediaW/2 - o.OffY - (full.Min.X+full.Max.X)/2
		}
	case "page":
		if !d.Page.Empty() && d.Page.W() > 0 {
			pg := orientRect(d.Page, tf)
			dx, dy = -o.OffY-pg.Max.X, o.OffX-pg.Min.Y
		}
	}
	if regOK {
		// the lower-right mark's corner is the origin
		dx, dy = -regO.X, -regO.Y
		pl.RegJob = &reg
	}
	// never behind or below the origin: the cutter cannot go there
	if !all.Empty() && !regOK {
		if all.Max.X+dx > -o.OffY+1e-9 {
			dx = -o.OffY - all.Max.X
		}
		if all.Min.Y+dy < o.OffX-1e-9 {
			dy = o.OffX - all.Min.Y
		}
	}
	pl.Place = tf.Then(geom.Translate(dx, dy))
	move := func(items []Item) {
		for i := range items {
			for j := range items[i].Pts {
				items[i].Pts[j].X += dx
				items[i].Pts[j].Y += dy
			}
		}
	}
	move(cuts)
	move(weeds)
	move(skipped)
	for i := range marks {
		marks[i].At.X += dx
		marks[i].At.Y += dy
		marks[i].Box.Min.X += dx
		marks[i].Box.Min.Y += dy
		marks[i].Box.Max.X += dx
		marks[i].Box.Max.Y += dy
	}

	start := geom.Pt{X: -o.OffY, Y: o.OffX}
	var ordered []Item
	pos := start
	if o.LayerByLayer {
		// each layer completely, in the drawing's layer order
		for _, l := range d.Layers {
			var idx []int
			for i := range cuts {
				if cuts[i].Layer == l.Name {
					idx = append(idx, i)
				}
			}
			if len(idx) == 0 {
				continue
			}
			sub := make([]Item, len(idx))
			for k, i := range idx {
				sub[k] = cuts[i]
			}
			var part []Item
			part, pos = order(sub, buildTree(sub), o.Order, pos)
			ordered = append(ordered, part...)
		}
		// anything on a layer not in the list (welded shapes keep layers)
		seen := map[string]bool{}
		for _, l := range d.Layers {
			seen[l.Name] = true
		}
		var rest []Item
		for _, c := range cuts {
			if !seen[c.Layer] {
				rest = append(rest, c)
			}
		}
		var part []Item
		part, pos = order(rest, buildTree(rest), o.Order, pos)
		ordered = append(ordered, part...)
	} else {
		ordered, pos = order(cuts, tree, o.Order, start)
	}
	// weeding after the shapes: inside lines, boxes, lines, border last
	var border []Item
	var rest []Item
	for _, w := range weeds {
		if w.Kind == "border" {
			border = append(border, w)
		} else {
			rest = append(rest, w)
		}
	}
	restOrd, pos := order(rest, nil, "travel", pos)
	ordered = append(ordered, restOrd...)
	borderOrd, _ := order(border, nil, "travel", pos)
	ordered = append(ordered, borderOrd...)

	// cutting direction of closed shapes (screen y is up: positive area = counter-clockwise)
	if o.Direction == "cw" || o.Direction == "ccw" {
		for i := range ordered {
			it := &ordered[i]
			if !it.Closed || len(it.Pts) < 3 {
				continue
			}
			ccw := geom.Poly{Pts: it.Pts, Closed: true}.Area() > 0
			if ccw != (o.Direction == "ccw") {
				p := it.Pts
				rev := make([]geom.Pt, 0, len(p))
				rev = append(rev, p[0])
				for k := len(p) - 1; k >= 1; k-- {
					rev = append(rev, p[k])
				}
				it.Pts = rev
			}
		}
	}
	if o.Overcut > 0 {
		for i := range ordered {
			if ordered[i].Closed && ordered[i].Kind == "cut" {
				ordered[i].Pts = overcut(ordered[i].Pts, o.Overcut)
			}
		}
	}

	pl.Items = ordered
	pl.Skipped = skipped
	pl.Marks = marks
	b := geom.EmptyRect()
	cur := start
	for _, it := range ordered {
		poly := geom.Poly{Pts: it.Pts, Closed: it.Closed}
		b.AddRect(poly.Bounds())
		pl.CutLen += poly.Length()
		pl.TravelLen += cur.Dist(it.Pts[0])
		if it.Closed {
			cur = it.Pts[0]
		} else {
			cur = it.Pts[len(it.Pts)-1]
		}
		if it.Kind == "cut" {
			pl.Shapes++
		} else {
			pl.WeedCount++
		}
		pl.Layers = append(pl.Layers, it.Layer)
	}
	if b.Empty() {
		b = geom.Rect{}
	}
	pl.Bounds = b
	return pl
}

// holes: for each closed shape, the shape it is a counter (hole) of, or -1.
// A shape that holds more than 3 shapes, or a weed box, is a frame: what is
// inside it are separate objects, not counters.
func holes(cuts []Item, t *tree) []int {
	n := len(cuts)
	parent := make([]int, n)
	kids := make([]int, n)
	for i := range cuts {
		parent[i] = -1
		for _, a := range t.ancestors[i] {
			if t.depth[a] == t.depth[i]-1 {
				parent[i] = a
				break
			}
		}
		if parent[i] >= 0 {
			kids[parent[i]]++
		}
	}
	hole := make([]int, n)
	for i := range hole {
		hole[i] = -1
	}
	for d := 1; d < 64; d++ {
		for i := range cuts {
			p := parent[i]
			if t.depth[i] != d || p < 0 || !cuts[i].Closed {
				continue
			}
			frame := kids[p] > 3 || cuts[p].Layer == "Weed boxes"
			if !frame && hole[p] < 0 {
				hole[i] = p
			}
		}
	}
	return hole
}

func childrenOf(t *tree, i int) []int {
	var out []int
	for j, anc := range t.ancestors {
		if t.depth[j] == t.depth[i]+1 {
			for _, a := range anc {
				if a == i {
					out = append(out, j)
					break
				}
			}
		}
	}
	return out
}

func orientRect(r geom.Rect, t geom.Transform) geom.Rect {
	out := geom.EmptyRect()
	for _, c := range []geom.Pt{r.Min, r.Max, {X: r.Min.X, Y: r.Max.Y}, {X: r.Max.X, Y: r.Min.Y}} {
		out.AddPt(t.Apply(c))
	}
	return out
}

// orient: scale, mirroring and rotation about the origin (placement fixes position).
func orient(o Options, sx, sy float64) geom.Transform {
	t := geom.Transform{sx, 0, 0, sy, 0, 0}
	if o.MirrorX {
		t = t.Then(geom.Transform{-1, 0, 0, 1, 0, 0})
	}
	if o.MirrorY {
		t = t.Then(geom.Transform{1, 0, 0, -1, 0, 0})
	}
	switch ((o.Rotate % 360) + 360) % 360 {
	case 90:
		t = t.Then(geom.Transform{0, 1, -1, 0, 0, 0})
	case 180:
		t = t.Then(geom.Transform{-1, 0, 0, -1, 0, 0})
	case 270:
		t = t.Then(geom.Transform{0, -1, 1, 0, 0, 0})
	}
	return t
}

// ---------- containment ----------

type tree struct {
	depth     []int
	ancestors [][]int // indexes of closed paths that contain this one
}

func buildTree(items []Item) *tree {
	n := len(items)
	t := &tree{depth: make([]int, n), ancestors: make([][]int, n)}
	bounds := make([]geom.Rect, n)
	for i, it := range items {
		bounds[i] = geom.Poly{Pts: it.Pts}.Bounds()
	}
	for i := range items {
		probe := probePoint(items[i].Pts)
		for j := range items {
			if i == j || !items[j].Closed {
				continue
			}
			if !bounds[j].Contains(bounds[i]) {
				continue
			}
			if bounds[j] == bounds[i] && j > i {
				continue // identical boxes: avoid mutual containment
			}
			if (geom.Poly{Pts: items[j].Pts, Closed: true}).Inside(probe) {
				t.ancestors[i] = append(t.ancestors[i], j)
			}
		}
		t.depth[i] = len(t.ancestors[i])
	}
	return t
}

// probePoint: a point on the path that is unlikely to sit on another path's
// outline (middle of the first longer segment).
func probePoint(pts []geom.Pt) geom.Pt {
	for i := 1; i < len(pts); i++ {
		if pts[i].Dist(pts[i-1]) > 0.01 {
			return geom.Pt{(pts[i].X + pts[i-1].X) / 2, (pts[i].Y + pts[i-1].Y) / 2}
		}
	}
	return pts[0]
}

// ---------- order ----------

func order(items []Item, t *tree, mode string, start geom.Pt) ([]Item, geom.Pt) {
	if len(items) == 0 {
		return nil, start
	}
	out := make([]Item, 0, len(items))
	pos := start
	if mode == "file" {
		for _, it := range items {
			out = append(out, it)
			pos = endOf(it)
		}
		return out, pos
	}
	// remaining descendants per path (for inside-first)
	pending := make([]int, len(items))
	if mode == "inside" && t != nil {
		for i := range items {
			for _, a := range t.ancestors[i] {
				pending[a]++
			}
		}
	}
	done := make([]bool, len(items))
	for k := 0; k < len(items); k++ {
		best, bestD, bestRev, bestStart := -1, math.Inf(1), false, 0
		for i, it := range items {
			if done[i] || pending[i] > 0 {
				continue
			}
			if it.Closed {
				j, d := nearestVertex(it.Pts, pos)
				if d < bestD {
					best, bestD, bestRev, bestStart = i, d, false, j
				}
			} else {
				d0 := pos.Dist(it.Pts[0])
				d1 := pos.Dist(it.Pts[len(it.Pts)-1])
				if d0 < bestD {
					best, bestD, bestRev, bestStart = i, d0, false, 0
				}
				if d1 < bestD {
					best, bestD, bestRev, bestStart = i, d1, true, 0
				}
			}
		}
		if best < 0 { // safety: cycles should not happen
			for i := range items {
				if !done[i] {
					best = i
					break
				}
			}
		}
		done[best] = true
		if mode == "inside" && t != nil {
			for _, a := range t.ancestors[best] {
				pending[a]--
			}
		}
		it := items[best]
		pts := append([]geom.Pt(nil), it.Pts...)
		if it.Closed && bestStart > 0 {
			pts = append(pts[bestStart:], pts[:bestStart]...)
		}
		if bestRev {
			for a, b := 0, len(pts)-1; a < b; a, b = a+1, b-1 {
				pts[a], pts[b] = pts[b], pts[a]
			}
		}
		it.Pts = pts
		out = append(out, it)
		pos = endOf(it)
	}
	return out, pos
}

func endOf(it Item) geom.Pt {
	if it.Closed {
		return it.Pts[0]
	}
	return it.Pts[len(it.Pts)-1]
}

func nearestVertex(pts []geom.Pt, p geom.Pt) (int, float64) {
	bi, bd := 0, math.Inf(1)
	for i, q := range pts {
		if d := q.Dist(p); d < bd {
			bi, bd = i, d
		}
	}
	return bi, bd
}

// overcut: after closing, keep cutting along the start of the path for d.
func overcut(pts []geom.Pt, d float64) []geom.Pt {
	out := append([]geom.Pt(nil), pts...)
	out = append(out, pts[0])
	left := d
	for i := 1; i < len(pts) && left > 0; i++ {
		a, b := pts[i-1], pts[i]
		s := a.Dist(b)
		if s >= left {
			t := left / s
			out = append(out, geom.Pt{a.X + (b.X-a.X)*t, a.Y + (b.Y-a.Y)*t})
			return out
		}
		out = append(out, b)
		left -= s
	}
	return out
}

// ---------- weeding ----------

func weeding(cuts []Item, t *tree, hole []int, w Weed) []Item {
	var out []Item
	if len(cuts) == 0 {
		return nil
	}
	job := geom.EmptyRect()
	var obstacles []geom.Poly
	for _, c := range cuts {
		p := geom.Poly{Pts: c.Pts, Closed: c.Closed}
		job.AddRect(p.Bounds())
		obstacles = append(obstacles, p)
	}
	cl := w.Clearance
	if cl <= 0 {
		cl = 0.1
	}
	frame := job.Grow(math.Max(w.BorderMargin, cl*2))

	// inside counters
	if w.Inside {
		for i, c := range cuts {
			if !c.Closed || hole[i] < 0 {
				continue
			}
			hole := geom.Poly{Pts: c.Pts, Closed: true}
			if math.Abs(hole.Area()) < w.InsideMin {
				continue
			}
			// shapes inside this counter
			var inner []geom.Poly
			for j := range cuts {
				for _, a := range t.ancestors[j] {
					if a == i {
						inner = append(inner, obstacles[j])
						break
					}
				}
			}
			hb := hole.Bounds()
			horizontal := hb.W() >= hb.H()
			for _, seg := range insideLine(hole, inner, horizontal, cl) {
				out = append(out, Item{Pts: seg, Kind: "inside"})
			}
		}
	}

	// a box around each separate object
	if w.Boxes {
		var boxes []geom.Rect
		for i, c := range cuts {
			if hole[i] >= 0 || c.Layer == "Weed boxes" {
				continue
			}
			boxes = append(boxes, geom.Poly{Pts: c.Pts}.Bounds().Grow(w.BoxMargin))
		}
		boxes = mergeBoxes(boxes)
		if len(boxes) > 1 || !w.Border {
			for _, b := range boxes {
				out = append(out, rectItem(b, "box"))
			}
		}
		for _, b := range boxes {
			frame.AddRect(b.Grow(cl))
		}
	}

	// weed lines across the job, from the frame to the shapes
	if w.Lines != "" && w.LineSpacing > 0 {
		if w.Lines == "vertical" || w.Lines == "both" {
			for _, x := range linePositions(frame.Min.X, frame.Max.X, w.LineSpacing, func(x float64) float64 {
				return blocked(obstacles, x, false, cl, frame.Min.Y, frame.Max.Y)
			}) {
				for _, iv := range freeSegments(obstacles, x, false, cl, frame.Min.Y, frame.Max.Y) {
					out = append(out, Item{Pts: []geom.Pt{{x, iv[0]}, {x, iv[1]}}, Kind: "line"})
				}
			}
		}
		if w.Lines == "horizontal" || w.Lines == "both" {
			for _, y := range linePositions(frame.Min.Y, frame.Max.Y, w.LineSpacing, func(y float64) float64 {
				return blocked(obstacles, y, true, cl, frame.Min.X, frame.Max.X)
			}) {
				for _, iv := range freeSegments(obstacles, y, true, cl, frame.Min.X, frame.Max.X) {
					out = append(out, Item{Pts: []geom.Pt{{iv[0], y}, {iv[1], y}}, Kind: "line"})
				}
			}
		}
	}

	if w.Border {
		out = append(out, rectItem(job.Grow(w.BorderMargin), "border"))
	}
	return out
}

func rectItem(r geom.Rect, kind string) Item {
	return Item{Pts: []geom.Pt{r.Min, {r.Max.X, r.Min.Y}, r.Max, {r.Min.X, r.Max.Y}}, Closed: true, Kind: kind}
}

func mergeBoxes(bs []geom.Rect) []geom.Rect {
	for changed := true; changed; {
		changed = false
		for i := 0; i < len(bs) && !changed; i++ {
			for j := i + 1; j < len(bs); j++ {
				if bs[i].Overlaps(bs[j]) {
					bs[i].AddRect(bs[j])
					bs = append(bs[:j], bs[j+1:]...)
					changed = true
					break
				}
			}
		}
	}
	return bs
}

// linePositions spreads lines every `spacing` and nudges each one (up to a
// third of the spacing) to where it runs into the fewest shapes.
func linePositions(a, b, spacing float64, cost func(float64) float64) []float64 {
	var out []float64
	n := int(math.Floor((b - a) / spacing))
	if n < 1 {
		n = 1
	}
	step := (b - a) / float64(n+1) // evenly spread, never wider than asked
	for k := 1; k <= n; k++ {
		c := a + step*float64(k)
		best, bestCost := c, cost(c)
		span := step / 3
		for d := -span; d <= span; d += math.Max(0.02, span/25) {
			if x := c + d; x > a && x < b {
				if v := cost(x); v < bestCost-1e-9 {
					best, bestCost = x, v
				}
			}
		}
		out = append(out, best)
	}
	return out
}

// intervals along a line (vertical at x=c, or horizontal at y=c) that lie
// inside or near the obstacles.
func obstacleIntervals(obs []geom.Poly, c float64, horizontal bool, cl float64) [][2]float64 {
	var iv [][2]float64
	for _, p := range obs {
		b := p.Bounds()
		lo, hi := b.Min.X, b.Max.X
		if horizontal {
			lo, hi = b.Min.Y, b.Max.Y
		}
		if c < lo-cl || c > hi+cl {
			continue
		}
		hit := false
		for _, s := range []float64{c - cl, c, c + cl} {
			var xs []float64
			if !p.Closed {
				continue
			}
			if horizontal {
				xs = p.CrossX(s)
			} else {
				xs = p.CrossY(s)
			}
			sort.Float64s(xs)
			for k := 0; k+1 < len(xs); k += 2 {
				iv = append(iv, [2]float64{xs[k] - cl, xs[k+1] + cl})
				hit = true
			}
		}
		if !hit {
			// open paths, or a closed path only grazed: block its whole extent
			if horizontal {
				iv = append(iv, [2]float64{b.Min.X - cl, b.Max.X + cl})
			} else {
				iv = append(iv, [2]float64{b.Min.Y - cl, b.Max.Y + cl})
			}
		}
	}
	sort.Slice(iv, func(i, j int) bool { return iv[i][0] < iv[j][0] })
	var merged [][2]float64
	for _, v := range iv {
		if n := len(merged); n > 0 && v[0] <= merged[n-1][1] {
			merged[n-1][1] = math.Max(merged[n-1][1], v[1])
		} else {
			merged = append(merged, v)
		}
	}
	return merged
}

func blocked(obs []geom.Poly, c float64, horizontal bool, cl, a, b float64) float64 {
	s := 0.0
	for _, v := range obstacleIntervals(obs, c, horizontal, cl) {
		s += math.Max(0, math.Min(b, v[1])-math.Max(a, v[0]))
	}
	return s
}

func freeSegments(obs []geom.Poly, c float64, horizontal bool, cl, a, b float64) [][2]float64 {
	var out [][2]float64
	pos := a
	for _, v := range obstacleIntervals(obs, c, horizontal, cl) {
		if v[0] > pos {
			out = append(out, [2]float64{pos, math.Min(v[0], b)})
		}
		pos = math.Max(pos, v[1])
		if pos >= b {
			break
		}
	}
	if pos < b {
		out = append(out, [2]float64{pos, b})
	}
	var keep [][2]float64
	for _, s := range out {
		if s[1]-s[0] >= 0.15 {
			keep = append(keep, s)
		}
	}
	return keep
}

// insideLine: a weed line across a large counter, kept clear of the
// counter's edge and of anything inside it.
func insideLine(hole geom.Poly, inner []geom.Poly, horizontal bool, cl float64) [][]geom.Pt {
	b := hole.Bounds()
	c := b.Center().Y
	if !horizontal {
		c = b.Center().X
	}
	var xs []float64
	if horizontal {
		xs = hole.CrossX(c)
	} else {
		xs = hole.CrossY(c)
	}
	sort.Float64s(xs)
	var out [][]geom.Pt
	for k := 0; k+1 < len(xs); k += 2 {
		a, e := xs[k]+cl, xs[k+1]-cl
		if e-a < 0.2 {
			continue
		}
		for _, s := range freeSegments(inner, c, horizontal, cl, a, e) {
			if horizontal {
				out = append(out, []geom.Pt{{s[0], c}, {s[1], c}})
			} else {
				out = append(out, []geom.Pt{{c, s[0]}, {c, s[1]}})
			}
		}
	}
	return out
}

// ---------- duplicate cut lines ----------

// markDuplicates flags cut lines that lie on top of an earlier one (same
// shape, same place, within 0.01" — start point and direction may differ).
func markDuplicates(cuts []Item) []int {
	const tol = 0.01
	type key struct{ x0, y0, x1, y1 int }
	k := func(r geom.Rect) key {
		q := func(v float64) int { return int(math.Round(v / 0.02)) }
		return key{q(r.Min.X), q(r.Min.Y), q(r.Max.X), q(r.Max.Y)}
	}
	buckets := map[key][]int{}
	var dups []int
	bounds := make([]geom.Rect, len(cuts))
	for i := range cuts {
		bounds[i] = geom.Poly{Pts: cuts[i].Pts}.Bounds()
	}
	for i := range cuts {
		kb := k(bounds[i])
		found := false
		// look in neighbouring buckets too (rounding edges)
		for dx0 := -1; dx0 <= 1 && !found; dx0++ {
			for dy0 := -1; dy0 <= 1 && !found; dy0++ {
				for dx1 := -1; dx1 <= 1 && !found; dx1++ {
					for dy1 := -1; dy1 <= 1 && !found; dy1++ {
						for _, j := range buckets[key{kb.x0 + dx0, kb.y0 + dy0, kb.x1 + dx1, kb.y1 + dy1}] {
							if cuts[j].Closed == cuts[i].Closed && sameLine(cuts[i], cuts[j], tol) {
								found = true
								break
							}
						}
					}
				}
			}
		}
		if found {
			cuts[i].Dup = true
			dups = append(dups, cuts[i].Src)
			continue
		}
		buckets[kb] = append(buckets[kb], i)
	}
	return dups
}

func sameLine(a, b Item, tol float64) bool {
	return onLine(a, b, tol) && onLine(b, a, tol)
}

// onLine: every (sampled) point of a lies within tol of b's line.
func onLine(a, b Item, tol float64) bool {
	step := max(1, len(a.Pts)/60)
	for i := 0; i < len(a.Pts); i += step {
		if distToLine(a.Pts[i], b) > tol {
			return false
		}
	}
	return true
}

func distToLine(p geom.Pt, it Item) float64 {
	best := math.Inf(1)
	n := len(it.Pts)
	segs := n - 1
	if it.Closed {
		segs = n
	}
	for i := 0; i < segs; i++ {
		a, b := it.Pts[i], it.Pts[(i+1)%n]
		if d := segDist(p, a, b); d < best {
			best = d
			if best == 0 {
				break
			}
		}
	}
	return best
}

func segDist(p, a, b geom.Pt) float64 {
	dx, dy := b.X-a.X, b.Y-a.Y
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return p.Dist(a)
	}
	t := math.Max(0, math.Min(1, ((p.X-a.X)*dx+(p.Y-a.Y)*dy)/l2))
	return p.Dist(geom.Pt{X: a.X + t*dx, Y: a.Y + t*dy})
}

// SplitRegCopies: a mark job with copies, one plan per copy (first copy at
// the origin first), each in its own marks' frame — the cutter reads each
// copy's marks and cuts it before going on to the next.
func SplitRegCopies(p *Plan) []*Plan {
	if p.RegJob == nil || p.RegCopies < 2 || p.RegStep <= 0 {
		return []*Plan{p}
	}
	out := make([]*Plan, p.RegCopies)
	for k := range out {
		cp := *p
		cp.Items = nil
		out[k] = &cp
	}
	for _, it := range p.Items {
		b := geom.Poly{Pts: it.Pts}.Bounds()
		k := int(math.Floor((b.Min.Y + b.Max.Y) / 2 / p.RegStep))
		k = max(0, min(p.RegCopies-1, k))
		dy := float64(k) * p.RegStep
		c := it
		c.Pts = make([]geom.Pt, len(it.Pts))
		for i, q := range it.Pts {
			c.Pts[i] = geom.Pt{X: q.X, Y: q.Y - dy}
		}
		out[k].Items = append(out[k].Items, c)
	}
	return out
}
