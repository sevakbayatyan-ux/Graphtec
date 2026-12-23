package plan

import (
	"math"
	"math/rand"
	"sort"
)

// Size is a piece to lay out (its box, weeding included).
type Size struct{ W, H float64 }

// Spot is where a piece goes: X from the origin side across the media, Y
// along the feed, to the box's near corner. Turn: rotated a quarter turn.
type Spot struct {
	X, Y float64
	Turn bool
}

// turnSaves: pieces are only turned when that saves at least this much feed.
const turnSaves = 0.25

// Nest lays the pieces out across a media width with the least feed length.
// ok is false when a piece does not fit across the media either way; bad is
// its index.
func Nest(ps []Size, width, gapH, gapV float64) (spots []Spot, length float64, bad int, ok bool) {
	const eps = 1e-6
	W := width + gapH // every piece carries its gap on one side
	mustTurn := make([]bool, len(ps))
	canTurn := make([]bool, len(ps))
	for i, p := range ps {
		a, b := p.W <= width+eps, p.H <= width+eps
		if !a && !b {
			return nil, 0, i, false
		}
		mustTurn[i], canTurn[i] = !a, b
	}
	type result struct {
		spots []Spot
		len   float64
		turns int
		wide  float64
	}
	better := func(a, b *result) bool {
		if b == nil {
			return true
		}
		if math.Abs(a.len-b.len) > 0.01 {
			return a.len < b.len
		}
		if a.turns != b.turns {
			return a.turns < b.turns
		}
		return a.wide < b.wide-0.01
	}
	// place in the given order; turn: nil = choose per piece, else fixed
	place := func(order []int, turn []bool) *result {
		type seg struct{ x, y, w float64 }
		sky := []seg{{0, 0, W}}
		r := &result{spots: make([]Spot, len(ps))}
		for _, i := range order {
			best, bx, by, bt, bw, bh := math.Inf(1), 0.0, 0.0, false, 0.0, 0.0
			found := false
			for _, t := range []bool{false, true} {
				if turn != nil && turn[i] != t || t && !canTurn[i] || !t && mustTurn[i] {
					continue
				}
				w, h := ps[i].W+gapH, ps[i].H+gapV
				if t {
					w, h = ps[i].H+gapH, ps[i].W+gapV
				}
				for k := range sky {
					x := sky[k].x
					if x+w > W+eps {
						break
					}
					y := 0.0
					for m := k; m < len(sky) && sky[m].x < x+w-eps; m++ {
						y = math.Max(y, sky[m].y)
					}
					if y+h < best-eps {
						found, best, bx, by, bt, bw, bh = true, y+h, x, y, t, w, h
					}
				}
			}
			if !found {
				return nil
			}
			r.spots[i] = Spot{X: bx, Y: by, Turn: bt}
			if bt {
				r.turns++
			}
			r.len = math.Max(r.len, by+bh-gapV)
			r.wide = math.Max(r.wide, bx+bw-gapH)
			var ns []seg
			put := false
			for _, s := range sky {
				e := s.x + s.w
				if e <= bx+eps || s.x >= bx+bw-eps {
					if s.x >= bx+bw-eps && !put {
						ns = append(ns, seg{bx, by + bh, bw})
						put = true
					}
					ns = append(ns, s)
					continue
				}
				if s.x < bx-eps {
					ns = append(ns, seg{s.x, s.y, bx - s.x})
				}
				if !put {
					ns = append(ns, seg{bx, by + bh, bw})
					put = true
				}
				if e > bx+bw+eps {
					ns = append(ns, seg{bx + bw, s.y, e - bx - bw})
				}
			}
			sky = ns
		}
		return r
	}
	var straight, turned *result
	try := func(order []int) {
		if r := place(order, mustTurn); r != nil && better(r, straight) {
			straight = r
		}
		if r := place(order, nil); r != nil && better(r, turned) {
			turned = r
		}
	}
	base := make([]int, len(ps))
	for i := range base {
		base[i] = i
	}
	keys := []func(Size) float64{
		func(s Size) float64 { return s.H },
		func(s Size) float64 { return s.W },
		func(s Size) float64 { return s.W * s.H },
		func(s Size) float64 { return math.Max(s.W, s.H) },
	}
	var orders [][]int
	for _, key := range keys {
		o := append([]int(nil), base...)
		sort.SliceStable(o, func(a, b int) bool { return key(ps[o[a]]) > key(ps[o[b]]) })
		orders = append(orders, o)
		try(o)
	}
	try(base)
	// then shuffled variations; always the same ones, so the same jobs give
	// the same layout
	rnd := rand.New(rand.NewSource(1))
	n := len(ps)
	tries := 60000 / (n*n + 60)
	turn := make([]bool, n)
	for t := 0; t < tries && n > 1; t++ {
		o := append([]int(nil), orders[t%len(orders)]...)
		for s := 0; s <= t%4; s++ {
			a, b := rnd.Intn(n), rnd.Intn(n)
			o[a], o[b] = o[b], o[a]
		}
		try(o)
		for i := range turn {
			turn[i] = mustTurn[i] || canTurn[i] && rnd.Intn(2) == 0
		}
		if r := place(o, turn); r != nil && better(r, turned) {
			turned = r
		}
	}
	pick := straight
	if turned != nil && (pick == nil || turned.len < pick.len-turnSaves) {
		pick = turned
	}
	return pick.spots, pick.len, -1, true
}

// Pad is the room a job needs around its shapes for its own weeding.
func (w Weed) Pad() float64 {
	cl := w.Clearance
	if cl <= 0 {
		cl = 0.1
	}
	p := 0.0
	if w.Boxes {
		p = w.BoxMargin
	}
	if w.BorderAll {
		return p
	}
	if w.Lines != "" {
		if w.Boxes {
			p += cl
		}
		p = math.Max(p, math.Max(w.BorderMargin, 2*cl))
	}
	if w.Border {
		p = math.Max(p, w.BorderMargin)
	}
	return p
}
