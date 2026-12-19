// Package gpgl talks to the Graphtec FC8600 the same way Cutting Master 3
// does (decoded from a Wireshark capture of CM3 V2.2 → FC8600-130 V2.40):
//
//   - raw TCP to port 9100, a fresh connection for each exchange;
//   - every request starts with ESC.v: (no reply);
//   - queries are answered with "    N" + ETX (0x03);
//   - coordinates are GP-GL steps, 1016 per inch; the origin is the cutter's
//     front-right corner (the job's lower-right), X along the feed, Y across
//     to the left;
//   - a job is: TC38 / TC1002,1,<condition> / L0,0,0,0,0 / B400, then
//     M x,y (tool up) and D x,y (tool down) — each command ends with ETX —
//     sent in blocks of about 1.9 KB, each block prefixed with ESC.v:.
package gpgl

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"graphteccutter/internal/geom"
	"graphteccutter/internal/plan"
)

const (
	StepsPerInch = 1016.0
	ETX          = "\x03"
	Prefix       = "\x1b.v:"
)

// ---------- encoding ----------

// Num formats like CM3: whole numbers without decimals, else 2 decimals.
func Num(v float64) string {
	r := math.Round(v*100) / 100
	if r == math.Trunc(r) {
		return strconv.FormatInt(int64(r), 10)
	}
	return strconv.FormatFloat(r, 'f', 2, 64)
}

// xy converts a screen point (inches; origin = the job's lower-right, x right,
// y up) to cutter steps: X along the feed = screen y, Y across = -screen x.
// Whole steps, as Onyx sends them: the cutter cannot move less than a step.
func xy(p geom.Pt) string {
	return strconv.Itoa(int(math.Round(p.Y*StepsPerInch))) + "," + strconv.Itoa(int(math.Round(-p.X*StepsPerInch)))
}

// path writes one shape: M to its start, then D (or M for a dry run) through
// its points, dropping points that land on the same step as the one before.
func path(out []string, it plan.Item, down string) []string {
	first := xy(it.Pts[0])
	out = append(out, "M"+first)
	last := first
	for _, q := range it.Pts[1:] {
		if c := xy(q); c != last {
			out = append(out, down+c)
			last = c
		}
	}
	if it.Closed && !it.Pts[len(it.Pts)-1].Near(it.Pts[0], 1e-6) && !hasOvercut(it) && last != first {
		out = append(out, down+first)
	}
	return out
}

// Header is the job start CM3 sends, with the cutting condition (1–8).
// condition 0 = Off: no condition command, the cutter keeps its own.
func Header(condition int) []string {
	if condition <= 0 {
		return []string{"TC38", "L0,0,0,0,0", "B400"}
	}
	return []string{"TC38", fmt.Sprintf("TC1002,1,%d", condition), "L0,0,0,0,0", "B400"}
}

// Commands turns the plan into GP-GL commands (without ETX).
// dry = trace every path with the tool up (M only).
func Commands(p *plan.Plan, condition int, dry bool) []string {
	cmds := Header(condition)
	if dry {
		cmds = nil // no condition change for a dry run; only tool-up moves
	}
	down := "D"
	if dry {
		down = "M"
	}
	for _, it := range p.Items {
		if len(it.Pts) < 2 {
			continue
		}
		cmds = path(cmds, it, down)
	}
	return cmds
}

// hasOvercut: an overcut path already runs past its start.
func hasOvercut(it plan.Item) bool {
	for _, q := range it.Pts[1:] {
		if q.Near(it.Pts[0], 1e-6) {
			return true
		}
	}
	return false
}

// MediaSize reads the reply to TC2008,1,3 ("0, 0, <length>, <width>" in
// 0.005 mm steps — on the shop's cutter 5476240 = 1078", its PAGE LENGTH,
// and 264700 = 52.1", the loaded roll). Returns width across, length, inches.
func MediaSize(area string) (float64, float64) {
	f := strings.Split(area, ",")
	if len(f) < 4 {
		return 0, 0
	}
	l, err1 := strconv.ParseFloat(strings.TrimSpace(f[2]), 64)
	w, err2 := strconv.ParseFloat(strings.TrimSpace(f[3]), 64)
	if err1 != nil || err2 != nil || w <= 0 {
		return 0, 0
	}
	const step = 0.005 / 25.4
	return w * step, l * step
}

