package plan

import (
	"os"
	"testing"

	"graphteccutter/internal/importer"
)

// The Onyx leaves job (551 in of cutting) took about 3 min on the FC8600 at
// speed 44, accel 2, including about 25 s reading the marks.
func TestEstimateOnyx(t *testing.T) {
	b, err := os.ReadFile("../../testdata/onyx.xml")
	if err != nil {
		t.Skip(err)
	}
	d, _ := importer.Open("onyx.xml", b)
	o := Defaults()
	o.UseMarks = true
	p := Build(d, o)
	for _, acc := range []int{1, 2, 3} {
		t.Logf("speed 44 accel %d: %.0f s (cut %.0f in, travel %.0f in)", acc, Estimate(p, 44, acc), p.CutLen, p.TravelLen)
	}
}

func TestVertexCount(t *testing.T) {
	b, _ := os.ReadFile("../../testdata/onyx.xml")
	d, _ := importer.Open("onyx.xml", b)
	o := Defaults()
	p := Build(d, o)
	n := 0
	for _, it := range p.Items {
		n += len(it.Pts)
	}
	t.Logf("vertices %d", n)
}
