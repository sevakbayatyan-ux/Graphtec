package app

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"graphteccutter/internal/doc"
	"graphteccutter/internal/geom"
)

const undoSteps = 50

// editBody: ids are drawing path indexes ("src" in the plan). Moves and
// transforms are given in screen coordinates (what the operator sees).
type editBody struct {
	Op    string      `json:"op"` // move, transform, delete, duplicate, undo, redo, deletedups, keepdups
	IDs   []int       `json:"ids"`
	DX    float64     `json:"dx"`
	DY    float64     `json:"dy"`
	M     *[6]float64 `json:"m"` // screen-space affine for "transform"
	Layer string      `json:"layer"`
	Marks bool        `json:"marks"` // move / transform: the reg marks go with the selection
}

// state is what undo / redo restore: the shapes and the reg marks.
type state struct {
	paths []doc.Path
	marks []doc.Mark
}

func snapshot(d *doc.Doc) state {
	return state{append([]doc.Path(nil), d.Paths...), append([]doc.Mark(nil), d.Marks...)}
}

func restore(d *doc.Doc, s state) { d.Paths, d.Marks = s.paths, s.marks }

func (a *App) hEdit(w http.ResponseWriter, r *http.Request) {
	var b editBody
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		fail(w, err)
		return
	}
	a.mu.Lock()
	j := a.job(a.cur)
	if j == nil {
		a.mu.Unlock()
		fail(w, errors.New("no job open"))
		return
	}
	if a.run.Busy && a.run.JobID == j.ID && !a.run.Waiting {
		a.mu.Unlock()
		fail(w, errors.New("wait until the job has been sent"))
		return
	}
	newIDs, msg, err := a.applyEdit(j, b)
	if err == nil && j.Comb == nil {
		a.memberChanged(j.ID)
	}
	a.mu.Unlock()
	if err != nil {
		fail(w, err)
		return
	}
	if msg != "" {
		a.logf("%s", msg)
	}
	a.changed()
	writeJSON(w, map[string]any{"ok": true, "ids": newIDs})
}

func markLayersOf(d *doc.Doc) map[string]bool {
	m := map[string]bool{}
	for _, l := range d.Layers {
		if l.Marks {
			m[l.Name] = true
		}
	}
	return m
}

