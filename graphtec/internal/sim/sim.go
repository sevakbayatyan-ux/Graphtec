// Package sim is a pretend Graphtec FC8600 on TCP (port 9100) that answers
// like the real cutter did in the Wireshark capture. Jobs it receives are
// saved as SVG pictures so they can be checked without cutting.
package sim

import (
	"bufio"
	_ "embed"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed fc8600_conditions.txt
var conditions string

type Sim struct {
	Addr      string
	OutDir    string  // where received jobs are written ("" = don't save)
	Speed     float64 // simulated cutting speed, inches per second (0 = instant)
	NotReady  bool    // answer status 4 (cutter in a menu)
	Paused    bool    // answer status 64 and hold TC commands, like PAUSE on the panel
	Log       func(string)
	mu        sync.Mutex
	condition int
	conds     string    // the settings list, changed by TC1002,3/4/5
	marksAt   time.Time // reading reg marks until then
	marks     string    // ESC.C11: answer
	originY   int       // origin moved across on the panel (0.005 mm steps)
	busyUntil time.Time
	job       []string // M/D commands of the job being received
	lastData  time.Time
	jobs      int
	ln        net.Listener
}

func (s *Sim) logf(f string, a ...any) {
	if s.Log != nil {
		s.Log(fmt.Sprintf(f, a...))
	}
}

func (s *Sim) Jobs() int { s.mu.Lock(); defer s.mu.Unlock(); return s.jobs }

// Start listens and serves in the background.
func (s *Sim) Start() error {
	s.condition = 6
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return err
	}
	s.ln = ln
	s.Addr = ln.Addr().String()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	go s.flusher()
	return nil
}

func (s *Sim) Close() {
	if s.ln != nil {
		s.ln.Close()
	}
}

func (s *Sim) flusher() {
	for {
		time.Sleep(300 * time.Millisecond)
		s.mu.Lock()
		if len(s.job) > 0 && time.Since(s.lastData) > 2500*time.Millisecond {
			s.finishJob()
		}
		s.mu.Unlock()
	}
}

func pad(v string) string { return fmt.Sprintf("%5s", v) + "\x03" }

func (s *Sim) status() string {
	if s.NotReady {
		return "4"
	}
	if s.Paused {
		if len(s.job) > 0 {
			return "72"
		}
		return "64"
	}
	if time.Now().Before(s.marksAt) || time.Now().Before(s.busyUntil) || len(s.job) > 0 {
		return "8"
	}
	return "0"
}

func (s *Sim) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	reply := func(v string) { c.Write([]byte(v)) }
	for {
		b, err := r.ReadByte()
		if err != nil {
			return
		}
		if b == 0x1b { // ESC . x ... :
			cmd, err := r.ReadString(':')
			if err != nil {
				return
			}
			s.mu.Lock()
			switch cmd {
			case ".v:":
			case ".C1:":
				reply(pad(s.status()))
			case ".C10:": // leave mark mode: no reply
			case ".C11:":
				switch {
				case time.Now().Before(s.marksAt):
					reply(pad("1"))
				case s.marks != "":
					reply(pad(s.marks))
				default:
					reply(pad("0"))
				}
			case ".C2;1:":
				reply(pad("0"))
			case ".C31;9:":
				reply("FC8600-130, V2.40\x03")
			case ".C31;16:":
				reply(pad("3"))
			default:
				if strings.HasPrefix(cmd, ".C") {
					reply(pad("0"))
				}
			}
			s.mu.Unlock()
			continue
		}
		r.UnreadByte()
		line, err := r.ReadString(0x03)
		if err != nil {
			return
		}
		line = strings.TrimSuffix(line, "\x03")
		s.mu.Lock()
		if s.Paused && strings.HasPrefix(line, "TC2") {
			s.mu.Unlock()
			continue // a paused cutter holds the query: no reply
		}
		switch {
		case strings.HasPrefix(line, "TB124,"):
			s.marksAt = time.Now().Add(3 * time.Second)
			s.marks = "2"
			s.logf("reading registration marks (%s)", line)
		case strings.HasPrefix(line, "TB") || strings.HasPrefix(line, "\\") || line == "SO0":
			// mark settings / area / end of mark job: nothing to draw
		case line == "TC2008,1,3":
			w := 264700 - s.originY
			reply(fmt.Sprintf("    0,    0, 5476240, %d\x03", w))
		case line == "TC2009,5":
			if s.conds == "" {
				s.conds = conditions
			}
			reply(strings.Replace(s.conds, "[No."+strconv.Itoa(s.condition)+"] ", "[No."+strconv.Itoa(s.condition)+"] *", 1) + "\x03")
		case line == "TC2002,1":
			reply(pad(strconv.Itoa(s.condition)))
		case strings.HasPrefix(line, "TC2"):
			reply(pad("0"))
		case strings.HasPrefix(line, "TC1002,3,") || strings.HasPrefix(line, "TC1002,4,") || strings.HasPrefix(line, "TC1002,5,"):
			s.setCond(line)
		case strings.HasPrefix(line, "TC1002,1,"):
			if n, err := strconv.Atoi(strings.TrimPrefix(line, "TC1002,1,")); err == nil {
				s.condition = n
			}
			s.job = append(s.job, line)
			s.lastData = time.Now()
		case len(line) > 0 && (line[0] == 'M' || line[0] == 'D' || line[0] == 'T' || line[0] == 'L' || line[0] == 'B'):
			s.job = append(s.job, line)
			s.lastData = time.Now()
		}
		s.mu.Unlock()
	}
}

