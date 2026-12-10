package plan

import (
	"math"

	"graphteccutter/internal/geom"
)

// Motion model for the time estimate. The head speeds up and slows down
// with the condition's acceleration, slows in curves (it cannot go round a
// curve of radius r faster than sqrt(a·r)) and stops at sharp corners. The
// app multiplies the result by a factor learned from real cuts.

const gIn = 386.1 // 1 g in in/s²

// AccelG: the FC8600's acceleration levels 1–8 in g (level 8 ≈ its 2.1 g top).
func AccelG(level int) float64 {
	if level < 1 {
		level = 1
	}
	if level > 8 {
		level = 8
	}
	return 0.26 * float64(level)
}

// Estimate returns the seconds the cutter needs for the plan's moves:
// speed in cm/s, accel level 1–3.
func Estimate(p *Plan, speedCmS float64, accel int) float64 {
	if p == nil || speedCmS <= 0 {
		return 0
	}
	v := speedCmS / 2.54
	a := AccelG(accel) * gIn
	const toolUpDown = 0.12 // s per shape: blade up, move, blade down
	// the cutter works through about 95 short moves a second on curves
	// (FC8600, Onyx leaves job: 8219 points, ~150 s at speed 44 / accel 2)
	const perPoint = 0.0105
	t := 0.0
	cur := geom.Pt{}
	for _, it := range p.Items {
		if len(it.Pts) < 2 {
			continue
		}
		// tool-up move: from rest to rest, at least as fast as cutting
		t += moveTime(cur.Dist(it.Pts[0]), 0, 0, math.Max(v, 30), a)
		t += toolUpDown
		pts := it.Pts
		if it.Closed {
			pts = append(append([]geom.Pt{}, pts...), pts[0])
		}
		t += pathTime(pts, v, a) + float64(len(pts))*perPoint
		cur = pts[len(pts)-1]
	}
	return t
}

// pathTime: a polyline cut in one go, speed limited at each vertex by the
// turn (curve radius from the turn angle and the segment lengths).
func pathTime(pts []geom.Pt, v, a float64) float64 {
	n := len(pts)
	if n < 2 {
		return 0
	}
	// speed allowed at each vertex
	lim := make([]float64, n)
	lim[0], lim[n-1] = 0, 0
	for i := 1; i < n-1; i++ {
		l1, l2 := pts[i-1].Dist(pts[i]), pts[i].Dist(pts[i+1])
		if l1 < 1e-9 || l2 < 1e-9 {
			lim[i] = v
			continue
		}
		d1 := geom.Pt{X: (pts[i].X - pts[i-1].X) / l1, Y: (pts[i].Y - pts[i-1].Y) / l1}
		d2 := geom.Pt{X: (pts[i+1].X - pts[i].X) / l2, Y: (pts[i+1].Y - pts[i].Y) / l2}
		cos := math.Max(-1, math.Min(1, d1.X*d2.X+d1.Y*d2.Y))
		ang := math.Acos(cos)
		switch {
		case ang < 1e-3:
			lim[i] = v
		case ang > 1.2: // sharper than ~70°: the blade nearly stops to turn
			lim[i] = 0
		default:
			r := math.Min(l1, l2) / ang
			lim[i] = math.Min(v, math.Sqrt(a*r))
		}
	}
	// forward / backward passes: speeds reachable with the acceleration
	sp := append([]float64{}, lim...)
	for i := 1; i < n; i++ {
		l := pts[i-1].Dist(pts[i])
		sp[i] = math.Min(sp[i], math.Sqrt(sp[i-1]*sp[i-1]+2*a*l))
	}
	for i := n - 2; i >= 0; i-- {
		l := pts[i].Dist(pts[i+1])
		sp[i] = math.Min(sp[i], math.Sqrt(sp[i+1]*sp[i+1]+2*a*l))
	}
	t := 0.0
	for i := 1; i < n; i++ {
		t += moveTime(pts[i-1].Dist(pts[i]), sp[i-1], sp[i], v, a)
	}
	return t
}

// moveTime: a straight move of length l from speed v0 to v1, top speed vm.
func moveTime(l, v0, v1, vm, a float64) float64 {
	if l <= 0 {
		return 0
	}
	// distance to reach vm and come back down to v1
	dUp := (vm*vm - v0*v0) / (2 * a)
	dDn := (vm*vm - v1*v1) / (2 * a)
	if dUp+dDn <= l {
		return (vm-v0)/a + (vm-v1)/a + (l-dUp-dDn)/vm
	}
	// triangle: peak speed below vm
	vp := math.Sqrt((2*a*l + v0*v0 + v1*v1) / 2)
	return math.Max(0, (vp-v0)/a) + math.Max(0, (vp-v1)/a)
}
