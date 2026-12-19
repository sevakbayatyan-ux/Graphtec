package importer

// A small, forgiving PDF object reader: enough to pull vector paths and
// layers out of Illustrator (.ai with PDF compatibility) and PDF files.
// It does not trust the xref table; it scans for "N G obj" and also
// unpacks object streams, which modern Illustrator always uses.

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/ascii85"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
)

type pName string
type pRef struct{ Num, Gen int }
type pDict map[string]any
type pArray []any
type pString []byte
type pOp string // content-stream operator / bare keyword
type pStream struct {
	Dict pDict
	Raw  []byte
}

type pdfFile struct {
	data []byte
	objs map[int]any
}

var objRe = regexp.MustCompile(`(?m)(\d+)\s+(\d+)\s+obj\b`)

func parsePDF(data []byte) (*pdfFile, error) {
	if !bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF")) {
		return nil, errors.New("not a PDF-compatible file (in Illustrator, save with \"Create PDF Compatible File\" ticked)")
	}
	f := &pdfFile{data: data, objs: map[int]any{}}
	for _, m := range objRe.FindAllSubmatchIndex(data, -1) {
		num, _ := strconv.Atoi(string(data[m[2]:m[3]]))
		lx := &lexer{b: data, p: m[1]}
		v, err := lx.object()
		if err != nil {
			continue
		}
		if d, ok := v.(pDict); ok {
			save := lx.p
			lx.skipWS()
			if lx.hasPrefix("stream") {
				lx.p += 6
				if lx.p < len(data) && data[lx.p] == '\r' {
					lx.p++
				}
				if lx.p < len(data) && data[lx.p] == '\n' {
					lx.p++
				}
				start := lx.p
				end := -1
				if n, ok := d["Length"].(float64); ok {
					e := start + int(n)
					if e <= len(data) {
						rest := data[e:min(len(data), e+20)]
						if bytes.Contains(rest, []byte("endstream")) {
							end = e
						}
					}
				}
				if end < 0 {
					k := bytes.Index(data[start:], []byte("endstream"))
					if k < 0 {
						continue
					}
					end = start + k
					for end > start && (data[end-1] == '\n' || data[end-1] == '\r') {
						end--
					}
				}
				v = &pStream{Dict: d, Raw: data[start:end]}
			} else {
				lx.p = save
			}
		}
		f.objs[num] = v
	}
	// object streams
	for _, v := range f.objs {
		s, ok := v.(*pStream)
		if !ok || s.Dict["Type"] != pName("ObjStm") {
			continue
		}
		dec, err := f.decode(s)
		if err != nil {
			continue
		}
		n := int(num(f.resolve(s.Dict["N"])))
		first := int(num(f.resolve(s.Dict["First"])))
		lx := &lexer{b: dec}
		type pair struct{ num, off int }
		var pairs []pair
		for i := 0; i < n; i++ {
			a, err1 := lx.object()
			b, err2 := lx.object()
			if err1 != nil || err2 != nil {
				break
			}
			pairs = append(pairs, pair{int(num(a)), int(num(b))})
		}
		for _, pr := range pairs {
			if _, exists := f.objs[pr.num]; exists {
				continue
			}
			if first+pr.off >= len(dec) {
				continue
			}
			ol := &lexer{b: dec, p: first + pr.off}
			if o, err := ol.object(); err == nil {
				f.objs[pr.num] = o
			}
		}
	}
	if len(f.objs) == 0 {
		return nil, errors.New("no PDF objects found — the file may be damaged")
	}
	return f, nil
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	}
	return 0
}

func (f *pdfFile) resolve(v any) any {
	for i := 0; i < 32; i++ {
		r, ok := v.(pRef)
		if !ok {
			return v
		}
		v = f.objs[r.Num]
	}
	return v
}

func (f *pdfFile) dict(v any) pDict {
	switch x := f.resolve(v).(type) {
	case pDict:
		return x
	case *pStream:
		return x.Dict
	}
	return nil
}

