package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"strings"

	"graphteccutter/internal/doc"
	"graphteccutter/internal/geom"
	"graphteccutter/internal/plan"
)

// Combined jobs: several open jobs laid out side by side and cut in one run.
// The jobs themselves stay in the list. As long as nothing was moved by hand
// in the combined job it is laid out again whenever one of its jobs, the
// gaps, the weeding or the media width changes.

// comb is what makes a Job a combined one.
type comb struct {
	Members []int  // job IDs, in the order of the list
	PartOf  []int  // Doc.Parts index -> job ID
	key     string // what the layout was made for
	gaps    string // the gaps part of it
	Stale   bool   // a job in it changed after it was arranged by hand
}

const defaultMedia = 54 // FC8600-130: used while the media width is not known

func baseName(n string) string { return strings.TrimSuffix(n, filepath.Ext(n)) }

// byHand: the operator moved or edited something in the combined job.
func (j *Job) byHand() bool { return len(j.undo) > 0 }

// piece is one copy of a job inside a combined job.
type piece struct {
	name  string
	job   int
	paths []doc.Path
	box   geom.Rect
}

func moved(p doc.Path, m geom.Transform) doc.Path {
	pts := make([]geom.Pt, len(p.Pts))
	for i, q := range p.Pts {
		pts[i] = m.Apply(q)
	}
	p.Pts = pts
	return p
}

// pieceOf turns a job, as it is on its own board (size, turn, mirror, layers,
// selection), into a piece.
func pieceOf(m *Job) piece {
	pc := piece{name: baseName(m.Name), job: m.ID, box: geom.EmptyRect()}
	marks := markLayersOf(m.Doc)
	only := map[int]bool{}
	for _, id := range m.Opt.Only {
		only[id] = true
	}
	k := math.Sqrt(math.Abs(m.Plan.Scale * m.Plan.ScaleY))
	for i, p := range m.Doc.Paths {
		if marks[p.Layer] || m.Opt.SelectionOnly && !only[i] {
			continue
		}
		if on, set := m.Opt.Layers[p.Layer]; set && !on {
			continue
		}
		p = moved(p, m.Plan.Place)
		p.Width *= k
		pc.paths = append(pc.paths, p)
		pc.box.AddRect(p.Bounds())
	}
	return pc
}

func (a *App) mediaAcross(o plan.Options) float64 {
	w, _ := a.media()
	if w <= 0 {
		w = defaultMedia
	}
	return w - math.Max(0, o.OffY)
}

// arrange lays the pieces out and returns the paths, the piece number set.
func arrange(ps []piece, o plan.Options, media float64) ([]doc.Path, geom.Rect, error) {
	pad := o.Weed.Pad()
	sizes := make([]plan.Size, len(ps))
	for i, p := range ps {
		sizes[i] = plan.Size{W: p.box.W() + 2*pad, H: p.box.H() + 2*pad}
	}
	spots, _, bad, fits := plan.Nest(sizes, media, o.GapH, o.GapV)
	if !fits {
		return nil, geom.Rect{}, fmt.Errorf("%s does not fit across the media (%.2f in)", ps[bad].name, media)
	}
	var out []doc.Path
	all := geom.EmptyRect()
	for i, p := range ps {
		t := geom.Translate(0, 0)
		b := p.box
		if spots[i].Turn {
			t = geom.Transform{0, 1, -1, 0, 0, 0} // a quarter turn, counter-clockwise
			b = geom.EmptyRect()
			b.AddPt(t.Apply(p.box.Min))
			b.AddPt(t.Apply(p.box.Max))
		}
		t = t.Then(geom.Translate(-spots[i].X-pad-b.Max.X, spots[i].Y+pad-b.Min.Y))
		for _, q := range p.paths {
			q = moved(q, t)
			q.Part = i + 1
			out = append(out, q)
			all.AddRect(q.Bounds())
		}
	}
	return out, all, nil
}

func (j *Job) setPaths(paths []doc.Path, box geom.Rect) {
	j.Doc.Paths = paths
	j.Doc.Finish(nil)
	ref := box
	j.Opt.Ref = &ref
}