// applyEdit runs with a.mu held.
func (a *App) applyEdit(j *Job, b editBody) ([]int, string, error) {
	d := j.Doc
	valid := func() map[int]bool {
		set := map[int]bool{}
		for _, id := range b.IDs {
			if id >= 0 && id < len(d.Paths) {
				set[id] = true
			}
		}
		return set
	}
	push := func() {
		j.undo = append(j.undo, snapshot(d))
		if len(j.undo) > undoSteps {
			j.undo = j.undo[len(j.undo)-undoSteps:]
		}
		j.redo = nil
	}
	finish := func() {
		d.Finish(markLayersOf(d))
		a.rebuild(j)
	}
	// screen -> drawing: undo the placement transform
	toDoc := func(v geom.Transform) geom.Transform {
		f := j.Plan.Place
		return f.Then(v).Then(f.Invert())
	}
	transform := func(set map[int]bool, m geom.Transform) {
		for id := range set {
			p := d.Paths[id]
			pts := make([]geom.Pt, len(p.Pts))
			for i, q := range p.Pts {
				pts[i] = m.Apply(q)
			}
			p.Pts = pts // new slice: undo snapshots keep the old points
			d.Paths[id] = p
		}
		if b.Marks && len(d.Marks) > 0 {
			// marks linked: they move with the job, so the cut stays in line with the print
			ms := make([]doc.Mark, len(d.Marks))
			for i, mk := range d.Marks {
				mk.At = m.Apply(mk.At)
				bx := geom.EmptyRect()
				bx.AddPt(m.Apply(mk.Box.Min))
				bx.AddPt(m.Apply(mk.Box.Max))
				bx.AddPt(m.Apply(geom.Pt{X: mk.Box.Min.X, Y: mk.Box.Max.Y}))
				bx.AddPt(m.Apply(geom.Pt{X: mk.Box.Max.X, Y: mk.Box.Min.Y}))
				mk.Box = bx
				if mk.Poly != nil {
					pp := make([]geom.Pt, len(mk.Poly))
					for i, q := range mk.Poly {
						pp[i] = m.Apply(q)
					}
					mk.Poly = pp
				}
				ms[i] = mk
			}
			d.Marks = ms
		}
	}
	var ids []int
	switch b.Op {
	case "move":
		set := valid()
		if len(set) == 0 {
			return nil, "", errors.New("nothing selected")
		}
		push()
		transform(set, toDoc(geom.Translate(b.DX, b.DY)))
	case "transform":
		set := valid()
		if len(set) == 0 || b.M == nil {
			return nil, "", errors.New("nothing selected")
		}
		push()
		transform(set, toDoc(geom.Transform(*b.M)))
	case "delete":
		set := valid()
		if len(set) == 0 {
			return nil, "", errors.New("nothing selected")
		}
		push()
		var keep []doc.Path
		for i, p := range d.Paths {
			if !set[i] {
				keep = append(keep, p)
			}
		}
		d.Paths = keep
		finish()
		return nil, plural(len(set), "shape") + " deleted", nil
	case "duplicate":
		set := valid()
		if len(set) == 0 {
			return nil, "", errors.New("nothing selected")
		}
		push()
		m := toDoc(geom.Translate(-0.25, 0.25))
		order := make([]int, 0, len(set))
		for id := range set {
			order = append(order, id)
		}
		sort.Ints(order)
		// combined job: a whole job duplicated becomes a piece of its own
		total, picked := map[int]int{}, map[int]int{}
		for i, p := range d.Paths {
			total[p.Part]++
			if set[i] {
				picked[p.Part]++
			}
		}
		newPart := map[int]int{}
		for _, id := range order {
			n := d.Paths[id].Part
			if j.Comb != nil && n > 0 && newPart[n] == 0 && picked[n] == total[n] {
				d.Parts = append(append([]string(nil), d.Parts...), strings.TrimSuffix(d.Parts[n-1], " copy")+" copy")
				j.Comb.PartOf = append(j.Comb.PartOf, j.Comb.PartOf[n-1])
				newPart[n] = len(d.Parts)
			}
		}
		for _, id := range order {
			p := d.Paths[id]
			pts := make([]geom.Pt, len(p.Pts))
			for i, q := range p.Pts {
				pts[i] = m.Apply(q)
			}
			p.Pts = pts
			if n := newPart[p.Part]; n > 0 {
				p.Part = n
			}
			d.Paths = append(d.Paths, p)
			ids = append(ids, len(d.Paths)-1)
		}
	case "undo":
		if len(j.undo) == 0 {
			return nil, "", errors.New("nothing to undo")
		}
		j.redo = append(j.redo, snapshot(d))
		restore(d, j.undo[len(j.undo)-1])
		j.undo = j.undo[:len(j.undo)-1]
		if j.Comb != nil && len(j.undo) == 0 {
			j.Comb.key = "" // back to the automatic layout
			if j.Comb.Stale {
				j.redo = nil
			}
		}
	case "redo":
		if len(j.redo) == 0 {
			return nil, "", errors.New("nothing to redo")
		}
		j.undo = append(j.undo, snapshot(d))
		restore(d, j.redo[len(j.redo)-1])
		j.redo = j.redo[:len(j.redo)-1]
	case "deletedups":
		dups := map[int]bool{}
		for _, id := range j.Plan.Dups {
			dups[id] = true
		}
		if len(dups) == 0 {
			return nil, "", errors.New("no duplicate cut lines")
		}
		push()
		var keep []doc.Path
		for i, p := range d.Paths {
			if !dups[i] {
				keep = append(keep, p)
			}
		}
		d.Paths = keep
		finish()
		return nil, plural(len(dups), "duplicate cut line") + " deleted", nil
	case "box", "boxlines":
		set := valid()
		if len(set) == 0 {
			return nil, "", errors.New("select the text or shapes to box first")
		}
		boxes, short, failed := planBoxes(j, set, b.Op == "boxlines")
		if len(boxes) == 0 {
			return nil, "", errors.New("no room for a box: every box would cross another cut line")
		}
		push()
		inv := j.Plan.Place.Invert()
		for _, r := range boxes {
			// combined job: the box belongs to the job it is drawn around
			part := 0
			for _, it := range j.Plan.Items {
				if it.Src >= 0 && it.Copy == 0 && set[it.Src] && r.Contains(geom.Poly{Pts: it.Pts}.Bounds()) {
					part = it.Part
					break
				}
			}
			c := []geom.Pt{r.Min, {X: r.Max.X, Y: r.Min.Y}, r.Max, {X: r.Min.X, Y: r.Max.Y}}
			for i := range c {
				c[i] = inv.Apply(c[i])
			}
			d.Paths = append(d.Paths, doc.Path{Poly: geom.Poly{Pts: c, Closed: true}, Layer: "Weed boxes", Color: "#f87171", Part: part})
			ids = append(ids, len(d.Paths)-1)
		}
		finish()
		msg := plural(len(boxes), "weed box") + " added"
		if short > 0 {
			msg += " (" + itoa(short) + " with a smaller margin so it does not cross other lines)"
		}
		if failed > 0 {
			msg += " — " + plural(failed, "line") + " left without a box: no room between the other cut lines"
		}
		return ids, msg, nil
	case "keepdups":
		j.DupsKept = true
		j.Rev++
		return nil, "duplicate cut lines kept (they will be cut twice)", nil
	default:
		return nil, "", errors.New("unknown edit " + b.Op)
	}
	finish()
	return ids, "", nil
}

