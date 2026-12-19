package importer

import (
	"fmt"
	"math"
	"strings"

	"graphteccutter/internal/doc"
	"graphteccutter/internal/geom"
)

// Flattening tolerance for curves, in inches.
const flatTol = 0.0025 // at most 0.06 mm for big curves; small curves get finer (geom.CubicTol)

// ReadPDF reads an Illustrator (.ai, PDF compatible) or PDF file.
// Every painted path (filled or stroked) becomes a cut path, the way
// Cutting Master 3 treats artwork. Layers come from a spot colour
// (CutContour …) if there is one, else from the Illustrator layer.
// Cutting Master 3's "GC Reg…" layers hold registration marks.
func ReadPDF(name string, data []byte, format string) (*doc.Doc, error) {
	f, err := parsePDF(data)
	if err != nil {
		return nil, err
	}
	page := f.firstPage()
	if page == nil {
		return nil, fmt.Errorf("no page found in the file")
	}
	d := &doc.Doc{Name: name, Format: format, Info: map[string]string{}}
	mb := f.inherited(page, "MediaBox")
	box := geom.Rect{Min: geom.Pt{0, 0}, Max: geom.Pt{612, 792}}
	if a, ok := f.resolve(mb).(pArray); ok && len(a) == 4 {
		box = geom.Rect{Min: geom.Pt{num(f.resolve(a[0])), num(f.resolve(a[1]))}, Max: geom.Pt{num(f.resolve(a[2])), num(f.resolve(a[3]))}}
	}
	d.Page = geom.Rect{Max: geom.Pt{(box.Max.X - box.Min.X) / 72, (box.Max.Y - box.Min.Y) / 72}}
	// user space (points) -> inches, origin at the page's lower-left
	base := geom.Transform{1.0 / 72, 0, 0, 1.0 / 72, -box.Min.X / 72, -box.Min.Y / 72}

	in := &interp{f: f, d: d, markLayers: map[string]bool{}, seen: map[string]bool{}}
	// Layer names from the optional-content groups (all of them, so empty
	// Cutting Master layers still show their settings).
	if root := f.catalog(); root != nil {
		if ocp := f.dict(root["OCProperties"]); ocp != nil {
			if arr, ok := f.resolve(ocp["OCGs"]).(pArray); ok {
				for _, o := range arr {
					if od := f.dict(o); od != nil {
						if n, ok := f.resolve(od["Name"]).(pString); ok {
							nm := pdfText(n)
							if strings.HasPrefix(nm, "GC Reg") {
								in.markLayers[nm] = true
								d.Info["Cutting Master marks"] = strings.TrimSpace(d.Info["Cutting Master marks"] + " " + nm)
							} else if strings.HasPrefix(nm, "GC CM3") {
								d.Info["Cutting Master 3"] = "prepared in Cutting Master 3"
							}
						}
					}
				}
			}
		}
	}
	res := f.dict(f.inherited(page, "Resources"))
	content := f.pageContent(page)
	in.run(content, res, base, 0)

	if in.text {
		d.Warnings = append(d.Warnings, "The file has live text — it is not cut. In Illustrator use Type → Create Outlines first.")
	}
	if in.images {
		d.Warnings = append(d.Warnings, "Images in the file are ignored (only vector lines are cut).")
	}
	d.Finish(in.markLayers)
	if len(d.Paths) == 0 && len(d.Marks) == 0 {
		return nil, fmt.Errorf("no vector paths found in the file")
	}
	return d, nil
}

func (f *pdfFile) catalog() pDict {
	for _, v := range f.objs {
		if d := f.dict(v); d != nil && d["Type"] == pName("Catalog") {
			return d
		}
	}
	return nil
}

func (f *pdfFile) firstPage() pDict {
	if root := f.catalog(); root != nil {
		if p := f.walkPages(f.dict(root["Pages"]), 0); p != nil {
			return p
		}
	}
	best := -1
	for k, v := range f.objs {
		if d := f.dict(v); d != nil && d["Type"] == pName("Page") && (best < 0 || k < best) {
			best = k
		}
	}
	if best >= 0 {
		return f.dict(f.objs[best])
	}
	return nil
}

func (f *pdfFile) walkPages(n pDict, depth int) pDict {
	if n == nil || depth > 20 {
		return nil
	}
	if n["Type"] == pName("Page") {
		return n
	}
	if kids, ok := f.resolve(n["Kids"]).(pArray); ok {
		for _, k := range kids {
			kd := f.dict(k)
			if kd == nil {
				continue
			}
			if kd["Parent"] == nil {
				kd["Parent"] = n // remember for inherited lookups
			}
			if p := f.walkPages(kd, depth+1); p != nil {
				return p
			}
		}
	}
	return nil
}