// CommandSets splits the job into sets to send one after another: one per
// layer when byLayer (the cutter is allowed to finish between them), else
// one. end: "origin" adds a tool-up move back to the origin at the end;
// "feed" moves (tool up) to the end of the job plus feed inches, so the
// finished job is past the blade for cutting off.
func CommandSets(p *plan.Plan, condition int, dry, byLayer bool, end string, feed float64) [][]string {
	var sets [][]string
	var cur []string
	if !dry {
		cur = Header(condition)
	}
	down := "D"
	if dry {
		down = "M"
	}
	last := ""
	for i, it := range p.Items {
		if len(it.Pts) < 2 {
			continue
		}
		if byLayer && i > 0 && it.Kind == "cut" && it.Layer != last && len(cur) > 0 {
			sets = append(sets, cur)
			cur = nil
		}
		if it.Kind == "cut" {
			last = it.Layer
		}
		cur = path(cur, it, down)
	}
	switch end {
	case "origin":
		cur = append(cur, "M0,0")
	case "feed":
		cur = append(cur, "M"+xy(geom.Pt{X: 0, Y: JobEnd(p) + feed}))
	}
	if len(cur) > 0 {
		sets = append(sets, cur)
	}
	return sets
}

// JobEnd: how far along the feed the job reaches (inches from the origin).
func JobEnd(p *plan.Plan) float64 {
	e := 0.0
	for _, it := range p.Items {
		for _, q := range it.Pts {
			e = math.Max(e, q.Y)
		}
	}
	if p.RegJob != nil {
		e = math.Max(e, p.RegJob.DistX)
	}
	return e
}

// FrameCommands: tool-up moves around the job outline, back to the start.
func FrameCommands(r geom.Rect) []string {
	c := []geom.Pt{r.Min, {r.Max.X, r.Min.Y}, r.Max, {r.Min.X, r.Max.Y}, r.Min}
	var out []string
	for _, p := range c {
		out = append(out, "M"+xy(p))
	}
	return out
}

// Blocks packs commands into ESC.v:-prefixed blocks of at most size bytes.
func Blocks(cmds []string, size int) [][]byte {
	var out [][]byte
	var cur bytes.Buffer
	for _, c := range cmds {
		if cur.Len() > 0 && cur.Len()+len(c)+1 > size {
			out = append(out, append([]byte(Prefix), cur.Bytes()...))
			cur.Reset()
		}
		cur.WriteString(c)
		cur.WriteString(ETX)
	}
	if cur.Len() > 0 {
		out = append(out, append([]byte(Prefix), cur.Bytes()...))
	}
	return out
}

// ---------- talking to the cutter ----------

type Client struct {
	Addr      string        // "192.168.1.154:9100"
	Timeout   time.Duration // connect / reply timeout
	BlockSize int           // bytes per ESC.v: block (CM3: ~1.9 KB)
	ConnBytes int           // bytes per connection (CM3: ~10–25 KB)
	Log       func(string)
}

func (c *Client) logf(f string, a ...any) {
	if c.Log != nil {
		c.Log(fmt.Sprintf(f, a...))
	}
}

func (c *Client) timeout() time.Duration {
	if c.Timeout <= 0 {
		return 4 * time.Second
	}
	return c.Timeout
}

type session struct {
	conn net.Conn
	r    *bufio.Reader
	to   time.Duration
}

func (c *Client) open(ctx context.Context) (*session, error) {
	d := net.Dialer{Timeout: c.timeout()}
	conn, err := d.DialContext(ctx, "tcp", c.Addr)
	if err != nil {
		return nil, fmt.Errorf("cannot reach the cutter at %s: %w", c.Addr, err)
	}
	return &session{conn: conn, r: bufio.NewReader(conn), to: c.timeout()}, nil
}

func (s *session) close() { s.conn.Close() }

func (s *session) send(b []byte, wait time.Duration) error {
	s.conn.SetWriteDeadline(time.Now().Add(wait))
	_, err := s.conn.Write(b)
	return err
}