// compose builds the combined job from its jobs as they are now.
func (a *App) compose(j *Job) error {
	c := j.Comb
	var ps []piece
	var names, short []string
	for _, id := range c.Members {
		m := a.job(id)
		if m == nil {
			continue
		}
		pc := pieceOf(m)
		if len(pc.paths) == 0 {
			return fmt.Errorf("%s has nothing to cut", pc.name)
		}
		names = append(names, pc.name)
		n := qty(m)
		for k := 1; k <= n; k++ {
			q := pc
			if n > 1 {
				q.name = fmt.Sprintf("%s (%d/%d)", pc.name, k, n)
			}
			ps = append(ps, q)
			short = append(short, q.name)
		}
	}
	paths, box, err := arrange(ps, j.Opt, a.mediaAcross(j.Opt))
	if err != nil {
		return err
	}
	c.PartOf = nil
	for _, p := range ps {
		c.PartOf = append(c.PartOf, p.job)
	}
	j.Doc.Parts = short
	j.Name = "Combined: " + strings.Join(names, ", ")
	j.Doc.Name = j.Name
	j.redo, c.Stale = nil, false
	j.setPaths(paths, box)
	return nil
}

// rearrange lays out the pieces as they are now, edits kept (gaps changed
// after something was moved by hand).
func (a *App) rearrange(j *Job) error {
	ps := make([]piece, len(j.Doc.Parts))
	for i := range ps {
		ps[i] = piece{name: j.Doc.Parts[i], box: geom.EmptyRect()}
	}
	for _, p := range j.Doc.Paths {
		if p.Part < 1 || p.Part > len(ps) {
			continue
		}
		q := &ps[p.Part-1]
		q.paths = append(q.paths, p)
		q.box.AddRect(p.Bounds())
	}
	var parts []string
	var of []int
	var keep []piece
	for i, p := range ps {
		if len(p.paths) > 0 {
			keep, parts, of = append(keep, p), append(parts, p.name), append(of, j.Comb.PartOf[i])
		}
	}
	paths, box, err := arrange(keep, j.Opt, a.mediaAcross(j.Opt))
	if err != nil {
		return err
	}
	// the numbering changes with emptied pieces: earlier steps no longer match
	if len(keep) != len(ps) {
		j.undo, j.redo = []state{{paths: paths}}, nil
	} else {
		j.undo, j.redo = append(j.undo, snapshot(j.Doc)), nil
	}
	j.Doc.Parts, j.Comb.PartOf = parts, of
	j.setPaths(paths, box)
	return nil
}

// layout keeps a combined job's layout up to date. Called by rebuild.
func (a *App) layout(j *Job) {
	c := j.Comb
	if a.run.Busy && a.run.JobID == j.ID {
		return // never under a running cut
	}
	gaps := fmt.Sprintf("%.4f %.4f", j.Opt.GapH, j.Opt.GapV)
	key := fmt.Sprintf("%s|%.4f|%.3f", gaps, j.Opt.Weed.Pad(), a.mediaAcross(j.Opt))
	if key == c.key {
		return
	}
	var err error
	if !j.byHand() {
		err = a.compose(j)
	} else if gaps != c.gaps {
		err = a.rearrange(j)
	}
	c.key, c.gaps = key, gaps
	j.Doc.Warnings = nil
	if err != nil {
		j.Doc.Warnings = []string{err.Error() + " — the layout was left as it was."}
	}
}

// memberChanged: a job was changed on its own board; combined jobs follow.
func (a *App) memberChanged(id int) {
	for _, j := range a.jobs {
		if j.Comb == nil || !has(j.Comb.Members, id) {
			continue
		}
		if j.byHand() {
			j.Comb.Stale = true
			continue
		}
		j.Comb.key = ""
		a.rebuild(j)
	}
}

func has(ids []int, id int) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// dropMember: a job was closed; take it out of the combined job too.
func (a *App) dropMember(id int) {
	var keep []*Job
	for _, j := range a.jobs {
		if j.Comb == nil || !has(j.Comb.Members, id) {
			keep = append(keep, j)
			continue
		}
		var left []int
		for _, m := range j.Comb.Members {
			if m != id {
				left = append(left, m)
			}
		}
		if len(left) < 2 {
			continue // one job left: nothing combined any more
		}
		j.Comb.Members = left
		if j.byHand() {
			var paths []doc.Path
			for _, p := range j.Doc.Paths {
				if p.Part < 1 || p.Part > len(j.Comb.PartOf) || j.Comb.PartOf[p.Part-1] != id {
					paths = append(paths, p)
				}
			}
			j.Doc.Paths = paths
			j.undo, j.redo = []state{snapshot(j.Doc)}, nil
			j.Doc.Finish(nil)
			var names []string
			for _, m := range left {
				if x := a.job(m); x != nil {
					names = append(names, baseName(x.Name))
				}
			}
			j.Name = "Combined: " + strings.Join(names, ", ")
		} else {
			j.Comb.key = ""
		}
		a.rebuild(j)
		keep = append(keep, j)
	}
	a.jobs = keep
}