func (f *pdfFile) inherited(page pDict, key string) any {
	for d, i := page, 0; d != nil && i < 20; i++ {
		if v, ok := d[key]; ok {
			return v
		}
		switch p := d["Parent"].(type) {
		case pDict:
			d = p
		default:
			d = f.dict(p)
		}
	}
	return nil
}

func (f *pdfFile) pageContent(page pDict) []byte {
	var out []byte
	add := func(v any) {
		if s, ok := f.resolve(v).(*pStream); ok {
			if b, err := f.decode(s); err == nil {
				out = append(out, b...)
				out = append(out, '\n')
			}
		}
	}
	switch c := f.resolve(page["Contents"]).(type) {
	case pArray:
		for _, x := range c {
			add(x)
		}
	default:
		add(page["Contents"])
	}
	return out
}

func pdfText(s pString) string {
	b := []byte(s)
	if len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF { // UTF-16BE
		var r []rune
		for i := 2; i+1 < len(b); i += 2 {
			r = append(r, rune(int(b[i])<<8|int(b[i+1])))
		}
		return string(r)
	}
	return string(b)
}

// ---------- content stream interpreter ----------

type gstate struct {
	ctm        geom.Transform
	fill, strk string // display colour
	fillSpot   string
	strkSpot   string
	fillCS     string
	strkCS     string
	lineW      float64 // in user space
}

type interp struct {
	f          *pdfFile
	d          *doc.Doc
	markLayers map[string]bool
	seen       map[string]bool
	text       bool
	images     bool
}

type subpath struct {
	pts    []geom.Pt
	closed bool
}