// ask sends ESC.v: + query and reads one ETX-terminated reply.
func (s *session) ask(q string, wait time.Duration) (string, error) {
	if err := s.send([]byte(Prefix+q), s.to); err != nil {
		return "", err
	}
	if wait <= 0 {
		wait = s.to
	}
	s.conn.SetReadDeadline(time.Now().Add(wait))
	b, err := s.r.ReadBytes(0x03)
	if err != nil {
		return "", fmt.Errorf("no reply to %q: %w", printable(q), err)
	}
	return strings.TrimSpace(string(b[:len(b)-1])), nil
}

func printable(s string) string { return strings.NewReplacer("\x1b", "ESC", "\x03", "").Replace(s) }

// Status codes seen from the FC8600 for ESC.C1:
//
//	0 = ready, 8 = working (cutting / data in the buffer), 4 = not ready.
//	64 = the cutter is paused / offline (PAUSE pressed or a menu open on the
//	panel); while paused it answers ESC.C queries but holds TC commands.
//	72 = 64 + 8: paused with data waiting.
func StatusText(code string) string {
	switch code {
	case "0":
		return "ready"
	case "8":
		return "cutting"
	case "4":
		return "not ready — check the cutter (menu open, paused or no media)"
	case "":
		return "—"
	}
	if n, err := strconv.Atoi(code); err == nil && n&64 != 0 {
		if n&8 != 0 {
			return "paused on the cutter, with data waiting — press PAUSE on the cutter to go on"
		}
		return "paused on the cutter (PAUSE or a menu is open) — press PAUSE on the cutter to go back online"
	}
	return "status " + code
}

// Ready reports whether a status code means the cutter takes commands now.
func Ready(code string) bool { return code == "0" }

func (c *Client) Status(ctx context.Context) (string, error) {
	s, err := c.open(ctx)
	if err != nil {
		return "", err
	}
	defer s.close()
	return s.ask("\x1b.C1:", 0)
}

// ErrNotReady: the cutter answered, but is paused or busy, so the settings
// list was not asked for.
var ErrNotReady = errors.New("the cutter is not ready (paused, busy or a menu is open), so its media size and conditions were not read yet — they are read when it is ready")

type Info struct {
	Model      string            `json:"model"`
	Status     string            `json:"status"`
	Area       string            `json:"area"`
	Condition  int               `json:"condition"` // currently selected on the cutter
	Conditions []Condition       `json:"conditions"`
	Raw        string            `json:"raw"` // the full settings list
	Settings   map[string]string `json:"settings"`
}

type Condition struct {
	No     int    `json:"no"`
	Name   string `json:"name"`
	Tool   string `json:"tool"`
	Speed  string `json:"speed"`
	Force  string `json:"force"`
	Accel  string `json:"accel"`
	Offset string `json:"offset"`
	Active bool   `json:"active"`
}

// ReadInfo asks for the model, then the full settings list — the same
// sequence CM3 uses when it reads the cutter.
func (c *Client) ReadInfo(ctx context.Context) (*Info, error) {
	in := &Info{Settings: map[string]string{}}
	s, err := c.open(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.ask("\x1b.C1:", 0)
	if err != nil {
		s.close()
		return nil, err
	}
	in.Status = st
	if m, err := s.ask("\x1b.C31;9:", 0); err == nil {
		in.Model = m
	}
	s.close()
	if !Ready(st) {
		// a paused cutter holds TC commands: asking now would leave them in its buffer
		return in, ErrNotReady
	}

	s, err = c.open(ctx)
	if err != nil {
		return in, err
	}
	defer s.close()
	s.ask("\x1b.C31;16:", 0)
	s.ask("\x1b.C31;20:", 0)
	if a, err := s.ask("TC2008,1,3"+ETX, 0); err == nil {
		in.Area = a
	}
	raw, err := s.ask("TC2009,5"+ETX, 10*time.Second)
	if err != nil {
		return in, err
	}
	in.Raw = raw
	if cur, err := s.ask("TC2002,1"+ETX, 0); err == nil {
		in.Condition, _ = strconv.Atoi(cur)
	}
	s.ask("\x1b.C31;29:", 0)
	s.ask("TC2006,1"+ETX, 0)
	in.Conditions, in.Settings = ParseConditions(raw)
	if in.Condition == 0 {
		for _, cd := range in.Conditions {
			if cd.Active {
				in.Condition = cd.No
			}
		}
	}
	if in.Model == "" {
		in.Model = in.Settings["MODEL"]
	}
	return in, nil
}

var condHead = regexp.MustCompile(`^\[No\.(\d+)\]\s*(\*)?`)

// ParseConditions reads the FC8600 settings list (reply to TC2009,5).
func ParseConditions(raw string) ([]Condition, map[string]string) {
	var out []Condition
	set := map[string]string{}
	var cur *Condition
	section := ""
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "CONDITIONS") {
			if f := strings.Fields(line); len(f) > 1 {
				set["MODEL"] = strings.Join(f[1:], " ")
			}
			continue
		}
		if m := condHead.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			out = append(out, Condition{No: n, Active: m[2] == "*"})
			cur = &out[len(out)-1]
			section = "cond"
			continue
		}
		if strings.HasPrefix(line, "[") {
			cur = nil
			section = strings.Trim(line, "[]")
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if cur != nil && section == "cond" {
			switch k {
			case "Media name":
				cur.Name = v
			case "TOOL":
				cur.Tool = v
			case "SPEED":
				cur.Speed = v
			case "FORCE":
				cur.Force = v
			case "ACCEL.":
				cur.Accel = v
			case "OFFSET":
				cur.Offset = v
			}
			continue
		}
		set[section+"/"+k] = v
	}
	return out, set
}