// combine makes a combined job from the given jobs. Called with a.mu held.
func (a *App) combine(ids []int) (*Job, error) {
	var ms []*Job
	var members []int
	for _, j := range a.jobs {
		if j.Comb == nil && has(ids, j.ID) {
			if j.Plan.RegJob != nil {
				return nil, fmt.Errorf("%s has registration marks — a mark job reads its own marks and is cut on its own", baseName(j.Name))
			}
			ms, members = append(ms, j), append(members, j.ID)
		}
	}
	if len(ms) < 2 {
		return nil, errors.New("tick two or more jobs to combine")
	}
	// weeding: as set on the jobs (the first one that has any), gaps: the
	// defaults from Settings
	o := a.settings.Defaults
	o.Layers, o.OffX, o.OffY, o.Position = map[string]bool{}, 0, 0, ""
	o.Weed = ms[0].Opt.Weed
	for _, m := range ms {
		if w := m.Opt.Weed; w.Border || w.Lines != "" || w.Boxes || w.Inside {
			o.Weed = w
			break
		}
	}
	// a job is in one combined job only: this one replaces the earlier ones
	var keep []*Job
	id, rev := 0, 0
	for _, j := range a.jobs {
		if j.Comb != nil {
			shared := false
			for _, m := range members {
				shared = shared || has(j.Comb.Members, m)
			}
			if shared {
				if a.run.Busy && a.run.JobID == j.ID {
					return nil, errors.New("the combined job is running")
				}
				if id == 0 {
					// pressed again: same job, its own settings kept
					id, rev = j.ID, j.Rev
					o.GapH, o.GapV, o.Weed, o.Order, o.Overcut = j.Opt.GapH, j.Opt.GapV, j.Opt.Weed, j.Opt.Order, j.Opt.Overcut
				}
				continue
			}
		}
		keep = append(keep, j)
	}
	if id == 0 {
		id = a.nextID
		a.nextID++
	}
	c := &Job{ID: id, Opt: o, Rev: rev, Comb: &comb{Members: members},
		Doc: &doc.Doc{Format: "Combined", Info: map[string]string{}}}
	if err := a.compose(c); err != nil {
		return nil, err
	}
	a.jobs = append(keep, c)
	a.rebuild(c)
	a.cur = c.ID
	return c, nil
}

func (a *App) hCombine(w http.ResponseWriter, r *http.Request) {
	var b struct {
		IDs []int `json:"ids"`
	}
	json.NewDecoder(r.Body).Decode(&b)
	a.mu.Lock()
	j, err := a.combine(b.IDs)
	if err != nil {
		a.mu.Unlock()
		fail(w, err)
		return
	}
	mw := a.mediaAcross(j.Opt)
	line := fmt.Sprintf("%s — %.2f × %.2f in on %.2f in media", j.Name, j.Plan.Bounds.W(), j.Plan.Bounds.H(), mw)
	a.mu.Unlock()
	a.logf("%s", line)
	a.changed()
	ok(w)
}

// hSeparate takes a combined job apart: its jobs are still in the list.
func (a *App) hSeparate(w http.ResponseWriter, r *http.Request) {
	id := idParam(r)
	a.mu.Lock()
	j := a.job(id)
	if j == nil || j.Comb == nil {
		a.mu.Unlock()
		fail(w, errors.New("this is not a combined job"))
		return
	}
	if a.run.Busy && a.run.JobID == id {
		a.mu.Unlock()
		fail(w, errors.New("the combined job is running"))
		return
	}
	var keep []*Job
	for _, x := range a.jobs {
		if x != j {
			keep = append(keep, x)
		}
	}
	a.jobs = keep
	if a.cur == id {
		a.cur = j.Comb.Members[0]
	}
	a.mu.Unlock()
	a.changed()
	ok(w)
}