func plural(n int, w string) string {
	if n == 1 {
		return "1 " + w
	}
	if strings.HasSuffix(w, "x") || strings.HasSuffix(w, "s") {
		return itoa(n) + " " + w + "es"
	}
	return itoa(n) + " " + w + "s"
}

func itoa(n int) string { return strconv.Itoa(n) }

// ---------- one-click weed boxes ----------

type seg struct{ a, b geom.Pt }

func segsOf(pts []geom.Pt, closed bool) []seg {
	var out []seg
	for i := 1; i < len(pts); i++ {
		out = append(out, seg{pts[i-1], pts[i]})
	}
	if closed && len(pts) > 2 {
		out = append(out, seg{pts[len(pts)-1], pts[0]})
	}
	return out
}

func cross(p, q, r geom.Pt) float64 { return (q.X-p.X)*(r.Y-p.Y) - (q.Y-p.Y)*(r.X-p.X) }

func segsHit(s1, s2 seg) bool {
	d1, d2 := cross(s2.a, s2.b, s1.a), cross(s2.a, s2.b, s1.b)
	d3, d4 := cross(s1.a, s1.b, s2.a), cross(s1.a, s1.b, s2.b)
	if ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0)) {
		return true
	}
	on := func(p, q, r geom.Pt, d float64) bool {
		return math.Abs(d) < 1e-12 && math.Min(p.X, q.X)-1e-9 <= r.X && r.X <= math.Max(p.X, q.X)+1e-9 && math.Min(p.Y, q.Y)-1e-9 <= r.Y && r.Y <= math.Max(p.Y, q.Y)+1e-9
	}
	return on(s2.a, s2.b, s1.a, d1) || on(s2.a, s2.b, s1.b, d2) || on(s1.a, s1.b, s2.a, d3) || on(s1.a, s1.b, s2.b, d4)
}