func (in *interp) run(content []byte, res pDict, ctm geom.Transform, depth int) {
	if depth > 8 {
		return
	}
	lx := &lexer{b: content}
	gs := gstate{ctm: ctm, fill: "#000000", strk: "#000000", lineW: 1}
	var stack []gstate
	var ops []any
	var subs []subpath
	var cur *subpath
	var curPt, startPt geom.Pt
	var layerStack []string

	layer := func() string {
		for i := len(layerStack) - 1; i >= 0; i-- {
			if layerStack[i] != "" {
				return layerStack[i]
			}
		}
		return ""
	}
	nums := func(n int) []float64 {
		if len(ops) < n {
			return nil
		}
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			out[i] = num(ops[len(ops)-n+i])
		}
		return out
	}
	tp := func(x, y float64) geom.Pt { return gs.ctm.Apply(geom.Pt{x, y}) }
	moveTo := func(p geom.Pt) {
		subs = append(subs, subpath{pts: []geom.Pt{p}})
		cur = &subs[len(subs)-1]
		curPt, startPt = p, p
	}
	lineTo := func(p geom.Pt) {
		if cur == nil {
			moveTo(curPt)
		}
		cur.pts = append(cur.pts, p)
		curPt = p
	}
	paint := func(fill, stroke, closeAll bool) {
		if fill || stroke {
			in.emit(subs, gs, layer(), fill, stroke, closeAll)
		}
		subs = subs[:0]
		cur = nil
	}

	for {
		t, err := lx.token()
		if err != nil {
			break
		}
		op, isOp := t.(pOp)
		if !isOp || op == "[" || op == "<<" {
			v, _ := lx.finish(t)
			ops = append(ops, v)
			continue
		}
		switch op {
		case "q":
			stack = append(stack, gs)
		case "Q":
			if len(stack) > 0 {
				gs = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			}
		case "cm":
			if v := nums(6); v != nil {
				gs.ctm = geom.Transform{v[0], v[1], v[2], v[3], v[4], v[5]}.Then(gs.ctm)
			}
		case "m":
			if v := nums(2); v != nil {
				moveTo(tp(v[0], v[1]))
			}
		case "l":
			if v := nums(2); v != nil {
				lineTo(tp(v[0], v[1]))
			}
		case "c", "v", "y":
			var p1, p2, p3 geom.Pt
			if op == "c" {
				v := nums(6)
				if v == nil {
					break
				}
				p1, p2, p3 = tp(v[0], v[1]), tp(v[2], v[3]), tp(v[4], v[5])
			} else {
				v := nums(4)
				if v == nil {
					break
				}
				if op == "v" {
					p1, p2, p3 = curPt, tp(v[0], v[1]), tp(v[2], v[3])
				} else {
					p1, p2, p3 = tp(v[0], v[1]), tp(v[2], v[3]), tp(v[2], v[3])
				}
			}
			if cur == nil {
				moveTo(curPt)
			}
			cur.pts = geom.Cubic(curPt, p1, p2, p3, geom.CubicTol(curPt, p1, p2, p3, flatTol), cur.pts)
			curPt = p3
		case "h":
			if cur != nil {
				cur.closed = true
				curPt = startPt
			}
		case "re":
			if v := nums(4); v != nil {
				x, y, w, h := v[0], v[1], v[2], v[3]
				moveTo(tp(x, y))
				lineTo(tp(x+w, y))
				lineTo(tp(x+w, y+h))
				lineTo(tp(x, y+h))
				cur.closed = true
				curPt = startPt
			}
		case "S":
			paint(false, true, false)
		case "s":
			paint(false, true, true)
		case "f", "F", "f*":
			paint(true, false, true)
		case "B", "B*":
			paint(true, true, true)
		case "b", "b*":
			paint(true, true, true)
		case "n":
			paint(false, false, false)
		case "w":
			if v := nums(1); v != nil {
				gs.lineW = v[0]
			}
		case "W", "W*":
			// clipping: the path is ended by the following n (not drawn)
		case "g":
			if v := nums(1); v != nil {
				gs.fill, gs.fillSpot, gs.fillCS = gray(v[0]), "", "DeviceGray"
			}
		case "G":
			if v := nums(1); v != nil {
				gs.strk, gs.strkSpot, gs.strkCS = gray(v[0]), "", "DeviceGray"
			}
		case "rg":
			if v := nums(3); v != nil {
				gs.fill, gs.fillSpot, gs.fillCS = rgbHex(v[0], v[1], v[2]), "", "DeviceRGB"
			}
		case "RG":
			if v := nums(3); v != nil {
				gs.strk, gs.strkSpot, gs.strkCS = rgbHex(v[0], v[1], v[2]), "", "DeviceRGB"
			}
		case "k":
			if v := nums(4); v != nil {
				gs.fill, gs.fillSpot, gs.fillCS = cmykHex(v[0], v[1], v[2], v[3]), "", "DeviceCMYK"
			}
		case "K":
			if v := nums(4); v != nil {
				gs.strk, gs.strkSpot, gs.strkCS = cmykHex(v[0], v[1], v[2], v[3]), "", "DeviceCMYK"
			}
		case "cs", "CS":
			if len(ops) > 0 {
				if n, ok := ops[len(ops)-1].(pName); ok {
					spot := in.spotName(res, string(n))
					if op == "cs" {
						gs.fillCS, gs.fillSpot = string(n), spot
					} else {
						gs.strkCS, gs.strkSpot = string(n), spot
					}
				}
			}
		case "sc", "scn", "SC", "SCN":
			var vals []float64
			for _, o := range ops {
				if x, ok := o.(float64); ok {
					vals = append(vals, x)
				}
			}
			c := ""
			switch len(vals) {
			case 1:
				c = gray(vals[0])
			case 3:
				c = rgbHex(vals[0], vals[1], vals[2])
			case 4:
				c = cmykHex(vals[0], vals[1], vals[2], vals[3])
			}
			if c != "" {
				if op == "sc" || op == "scn" {
					gs.fill = c
					if gs.fillSpot != "" {
						gs.fill = "#ec4899"
					}
				} else {
					gs.strk = c
					if gs.strkSpot != "" {
						gs.strk = "#ec4899"
					}
				}
			}
		case "BDC", "BMC":
			name := ""
			if op == "BDC" && len(ops) >= 2 {
				name = in.ocName(res, ops[len(ops)-1])
			}
			layerStack = append(layerStack, name)
		case "EMC":
			if len(layerStack) > 0 {
				layerStack = layerStack[:len(layerStack)-1]
			}
		case "Do":
			if len(ops) > 0 {
				if n, ok := ops[len(ops)-1].(pName); ok {
					in.doXObject(res, string(n), gs.ctm, depth)
				}
			}
		case "Tj", "TJ", "'", "\"":
			in.text = true
		case "BI":
			in.images = true
			// skip inline image data up to "EI"
			for lx.p < len(lx.b) {
				if lx.hasPrefix("ID") && lx.p+2 < len(lx.b) && isWS(lx.b[lx.p+2]) {
					lx.p += 3
					for lx.p+2 < len(lx.b) {
						if isWS(lx.b[lx.p]) && lx.b[lx.p+1] == 'E' && lx.b[lx.p+2] == 'I' && (lx.p+3 >= len(lx.b) || isWS(lx.b[lx.p+3])) {
							lx.p += 3
							break
						}
						lx.p++
					}
					break
				}
				lx.p++
			}
		}
		ops = ops[:0]
	}
}