// Progress is reported while a job is sent.
type Progress struct {
	Sent, Total int    // bytes
	Status      string // last ESC.C1: reply
}

// Send transmits a job the way CM3 does. It returns when the last byte has
// been handed to the cutter (the cutter keeps cutting from its buffer).
func (c *Client) Send(ctx context.Context, cmds []string, progress func(Progress)) error {
	bs := c.BlockSize
	if bs <= 0 {
		bs = 1900
	}
	per := c.ConnBytes
	if per <= 0 {
		per = 24000
	}
	blocks := Blocks(cmds, bs)
	total := 0
	for _, b := range blocks {
		total += len(b)
	}
	sent := 0
	first := true
	for i := 0; i < len(blocks); {
		if err := ctx.Err(); err != nil {
			return err
		}
		s, err := c.open(ctx)
		if err != nil {
			return err
		}
		st, err := s.ask("\x1b.C1:", 0)
		if err != nil {
			s.close()
			return err
		}
		if progress != nil {
			progress(Progress{Sent: sent, Total: total, Status: st})
		}
		if first {
			if st != "0" && st != "8" {
				s.close()
				return fmt.Errorf("the cutter is not ready (%s)", StatusText(st))
			}
			// CM3 polls ESC.C2;1: until it answers 0 before sending.
			ok := false
			for k := 0; k < 100; k++ {
				r, err := s.ask("\x1b.C2;1:", 0)
				if err != nil {
					s.close()
					return err
				}
				if r == "0" {
					ok = true
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if !ok {
				s.close()
				return errors.New("the cutter did not get ready to receive")
			}
			first = false
		}
		n := 0
		for i < len(blocks) && (n == 0 || n+len(blocks[i]) <= per) {
			if err := ctx.Err(); err != nil {
				s.close()
				return err
			}
			// the cutter takes data only as fast as it cuts; allow plenty of time
			if err := s.send(blocks[i], 10*time.Minute); err != nil {
				s.close()
				return fmt.Errorf("sending stopped: %w", err)
			}
			n += len(blocks[i])
			sent += len(blocks[i])
			i++
			if progress != nil {
				progress(Progress{Sent: sent, Total: total, Status: st})
			}
		}
		s.close()
		if i < len(blocks) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
	c.logf("job sent: %d bytes in %d blocks", total, len(blocks))
	return nil
}

// Condition fields CM3 writes with TC1002,<field>,<condition>,<value>
// (capture 3.pcapng): 3 = speed in mm/s (cm/s × 10), 4 = force, 5 = accel.
// The cutter stores them in its own condition, as if set on the panel.
var condField = map[string]int{"speed": 3, "force": 4, "accel": 5}

// MediaArea asks the cutter for its media area (TC2008,1,3) — it changes
// when the origin is moved or new media is loaded on the panel. Only asked
// while the cutter is ready (a paused cutter holds TC commands).
func (c *Client) MediaArea(ctx context.Context) (string, error) {
	s, err := c.open(ctx)
	if err != nil {
		return "", err
	}
	defer s.close()
	st, err := s.ask("\x1b.C1:", 0)
	if err != nil {
		return "", err
	}
	if !Ready(st) {
		return "", ErrNotReady
	}
	return s.ask("TC2008,1,3"+ETX, 0)
}

// SetCondition changes one value of a cutting condition on the cutter.
// speed is in cm/s, as the cutter shows it.
func (c *Client) SetCondition(ctx context.Context, cond int, field string, value int) error {
	f, okf := condField[field]
	if !okf {
		return fmt.Errorf("%s cannot be set from here yet", field)
	}
	if cond < 1 || cond > 8 {
		return errors.New("pick a condition 1–8")
	}
	if field == "speed" {
		value *= 10
	}
	s, err := c.open(ctx)
	if err != nil {
		return err
	}
	defer s.close()
	st, err := s.ask("\x1b.C1:", 0)
	if err != nil {
		return err
	}
	if !Ready(st) {
		return fmt.Errorf("the cutter is not ready (%s)", StatusText(st))
	}
	return s.send([]byte(fmt.Sprintf("%sTC1002,%d,%d,%d%s", Prefix, f, cond, value, ETX)), s.to)
}

// ---------- registration marks (ARMS), as CM3 does it (capture 3.pcapng) ----------

func steps(in float64) int { return int(math.Round(in * 1016)) }

// RegCommands: the mark settings sent (after ESC.C10:) to start reading marks.
func RegCommands(r plan.Reg) []string {
	return []string{"TB99", "TB57,1,1", "TB59,0,0", "TB52,2",
		fmt.Sprintf("TB51,%.2f", math.Round(r.Size*10160)/10), fmt.Sprintf("TB53,%.2f", math.Round(r.Line*10160)/10),
		"TB55,1", "TB54,0,0", fmt.Sprintf("TB124,%d,%d", steps(r.DistX), steps(r.DistY)), "TB99"}
}

// RegSegmentCommands: the mark settings Onyx sends for a long job with
// middle marks (capture 4.pcapng). TB26,<X>,<Y>,0,<interval>: the cutter
// reads the marks section by section by itself while it cuts. They go in
// front of the cut data, with no wait in between.
func RegSegmentCommands(r plan.Reg) []string {
	fl := func(in float64) int { return int(math.Floor(in*1016 + 1e-6)) }
	return []string{"TB99", "TB57,1,1", "TB59,101,101", "TB50,0",
		fmt.Sprintf("TB51,%d", steps(r.Size)), "TB52,2", fmt.Sprintf("TB53,%d", steps(r.Line)),
		"TB54,0,0", "TB55,1", fmt.Sprintf("TB26,%d,%d,0,%d", fl(r.DistX), fl(r.DistY), fl(r.Interval)), "TB99"}
}

// RegJobSets turns the job's command sets into a reg-mark job: the first
// set opens the cutting area behind the marks' origin, later sets start
// with L0 and the last one ends with TB0. mediaW is the media width in
// inches (0 = unknown).
func RegJobSets(sets [][]string, r plan.Reg, mediaW float64) [][]string {
	if len(sets) == 0 {
		return sets
	}
	across := steps(r.DistY) + 2358
	if mediaW > 0 {
		across = steps(mediaW) + 254
	}
	out := make([][]string, len(sets))
	for i, s := range sets {
		var c []string
		if i == 0 && r.Rows > 2 {
			c = append(c, RegSegmentCommands(r)...) // Onyx: no area command
		} else if i == 0 {
			c = append(c, fmt.Sprintf("\\-%d.00,-%d", steps(r.DistX)+1270, across))
		} else {
			c = append(c, "L0")
		}
		c = append(c, s...)
		if i == len(sets)-1 {
			c = append(c, "TB0")
		}
		out[i] = c
	}
	return out
}

// ResetMarks (ESC.C10:) ends / cancels mark mode; CM3 sends it after the
// marks are read, after the job and before starting when the cutter is
// still in a failed mark state.
func (c *Client) ResetMarks(ctx context.Context) error {
	s, err := c.open(ctx)
	if err != nil {
		return err
	}
	defer s.close()
	return s.send([]byte(Prefix+"\x1b.C10:"), s.to)
}

// ReadMarks makes the cutter find the 4 registration marks and waits until
// it has them. ESC.C11: answers 1 / 6 while reading and 2 when done.
func (c *Client) ReadMarks(ctx context.Context, r plan.Reg, progress func(string)) error {
	s, err := c.open(ctx)
	if err != nil {
		return err
	}
	st, err := s.ask("\x1b.C1:", 0)
	if err != nil {
		s.close()
		return err
	}
	if !Ready(st) {
		s.close()
		return fmt.Errorf("the cutter is not ready (%s)", StatusText(st))
	}
	ok := false
	for k := 0; k < 100 && !ok; k++ {
		rr, err := s.ask("\x1b.C2;1:", 0)
		if err != nil {
			s.close()
			return err
		}
		ok = rr == "0"
		if !ok {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !ok {
		s.close()
		return errors.New("the cutter did not get ready to read the marks")
	}
	cmd := Prefix + "\x1b.C10:" + strings.Join(RegCommands(r), ETX) + ETX
	err = s.send([]byte(cmd), s.to)
	s.close()
	if err != nil {
		return err
	}
	c.logf("reading marks: %s", printable(strings.ReplaceAll(cmd, ETX, " ")))
	deadline := time.Now().Add(4 * time.Minute)
	polls := 0
	for {
		select {
		case <-ctx.Done():
			c.ResetMarks(context.Background())
			return ctx.Err()
		case <-time.After(time.Second):
		}
		if time.Now().After(deadline) {
			c.ResetMarks(context.Background())
			return errors.New("the cutter did not finish reading the marks in 4 minutes")
		}
		s, err := c.open(ctx)
		if err != nil {
			return err
		}
		st, err1 := s.ask("\x1b.C1:", 0)
		code, err2 := s.ask("\x1b.C11:", 0)
		s.close()
		if err1 != nil || err2 != nil {
			continue
		}
		polls++
		switch code {
		case "2":
			if progress != nil {
				progress("marks found")
			}
			return c.ResetMarks(ctx)
		case "1", "6":
			if progress != nil {
				progress("the cutter is reading the marks…")
			}
		case "0":
			if polls > 3 && Ready(st) {
				return errors.New("the cutter stopped without reading the marks — check the marks are under the sensor and try again")
			}
		default:
			c.ResetMarks(context.Background())
			return fmt.Errorf("the cutter could not read the marks (code %s, status %s) — check the media is loaded the right way and the marks are clean", code, st)
		}
	}
}

// FinishMarks: what CM3 sends after a reg-mark job — leave mark mode and
// feed past the far marks.
// end is where to feed to (inches along the feed from the marks' origin).
func (c *Client) FinishMarks(ctx context.Context, r plan.Reg, end float64) error {
	s, err := c.open(ctx)
	if err != nil {
		return err
	}
	s.send([]byte(Prefix+"L0"+ETX), s.to)
	s.ask("\x1b.C11:", 0)
	s.send([]byte(Prefix+"\x1b.C10:"), s.to)
	s.close()
	time.Sleep(1200 * time.Millisecond)
	s, err = c.open(ctx)
	if err != nil {
		return err
	}
	defer s.close()
	if err := s.send([]byte(fmt.Sprintf("%s\x1b.C10:M%d,0%sSO0%s", Prefix, steps(math.Max(end, r.DistX)), ETX, ETX)), s.to); err != nil {
		return err
	}
	_, err = s.ask("\x1b.C2;0:", 0)
	return err
}

// SendRaw sends commands without the readiness handshake (frame moves).
func (c *Client) SendRaw(ctx context.Context, cmds []string) error {
	s, err := c.open(ctx)
	if err != nil {
		return err
	}
	defer s.close()
	st, err := s.ask("\x1b.C1:", 0)
	if err != nil {
		return err
	}
	if st != "0" && st != "8" {
		return fmt.Errorf("the cutter is not ready (%s)", StatusText(st))
	}
	for _, b := range Blocks(cmds, 1900) {
		if err := s.send(b, time.Minute); err != nil {
			return err
		}
	}
	return nil
}

var _ = io.EOF
