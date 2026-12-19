package app

import (
	"testing"

	"graphteccutter/internal/geom"
)

func r(x0, y0, x1, y1 float64) geom.Rect {
	return geom.Rect{Min: geom.Pt{X: x0, Y: y0}, Max: geom.Pt{X: x1, Y: y1}}
}

// a cover like Sevak's: 5 text lines stacked, words of different widths
func TestBoxLinesPicksRows(t *testing.T) {
	var gb []geom.Rect
	addWord := func(x0, x1, y0, h float64, letters int) {
		w := (x1 - x0) / float64(letters)
		for i := 0; i < letters; i++ {
			gb = append(gb, r(x0+float64(i)*w, y0, x0+float64(i+1)*w-0.1, y0+h))
		}
	}
	addWord(5, 12, 28, 3, 5)   // SK-II
	addWord(2, 16, 23, 3.5, 8) // Bare Skin
	addWord(2, 16, 19, 2, 7)   // — BOOTH —
	addWord(2, 8, 3, 1, 6)     // @SK-II
	addWord(2, 9, 1, 1, 9)     // @SK-II.USA
	rows, rs := lineScore(gb, true)
	cols, cs := lineScore(gb, false)
	t.Logf("rows %d score %.2f, cols %d score %.2f", len(rows), rs, len(cols), cs)
	if cs > rs*1.15 {
		t.Fatalf("picked columns")
	}
	if len(rows) != 5 {
		t.Fatalf("want 5 lines, got %d", len(rows))
	}
}

// spine text: letters stacked up the page
func TestBoxLinesPicksColumns(t *testing.T) {
	var gb []geom.Rect
	for col := 0; col < 2; col++ {
		x := float64(col) * 3
		for i := 0; i < 20; i++ {
			gb = append(gb, r(x, float64(i)*1.1, x+1, float64(i)*1.1+0.9))
		}
	}
	rows, rs := lineScore(gb, true)
	cols, cs := lineScore(gb, false)
	t.Logf("spine: rows %d score %.2f, cols %d score %.2f", len(rows), rs, len(cols), cs)
	if !(cs > rs*1.15) || len(cols) != 2 {
		t.Fatalf("spine picked rows")
	}
}