func gray(g float64) string { return rgbHex(g, g, g) }
func rgbHex(r, g, b float64) string {
	c := func(v float64) int { return int(math.Round(math.Max(0, math.Min(1, v)) * 255)) }
	return fmt.Sprintf("#%02x%02x%02x", c(r), c(g), c(b))
}
func cmykHex(c, m, y, k float64) string {
	return rgbHex((1-c)*(1-k), (1-m)*(1-k), (1-y)*(1-k))
}

func (in *interp) spotName(res pDict, cs string) string {
	if res == nil {
		return ""
	}
	csd := in.f.dict(res["ColorSpace"])
	if csd == nil {
		return ""
	}
	arr, ok := in.f.resolve(csd[cs]).(pArray)
	if !ok || len(arr) < 2 {
		return ""
	}
	kind, _ := in.f.resolve(arr[0]).(pName)
	switch kind {
	case "Separation":
		if n, ok := in.f.resolve(arr[1]).(pName); ok && n != "All" && n != "None" {
			return string(n)
		}
	case "DeviceN":
		if names, ok := in.f.resolve(arr[1]).(pArray); ok && len(names) == 1 {
			if n, ok := in.f.resolve(names[0]).(pName); ok {
				return string(n)
			}
		}
	}
	return ""
}

func (in *interp) ocName(res pDict, prop any) string {
	var pd pDict
	switch p := prop.(type) {
	case pName:
		if res != nil {
			if props := in.f.dict(res["Properties"]); props != nil {
				pd = in.f.dict(props[string(p)])
			}
		}
	case pDict:
		pd = p
	}
	if pd == nil {
		return ""
	}
	if n, ok := in.f.resolve(pd["Name"]).(pString); ok {
		return pdfText(n)
	}
	if n, ok := in.f.resolve(pd["Title"]).(pString); ok {
		return pdfText(n)
	}
	return ""
}

func (in *interp) doXObject(res pDict, name string, ctm geom.Transform, depth int) {
	if res == nil {
		return
	}
	xo := in.f.dict(res["XObject"])
	if xo == nil {
		return
	}
	s, ok := in.f.resolve(xo[name]).(*pStream)
	if !ok {
		return
	}
	switch s.Dict["Subtype"] {
	case pName("Image"):
		in.images = true
	case pName("Form"):
		m := geom.Identity
		if a, ok := in.f.resolve(s.Dict["Matrix"]).(pArray); ok && len(a) == 6 {
			for i := 0; i < 6; i++ {
				m[i] = num(in.f.resolve(a[i]))
			}
		}
		b, err := in.f.decode(s)
		if err != nil {
			return
		}
		r := in.f.dict(s.Dict["Resources"])
		if r == nil {
			r = res
		}
		in.run(b, r, m.Then(ctm), depth+1)
	}
}

func (in *interp) emit(subs []subpath, gs gstate, layer string, fill, stroke, closeAll bool) {
	spot := ""
	color := gs.fill
	if stroke && !fill {
		color = gs.strk
		spot = gs.strkSpot
	} else {
		spot = gs.fillSpot
		if spot == "" && stroke {
			spot = gs.strkSpot
		}
	}
	isMark := in.markLayers[layer]
	name := layer
	if spot != "" {
		name = spot
	}
	if name == "" {
		name = "Default"
	}
	for _, s := range subs {
		pts := s.pts
		if len(pts) < 2 {
			continue
		}
		closed := s.closed || closeAll || pts[0].Near(pts[len(pts)-1], 0.0005)
		if closed && len(pts) > 2 && pts[0].Near(pts[len(pts)-1], 0.0005) {
			pts = pts[:len(pts)-1]
		}
		pts = geom.Simplify(pts, 0.00002)
		if len(pts) < 2 || (closed && len(pts) < 3) {
			continue
		}
		poly := geom.Poly{Pts: pts, Closed: closed}
		if isMark {
			b := poly.Bounds()
			in.d.Marks = append(in.d.Marks, doc.Mark{At: b.Center(), Box: b, Kind: "cm3", Layer: layer, Poly: pts})
			continue
		}
		m := gs.ctm
		width := gs.lineW * math.Sqrt(math.Abs(m[0]*m[3]-m[1]*m[2]))
		in.d.Paths = append(in.d.Paths, doc.Path{Poly: poly, Layer: name, Color: color, Fill: fill, Stroke: stroke && !fill, Width: width})
	}
}