type obstacle struct {
	box  geom.Rect
	segs []seg
}

func rectCrosses(r geom.Rect, obs []obstacle) bool {
	edges := segsOf([]geom.Pt{r.Min, {X: r.Max.X, Y: r.Min.Y}, r.Max, {X: r.Min.X, Y: r.Max.Y}}, true)
	for _, o := range obs {
		if !o.box.Overlaps(r.Grow(1e-6)) {
			continue
		}
		// fully inside the box (not crossing) is fine; only crossing counts
		for _, s := range o.segs {
			for _, e := range edges {
				if segsHit(s, e) {
					return true
				}
			}
		}
	}
	return false
}

// planBoxes finds a box around the selection (or one per text line) as
// large as the box margin allows without crossing any other cut line or
// another new box. Screen coordinates. Called with a.mu held.
func planBoxes(j *Job, set map[int]bool, perLine bool) (boxes []geom.Rect, short, failed int) {
	m := j.Opt.Weed.BoxMargin
	if m <= 0 {
		m = 0.125
	}
	type grp struct {
		box geom.Rect
	}
	groups := map[int]*grp{}
	var order []int
	var obs []obstacle
	for _, it := range j.Plan.Items {
		poly := geom.Poly{Pts: it.Pts, Closed: it.Closed}
		if it.Kind == "cut" && it.Copy == 0 && it.Src >= 0 && set[it.Src] {
			g := groups[it.Group]
			if g == nil {
				g = &grp{box: geom.EmptyRect()}
				groups[it.Group] = g
				order = append(order, it.Group)
			}
			g.box.AddRect(poly.Bounds())
			continue
		}
		if it.Kind != "cut" {
			continue // generated weeding is redrawn anyway
		}
		obs = append(obs, obstacle{box: poly.Bounds(), segs: segsOf(it.Pts, it.Closed)})
	}
	var clusters []geom.Rect
	if !perLine {
		all := geom.EmptyRect()
		for _, g := range order {
			all.AddRect(groups[g].box)
		}
		clusters = []geom.Rect{all}
	} else {
		var gb []geom.Rect
		for _, g := range order {
			gb = append(gb, groups[g].box)
		}
		// text lines are long and thin: keep the direction whose lines are
		// the most elongated (rows for normal text, columns for text
		// running up the page, like a book spine)
		rows, rs := lineScore(gb, true)
		cols, cs := lineScore(gb, false)
		clusters = rows
		if cs > rs*1.15 {
			clusters = cols
		}
	}
	for _, c := range clusters {
		done := false
		for mm := m; mm >= 0.01-1e-9; mm -= 0.005 {
			r := c.Grow(mm)
			if rectCrosses(r, obs) {
				continue
			}
			overlap := false
			for _, b := range boxes {
				if b.Overlaps(r) {
					overlap = true
					break
				}
			}
			if overlap {
				continue
			}
			boxes = append(boxes, r)
			if mm < m-1e-9 {
				short++
			}
			obs = append(obs, obstacle{box: r, segs: segsOf([]geom.Pt{r.Min, {X: r.Max.X, Y: r.Min.Y}, r.Max, {X: r.Min.X, Y: r.Max.Y}}, true)})
			done = true
			break
		}
		if !done {
			failed++
		}
	}
	return
}

// clusterLines groups boxes into text lines: rows (shared height band) or
// columns (shared width band, for text running up the page).
func clusterLines(bs []geom.Rect, rows bool) []geom.Rect {
	ls, _ := clusterLinesCov(bs, rows)
	return ls
}