// finishJob is called with mu held.
func (s *Sim) finishJob() {
	cmds := s.job
	s.job = nil
	s.jobs++
	var cut, travel float64
	var cx, cy float64
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	var paths [][]string
	var cur []string
	ups, downs := 0, 0
	for _, c := range cmds {
		if c[0] != 'M' && c[0] != 'D' {
			continue
		}
		xs, ys, ok := strings.Cut(c[1:], ",")
		if !ok {
			continue
		}
		x, _ := strconv.ParseFloat(xs, 64)
		y, _ := strconv.ParseFloat(ys, 64)
		x, y = -y/1016, x/1016 // to the operator's view: X runs away (up), Y to the left
		d := math.Hypot(x-cx, y-cy)
		if c[0] == 'M' {
			travel += d
			ups++
			if len(cur) > 1 {
				paths = append(paths, cur)
			}
			cur = []string{fmt.Sprintf("%.4f,%.4f", x, -y)}
		} else {
			cut += d
			downs++
			cur = append(cur, fmt.Sprintf("%.4f,%.4f", x, -y))
		}
		cx, cy = x, y
		minX, minY = math.Min(minX, x), math.Min(minY, y)
		maxX, maxY = math.Max(maxX, x), math.Max(maxY, y)
	}
	if len(cur) > 1 {
		paths = append(paths, cur)
	}
	if s.Speed > 0 {
		s.busyUntil = time.Now().Add(time.Duration((cut + travel/3) / s.Speed * float64(time.Second)))
	}
	hdr := ""
	if len(cmds) > 0 && strings.HasPrefix(cmds[0], "TC") {
		hdr = fmt.Sprintf(" (header: %s)", strings.Join(cmds[:min(4, len(cmds))], " / "))
	}
	s.logf("job %d received: %d cut paths, %d D + %d M, cut %.1f in, %.2f in across × %.2f in along the feed, right edge %.2f in left of the origin, bottom %.2f in up, condition %d%s",
		s.jobs, len(paths), downs, ups, cut, maxX-minX, maxY-minY, -maxX, minY, s.condition, hdr)
	if s.OutDir == "" || downs == 0 && ups == 0 {
		return
	}
	os.MkdirAll(s.OutDir, 0755)
	var sb strings.Builder
	pad := 0.5
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="%.3f %.3f %.3f %.3f" width="900" style="background:#fff">`,
		minX-pad, -maxY-pad, math.Max(0, maxX)-minX+2*pad, maxY-math.Min(0, minY)+2*pad)
	// origin (front-right): X arrow up (feed), Y arrow left
	fmt.Fprintf(&sb, `<line x1="0" y1="0" x2="0" y2="-2" stroke="red" stroke-width="0.04"/><line x1="0" y1="0" x2="-2" y2="0" stroke="green" stroke-width="0.04"/>`)
	for _, p := range paths {
		fmt.Fprintf(&sb, `<polyline points="%s" fill="none" stroke="#000" stroke-width="0.02"/>`, strings.Join(p, " "))
	}
	sb.WriteString(`</svg>`)
	name := filepath.Join(s.OutDir, fmt.Sprintf("job%03d_%s", s.jobs, time.Now().Format("150405")))
	os.WriteFile(name+".svg", []byte(sb.String()), 0644)
	os.WriteFile(name+".txt", []byte(strings.Join(cmds, "\n")+"\n"), 0644)
	s.logf("saved %s.svg", name)
}

// SetPaused acts like pressing PAUSE on the cutter's panel.
func (s *Sim) SetPaused(p bool) { s.mu.Lock(); s.Paused = p; s.mu.Unlock() }

// setCond applies TC1002,<field>,<cond>,<value> to the settings list.
func (s *Sim) setCond(line string) {
	if s.conds == "" {
		s.conds = conditions
	}
	f := strings.Split(strings.TrimPrefix(line, "TC1002,"), ",")
	if len(f) != 3 {
		return
	}
	v, _ := strconv.Atoi(f[2])
	key := map[string]string{"3": "SPEED=", "4": "FORCE=", "5": "ACCEL.="}[f[0]]
	if f[0] == "3" {
		v /= 10
	}
	head := "[No." + f[1] + "]"
	i := strings.Index(s.conds, head)
	if i < 0 {
		return
	}
	j := strings.Index(s.conds[i:], "\n"+key)
	if j < 0 {
		return
	}
	a := i + j + 1 + len(key)
	e := a + strings.IndexAny(s.conds[a:], "\r\n")
	s.conds = s.conds[:a] + strconv.Itoa(v) + s.conds[e:]
	s.logf("condition %s: %s%d", f[1], key, v)
}

// MoveOrigin acts like moving the origin across on the panel: the media
// width the cutter reports gets smaller by dy inches.
func (s *Sim) MoveOrigin(dy float64) {
	s.mu.Lock()
	s.originY += int(dy * 5080)
	s.mu.Unlock()
}
