// Package geom holds the small amount of 2D geometry the cutter needs.
// All coordinates are inches, Y up.
package geom

import "math"

type Pt struct{ X, Y float64 }

func (a Pt) Add(b Pt) Pt               { return Pt{a.X + b.X, a.Y + b.Y} }
func (a Pt) Sub(b Pt) Pt               { return Pt{a.X - b.X, a.Y - b.Y} }
func (a Pt) Mul(k float64) Pt          { return Pt{a.X * k, a.Y * k} }
func (a Pt) Dist(b Pt) float64         { return math.Hypot(a.X-b.X, a.Y-b.Y) }
func (a Pt) Near(b Pt, e float64) bool { return math.Abs(a.X-b.X) <= e && math.Abs(a.Y-b.Y) <= e }

type Rect struct{ Min, Max Pt }

func EmptyRect() Rect {
	return Rect{Pt{math.Inf(1), math.Inf(1)}, Pt{math.Inf(-1), math.Inf(-1)}}
}
func (r Rect) Empty() bool { return r.Min.X > r.Max.X || r.Min.Y > r.Max.Y }
func (r Rect) W() float64  { return r.Max.X - r.Min.X }
func (r Rect) H() float64  { return r.Max.Y - r.Min.Y }
func (r *Rect) AddPt(p Pt) {
	r.Min.X = math.Min(r.Min.X, p.X)
	r.Min.Y = math.Min(r.Min.Y, p.Y)
	r.Max.X = math.Max(r.Max.X, p.X)
	r.Max.Y = math.Max(r.Max.Y, p.Y)
}
func (r *Rect) AddRect(o Rect) {
	if o.Empty() {
		return
	}
	r.AddPt(o.Min)
	r.AddPt(o.Max)
}
func (r Rect) Grow(d float64) Rect {
	return Rect{Pt{r.Min.X - d, r.Min.Y - d}, Pt{r.Max.X + d, r.Max.Y + d}}
}
func (r Rect) Contains(o Rect) bool {
	return o.Min.X >= r.Min.X && o.Min.Y >= r.Min.Y && o.Max.X <= r.Max.X && o.Max.Y <= r.Max.Y
}
func (r Rect) Overlaps(o Rect) bool {
	return !(o.Min.X > r.Max.X || o.Max.X < r.Min.X || o.Min.Y > r.Max.Y || o.Max.Y < r.Min.Y)
}
func (r Rect) Center() Pt { return Pt{(r.Min.X + r.Max.X) / 2, (r.Min.Y + r.Max.Y) / 2} }

// Poly is a polyline. Closed means the last point joins the first
// (the first point is not repeated).
type Poly struct {
	Pts    []Pt
	Closed bool
}

func (p Poly) Bounds() Rect {
	r := EmptyRect()
	for _, q := range p.Pts {
		r.AddPt(q)
	}
	return r
}

// Area is the signed area (positive = counter-clockwise).
func (p Poly) Area() float64 {
	n := len(p.Pts)
	if n < 3 {
		return 0
	}
	s := 0.0
	for i := 0; i < n; i++ {
		a, b := p.Pts[i], p.Pts[(i+1)%n]
		s += a.X*b.Y - b.X*a.Y
	}
	return s / 2
}

func (p Poly) Length() float64 {
	s := 0.0
	for i := 1; i < len(p.Pts); i++ {
		s += p.Pts[i].Dist(p.Pts[i-1])
	}
	if p.Closed && len(p.Pts) > 1 {
		s += p.Pts[0].Dist(p.Pts[len(p.Pts)-1])
	}
	return s
}

// Inside: even-odd point in polygon.
func (p Poly) Inside(q Pt) bool {
	in := false
	n := len(p.Pts)
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		a, b := p.Pts[i], p.Pts[j]
		if (a.Y > q.Y) != (b.Y > q.Y) {
			x := a.X + (q.Y-a.Y)*(b.X-a.X)/(b.Y-a.Y)
			if q.X < x {
				in = !in
			}
		}
	}
	return in
}

// CrossX returns the X positions where the closed polygon crosses the
// horizontal line y.
func (p Poly) CrossX(y float64) []float64 {
	var xs []float64
	n := len(p.Pts)
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		a, b := p.Pts[i], p.Pts[j]
		if (a.Y > y) != (b.Y > y) {
			xs = append(xs, a.X+(y-a.Y)*(b.X-a.X)/(b.Y-a.Y))
		}
	}
	return xs
}

// CrossY returns the Y positions where the closed polygon crosses the
// vertical line x.
func (p Poly) CrossY(x float64) []float64 {
	var ys []float64
	n := len(p.Pts)
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		a, b := p.Pts[i], p.Pts[j]
		if (a.X > x) != (b.X > x) {
			ys = append(ys, a.Y+(x-a.X)*(b.Y-a.Y)/(b.X-a.X))
		}
	}
	return ys
}

// Transform is an affine matrix [a b c d e f] like PDF: x' = a*x + c*y + e.
type Transform [6]float64

var Identity = Transform{1, 0, 0, 1, 0, 0}

func (m Transform) Apply(p Pt) Pt {
	return Pt{m[0]*p.X + m[2]*p.Y + m[4], m[1]*p.X + m[3]*p.Y + m[5]}
}