func (f *pdfFile) decode(s *pStream) ([]byte, error) {
	data := s.Raw
	filters := []any{}
	switch fl := f.resolve(s.Dict["Filter"]).(type) {
	case pName:
		filters = append(filters, fl)
	case pArray:
		filters = fl
	}
	for _, fv := range filters {
		name, _ := f.resolve(fv).(pName)
		var err error
		switch name {
		case "FlateDecode", "Fl":
			data, err = inflate(data)
		case "ASCII85Decode", "A85":
			data, err = a85(data)
		case "ASCIIHexDecode", "AHx":
			data, err = ahx(data)
		default:
			return nil, fmt.Errorf("unsupported filter %s", name)
		}
		if err != nil {
			return nil, err
		}
	}
	return data, nil
}

func inflate(b []byte) ([]byte, error) {
	if r, err := zlib.NewReader(bytes.NewReader(b)); err == nil {
		out, err := io.ReadAll(r)
		if err == nil || len(out) > 0 {
			return out, nil
		}
	}
	out, err := io.ReadAll(flate.NewReader(bytes.NewReader(b)))
	if len(out) > 0 {
		return out, nil
	}
	return nil, err
}

func a85(b []byte) ([]byte, error) {
	b = bytes.TrimSpace(b)
	b = bytes.TrimPrefix(b, []byte("<~"))
	if i := bytes.Index(b, []byte("~>")); i >= 0 {
		b = b[:i]
	}
	out := make([]byte, len(b))
	n, _, err := ascii85.Decode(out, b, true)
	return out[:n], err
}

func ahx(b []byte) ([]byte, error) {
	var clean []byte
	for _, c := range b {
		if c == '>' {
			break
		}
		if isHex(c) {
			clean = append(clean, c)
		}
	}
	if len(clean)%2 == 1 {
		clean = append(clean, '0')
	}
	return hex.DecodeString(string(clean))
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// ---------- lexer ----------

type lexer struct {
	b []byte
	p int
}

func isWS(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}
func isDelim(c byte) bool {
	return c == '(' || c == ')' || c == '<' || c == '>' || c == '[' || c == ']' || c == '{' || c == '}' || c == '/' || c == '%'
}

func (l *lexer) skipWS() {
	for l.p < len(l.b) {
		c := l.b[l.p]
		if isWS(c) {
			l.p++
		} else if c == '%' {
			for l.p < len(l.b) && l.b[l.p] != '\n' && l.b[l.p] != '\r' {
				l.p++
			}
		} else {
			return
		}
	}
}

func (l *lexer) hasPrefix(s string) bool {
	return bytes.HasPrefix(l.b[l.p:], []byte(s))
}

var errEOF = errors.New("eof")

// token returns one primitive token. Composite markers are returned as pOp
// ("[", "]", "<<", ">>").
func (l *lexer) token() (any, error) {
	l.skipWS()
	if l.p >= len(l.b) {
		return nil, errEOF
	}
	c := l.b[l.p]
	switch {
	case c == '/':
		l.p++
		s := l.p
		for l.p < len(l.b) && !isWS(l.b[l.p]) && !isDelim(l.b[l.p]) {
			l.p++
		}
		return pName(unescapeName(l.b[s:l.p])), nil
	case c == '(':
		return l.litString(), nil
	case c == '<':
		if l.p+1 < len(l.b) && l.b[l.p+1] == '<' {
			l.p += 2
			return pOp("<<"), nil
		}
		l.p++
		s := l.p
		for l.p < len(l.b) && l.b[l.p] != '>' {
			l.p++
		}
		h, _ := ahx(l.b[s:l.p])
		l.p++
		return pString(h), nil
	case c == '>':
		if l.p+1 < len(l.b) && l.b[l.p+1] == '>' {
			l.p += 2
			return pOp(">>"), nil
		}
		l.p++
		return pOp(">"), nil
	case c == '[' || c == ']' || c == '{' || c == '}':
		l.p++
		return pOp(string(c)), nil
	case c == ')':
		l.p++
		return pOp(")"), nil
	}
	s := l.p
	for l.p < len(l.b) && !isWS(l.b[l.p]) && !isDelim(l.b[l.p]) {
		l.p++
	}
	w := l.b[s:l.p]
	if len(w) == 0 {
		l.p++
		return pOp(string(c)), nil
	}
	if (w[0] >= '0' && w[0] <= '9') || w[0] == '-' || w[0] == '+' || w[0] == '.' {
		if f, err := strconv.ParseFloat(string(w), 64); err == nil {
			return f, nil
		}
		// things like "--1" from bad writers
		if f, err := strconv.ParseFloat(string(bytes.TrimLeft(w, "+-")), 64); err == nil {
			return -f, nil
		}
	}
	switch string(w) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	}
	return pOp(string(w)), nil
}