// clusterLinesCov also returns how solid the lines are: the share of each
// line's length covered by its shapes (a real text line ≈ 0.8–1; letters
// from different lines stacked up wrongly ≈ 0.3).
func clusterLinesCov(bs []geom.Rect, rows bool) ([]geom.Rect, float64) {
	lo := func(r geom.Rect) float64 {
		if rows {
			return r.Min.Y
		}
		return r.Min.X
	}
	hi := func(r geom.Rect) float64 {
		if rows {
			return r.Max.Y
		}
		return r.Max.X
	}
	along := func(r geom.Rect) (float64, float64) {
		if rows {
			return r.Min.X, r.Max.X
		}
		return r.Min.Y, r.Max.Y
	}
	idx := make([]int, len(bs))
	for i := range idx {
		idx[i] = i
	}
	// tallest first, so each line starts from its letters, not its dashes
	sort.Slice(idx, func(a, b int) bool {
		ha, hb := hi(bs[idx[a]])-lo(bs[idx[a]]), hi(bs[idx[b]])-lo(bs[idx[b]])
		if math.Abs(ha-hb) > 1e-9 {
			return ha > hb
		}
		return lo(bs[idx[a]]) < lo(bs[idx[b]])
	})
	var out []geom.Rect
	var members [][]geom.Rect
	var coreLo, coreHi []float64 // the band of the line's first (tallest) shape
	for _, i := range idx {
		b := bs[i]
		bl, bh := lo(b), hi(b)
		best, bestOv := -1, 0.0
		for k := range out {
			cl, ch := coreLo[k], coreHi[k]
			ov := math.Min(ch, bh) - math.Max(cl, bl)
			hb, hc := bh-bl, ch-cl
			if ov <= 0 {
				continue
			}
			inside := bl >= cl-0.02*hc && bh <= ch+0.02*hc // thin piece within the line (dash, dot)
			similar := hb >= 0.4*hc && hb <= 2.5*hc && ov >= 0.5*math.Min(hb, hc)
			if (inside || similar) && ov > bestOv {
				best, bestOv = k, ov
			}
		}
		if best >= 0 {
			out[best].AddRect(b)
			members[best] = append(members[best], b)
			continue
		}
		out = append(out, b)
		members = append(members, []geom.Rect{b})
		coreLo = append(coreLo, bl)
		coreHi = append(coreHi, bh)
	}
	// lines in reading order (top line first / leftmost column first)
	order := make([]int, len(out))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return lo(out[order[a]]) > lo(out[order[b]]) })
	o2, m2 := make([]geom.Rect, len(out)), make([][]geom.Rect, len(out))
	for k, i := range order {
		o2[k], m2[k] = out[i], members[i]
	}
	out, members = o2, m2
	// coverage, weighted by line length
	tot, cov := 0.0, 0.0
	for k, line := range out {
		l0, l1 := along(line)
		length := l1 - l0
		if length <= 0 {
			continue
		}
		var iv [][2]float64
		for _, m := range members[k] {
			a, b := along(m)
			iv = append(iv, [2]float64{a, b})
		}
		sort.Slice(iv, func(a, b int) bool { return iv[a][0] < iv[b][0] })
		covered, end := 0.0, math.Inf(-1)
		for _, v := range iv {
			if v[0] > end {
				covered += v[1] - v[0]
				end = v[1]
			} else if v[1] > end {
				covered += v[1] - end
				end = v[1]
			}
		}
		tot += length
		cov += covered
	}
	if tot == 0 {
		return out, 1
	}
	return out, cov / tot
}

// lineScore: how much the clustering looks like real text lines.
func lineScore(bs []geom.Rect, rows bool) ([]geom.Rect, float64) {
	ls, cov := clusterLinesCov(bs, rows)
	return ls, elongation(ls, rows) * cov * cov
}

// elongation: average length/thickness of the lines (weighted by length).
func elongation(lines []geom.Rect, rows bool) float64 {
	sum, w := 0.0, 0.0
	for _, r := range lines {
		long, thick := r.W(), r.H()
		if !rows {
			long, thick = r.H(), r.W()
		}
		if thick <= 1e-6 {
			continue
		}
		sum += long / thick * long
		w += long
	}
	if w == 0 {
		return 0
	}
	return sum / w
}