// Then returns m followed by n.
func (m Transform) Then(n Transform) Transform {
	return Transform{
		m[0]*n[0] + m[1]*n[2],
		m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2],
		m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4],
		m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

// Invert returns the inverse transform (identity if singular).
func (m Transform) Invert() Transform {
	det := m[0]*m[3] - m[1]*m[2]
	if math.Abs(det) < 1e-12 {
		return Identity
	}
	a, b, c, d := m[3]/det, -m[1]/det, -m[2]/det, m[0]/det
	return Transform{a, b, c, d, -(m[4]*a + m[5]*c), -(m[4]*b + m[5]*d)}
}

func Translate(dx, dy float64) Transform { return Transform{1, 0, 0, 1, dx, dy} }

// Cubic flattens a cubic Bézier from p0 (not included) to p3 (included).
func Cubic(p0, p1, p2, p3 Pt, tol float64, out []Pt) []Pt {
	var rec func(a, b, c, d Pt, depth int)
	rec = func(a, b, c, d Pt, depth int) {
		// flatness: distance of control points from chord
		if depth > 16 || (segDist(b, a, d) <= tol && segDist(c, a, d) <= tol) {
			out = append(out, d)
			return
		}
		ab, bc, cd := mid(a, b), mid(b, c), mid(c, d)
		abc, bcd := mid(ab, bc), mid(bc, cd)
		m := mid(abc, bcd)
		rec(a, ab, abc, m, depth+1)
		rec(m, bcd, cd, d, depth+1)
	}
	rec(p0, p1, p2, p3, 0)
	return out
}

// CubicTol: the flattening tolerance for one curve, from how tight it
// bends — tight curves (small letters) get fine steps so they stay round,
// gentle ones keep few points (each point costs the cutter time). Aims at
// about 10° per straight piece; between 0.0003 in and max.
func CubicTol(p0, p1, p2, p3 Pt, max float64) float64 {
	l := p0.Dist(p1) + p1.Dist(p2) + p2.Dist(p3) // about the curve length
	d1, d2 := p1.Sub(p0), p3.Sub(p2)
	if math.Hypot(d1.X, d1.Y) < 1e-9 {
		d1 = p2.Sub(p0)
	}
	if math.Hypot(d2.X, d2.Y) < 1e-9 {
		d2 = p3.Sub(p1)
	}
	turn := math.Abs(math.Atan2(d1.X*d2.Y-d1.Y*d2.X, d1.X*d2.X+d1.Y*d2.Y))
	if turn < 1e-3 || l < 1e-9 {
		return max
	}
	r := l / turn // radius of the bend
	// fine on purpose (about 2° per piece): the job may still be scaled up;
	// the points are thinned out later, at the size it is cut (Reduce)
	t := r * (1 - math.Cos(2*math.Pi/180/2))
	return math.Max(0.00002, math.Min(max/10, t))
}

// Reduce drops points that are not needed to stay within eps of the line
// (Douglas–Peucker), keeping corners. Used at the final cutting size, so
// curves stay round however much the job was scaled.
func Reduce(pts []Pt, closed bool, eps float64) []Pt {
	n := len(pts)
	if n < 4 {
		return pts
	}
	if closed {
		// split the ring at the point farthest from the first one
		far, fd := 0, -1.0
		for i := 1; i < n; i++ {
			if d := pts[i].Dist(pts[0]); d > fd {
				far, fd = i, d
			}
		}
		a := Reduce(append([]Pt{}, pts[:far+1]...), false, eps)
		b := Reduce(append(append([]Pt{}, pts[far:]...), pts[0]), false, eps)
		out := append(a, b[1:len(b)-1]...)
		if len(out) < 3 {
			return pts
		}
		return out
	}
	keep := make([]bool, n)
	keep[0], keep[n-1] = true, true
	type span struct{ a, b int }
	stack := []span{{0, n - 1}}
	for len(stack) > 0 {
		sp := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		best, bd := -1, eps
		for i := sp.a + 1; i < sp.b; i++ {
			if d := segDist(pts[i], pts[sp.a], pts[sp.b]); d > bd {
				best, bd = i, d
			}
		}
		if best >= 0 {
			keep[best] = true
			stack = append(stack, span{sp.a, best}, span{best, sp.b})
		}
	}
	out := make([]Pt, 0, n/2)
	for i, k := range keep {
		if k {
			out = append(out, pts[i])
		}
	}
	return out
}

func mid(a, b Pt) Pt { return Pt{(a.X + b.X) / 2, (a.Y + b.Y) / 2} }

func segDist(p, a, b Pt) float64 {
	d := b.Sub(a)
	l2 := d.X*d.X + d.Y*d.Y
	if l2 == 0 {
		return p.Dist(a)
	}
	t := ((p.X-a.X)*d.X + (p.Y-a.Y)*d.Y) / l2
	t = math.Max(0, math.Min(1, t))
	return p.Dist(Pt{a.X + t*d.X, a.Y + t*d.Y})
}

// Simplify drops points closer than eps to the previous kept point and
// collinear runs (within tol).
func Simplify(pts []Pt, eps float64) []Pt {
	if len(pts) < 3 {
		return pts
	}
	out := []Pt{pts[0]}
	for i := 1; i < len(pts); i++ {
		if pts[i].Dist(out[len(out)-1]) < eps && i != len(pts)-1 {
			continue
		}
		out = append(out, pts[i])
	}
	return out
}