func unescapeName(b []byte) string {
	if !bytes.Contains(b, []byte("#")) {
		return string(b)
	}
	var out []byte
	for i := 0; i < len(b); i++ {
		if b[i] == '#' && i+2 < len(b) && isHex(b[i+1]) && isHex(b[i+2]) {
			v, _ := strconv.ParseUint(string(b[i+1:i+3]), 16, 8)
			out = append(out, byte(v))
			i += 2
		} else {
			out = append(out, b[i])
		}
	}
	return string(out)
}

func (l *lexer) litString() pString {
	l.p++ // (
	depth := 1
	var out []byte
	for l.p < len(l.b) {
		c := l.b[l.p]
		l.p++
		switch c {
		case '\\':
			if l.p >= len(l.b) {
				return out
			}
			e := l.b[l.p]
			l.p++
			switch e {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case '\r':
				if l.p < len(l.b) && l.b[l.p] == '\n' {
					l.p++
				}
			case '\n':
			default:
				if e >= '0' && e <= '7' {
					v := int(e - '0')
					for k := 0; k < 2 && l.p < len(l.b) && l.b[l.p] >= '0' && l.b[l.p] <= '7'; k++ {
						v = v*8 + int(l.b[l.p]-'0')
						l.p++
					}
					out = append(out, byte(v))
				} else {
					out = append(out, e)
				}
			}
		case '(':
			depth++
			out = append(out, c)
		case ')':
			depth--
			if depth == 0 {
				return out
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

// object parses a full object, including arrays, dicts and "n g R" refs.
func (l *lexer) object() (any, error) {
	t, err := l.token()
	if err != nil {
		return nil, err
	}
	return l.finish(t)
}

func (l *lexer) finish(t any) (any, error) {
	switch v := t.(type) {
	case pOp:
		switch v {
		case "[":
			var arr pArray
			for {
				t2, err := l.token()
				if err != nil {
					return arr, err
				}
				if t2 == pOp("]") {
					return arr, nil
				}
				o, err := l.finish(t2)
				if err != nil {
					return arr, err
				}
				arr = append(arr, o)
			}
		case "<<":
			d := pDict{}
			for {
				t2, err := l.token()
				if err != nil {
					return d, err
				}
				if t2 == pOp(">>") {
					return d, nil
				}
				k, ok := t2.(pName)
				if !ok {
					continue
				}
				val, err := l.object()
				if err != nil {
					return d, err
				}
				d[string(k)] = val
			}
		}
		return v, nil
	case float64:
		// look ahead for "g R"
		save := l.p
		t2, err := l.token()
		if err == nil {
			if g, ok := t2.(float64); ok {
				t3, err := l.token()
				if err == nil && t3 == pOp("R") {
					return pRef{int(v), int(g)}, nil
				}
			}
		}
		l.p = save
		return v, nil
	}
	return t, nil
}
