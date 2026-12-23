// Package app is the program behind the screen: open jobs, plans, the
// cutter connection, settings, log and history. The screen (web/index.html)
// talks to it over a small HTTP API on 127.0.0.1.
package app

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"graphteccutter/internal/doc"
	"graphteccutter/internal/geom"
	"graphteccutter/internal/gpgl"
	"graphteccutter/internal/importer"
	"graphteccutter/internal/plan"
)

const Version = "1.7.0"

//go:embed web
var webFS embed.FS

type Settings struct {
	Addr        string       `json:"addr"`        // cutter address host:port
	Units       string       `json:"units"`       // "in" or "mm"
	Condition   int          `json:"condition"`   // 0 = Off: send no condition, the cutter uses its own
	Override    Override     `json:"override"`    // CM3-style speed/accel/force/offset (0 = cutter's value)
	Defaults    plan.Options `json:"defaults"`    // options for newly opened jobs (Settings > Defaults for new files)
	DefaultsV   int          `json:"defaultsV"`   // 1 = set by the user in Settings (before 1.6.3 they followed the last job)
	BlockSize   int          `json:"blockSize"`   // bytes per block (CM3 ~1900)
	ConnBytes   int          `json:"connBytes"`   // bytes per connection (CM3 ~24000)
	PollSeconds float64      `json:"pollSeconds"` // status poll while connected
	TimeFactor  float64      `json:"timeFactor"`  // learned: real cut time / estimate (0 = 1)
	AutoConnect bool         `json:"autoConnect"`
	Theme       string       `json:"theme"`       // "dark" or "light"
	ThemeChosen bool         `json:"themeChosen"` // the user picked the theme (else light, the default)
	Media       Media        `json:"media"`
	Advanced    Advanced     `json:"advanced"`
}

// Media: the loaded media. Auto = the size the cutter reports.
type Media struct {
	Auto bool    `json:"auto"`
	W    float64 `json:"w"` // across, inches
	L    float64 `json:"l"` // along the feed, inches
}

// Advanced mirrors CM3's "Configure Cut Job".
type Advanced struct {
	AfterLayer     string  `json:"afterLayer"`    // "continue", "await"
	AfterTile      string  `json:"afterTile"`     // "continue", "await", "pause" (tiling: not built yet)
	AfterJob       string  `json:"afterJob"`      // "feed", "origin"
	FeedPast       float64 `json:"feedPastIn"`    // "feed": go this far past the end of the job, inches
	Direction      string  `json:"direction"`     // "doc", "cw", "ccw"
	Uninterrupted  bool    `json:"uninterrupted"` // not used since 1.4.2 (see SplitSend)
	SplitSend      bool    `json:"splitSend"`     // send in pieces over several connections (as CM3); off = one stream (as Onyx)
	Weld           bool    `json:"weld"`
	StrokeOutlines bool    `json:"strokeOutlines"`
	IgnoreMarks    bool    `json:"ignoreMarks"` // cut by position even when the file has reg marks
}

func defaultSettings() Settings {
	return Settings{Addr: "192.168.1.154:9100", Units: "in", Defaults: plan.Defaults(), DefaultsV: 1,
		BlockSize: 1900, ConnBytes: 24000, PollSeconds: 3, AutoConnect: true, Theme: "light",
		Media:    Media{Auto: true},
		Advanced: Advanced{AfterLayer: "await", AfterTile: "pause", AfterJob: "feed", FeedPast: 0.5, Direction: "doc"}}
}

// Override mirrors CM3's media settings. Not sent yet: the exact FC8600
// commands still have to be confirmed from a capture of CM3.
type Override struct {
	Speed  int `json:"speed"`
	Accel  int `json:"accel"`
	Force  int `json:"force"`
	Offset int `json:"offset"`
}

type Job struct {
	ID       int          `json:"id"`
	Name     string       `json:"name"`
	Doc      *doc.Doc     `json:"-"`
	Opt      plan.Options `json:"-"`
	Plan     *plan.Plan   `json:"-"`
	Status   string       `json:"status"` // "", "dry", "cut", "failed"
	Cuts     int          `json:"cuts"`
	Rev      int          `json:"rev"`
	undo     []state
	redo     []state
	Comb     *comb `json:"-"` // set for a combined job
	DupsKept bool  `json:"-"` // "Keep" pressed for the duplicate warning
}

type Cutter struct {
	Connected  bool              `json:"connected"`
	Checking   bool              `json:"checking"`
	Model      string            `json:"model"`
	Status     string            `json:"status"`
	StatusText string            `json:"statusText"`
	Condition  int               `json:"condition"`
	Conditions []gpgl.Condition  `json:"conditions"`
	Settings   map[string]string `json:"settings"`
	MediaW     float64           `json:"mediaW"` // media size the cutter reports, inches
	MediaL     float64           `json:"mediaL"`
	Error      string            `json:"error"`
	Seen       time.Time         `json:"seen"`
}

type Run struct {
	Busy    bool      `json:"busy"`
	Kind    string    `json:"kind"` // "cut", "dry", "frame"
	JobID   int       `json:"jobId"`
	Sent    int       `json:"sent"`
	Total   int       `json:"total"`
	Message string    `json:"message"`
	Started time.Time `json:"started"`
	Waiting bool      `json:"waiting"` // data sent, cutter still working
	Est     float64   `json:"est"`     // estimated seconds for the whole run
	raw     float64   // motion estimate before the learned factor
	over    float64   // fixed seconds (reading marks, feed out)
}

type HistoryEntry struct {
	Time    time.Time `json:"time"`
	File    string    `json:"file"`
	Kind    string    `json:"kind"`
	Result  string    `json:"result"`
	Seconds float64   `json:"seconds"`
	CutInch float64   `json:"cutInch"`
	Shapes  int       `json:"shapes"`
	Cond    int       `json:"condition"`
}

type App struct {
	syncing      bool // reading info from the cutter
	mediaChecked time.Time
	infoPending  bool // the cutter was not ready at the last read: read again when it is
	mu           sync.Mutex
	dir          string
	settings     Settings
	jobs         []*Job
	cur          int // job id
	nextID       int
	cutter       Cutter
	run          Run
	cancel       context.CancelFunc
	logLines     []string
	logFile      *os.File
	history      []HistoryEntry
	rev          int
	subs         map[chan int]bool
	pollStop     chan struct{}
	Quit         func()
}

func New(dir string) *App {
	a := &App{dir: dir, settings: defaultSettings(), subs: map[chan int]bool{}, nextID: 1}
	if b, err := os.ReadFile(filepath.Join(dir, "graphteccutter.json")); err == nil {
		s := defaultSettings()
		s.DefaultsV = 0 // not in files written before 1.6.3
		if json.Unmarshal(b, &s) == nil {
			if s.DefaultsV < 1 {
				// up to 1.6.2 these silently followed the last job: start clean
				f := plan.Defaults()
				s.Defaults.Weed, s.Defaults.Position = f.Weed, f.Position
				s.Defaults.OffX, s.Defaults.OffY = 0, 0
				s.DefaultsV = 1
			}
			if s.Defaults.Layers == nil {
				s.Defaults.Layers = map[string]bool{}
			}
			if !s.ThemeChosen {
				s.Theme = "light" // light is the default since 1.3.1
			}
			a.settings = s
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "graphteccutter-history.json")); err == nil {
		json.Unmarshal(b, &a.history)
	}
	a.logFile, _ = os.OpenFile(filepath.Join(dir, "graphteccutter.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	a.logf("Graphtec Cutter %s started", Version)
	return a
}

func (a *App) Start() {
	a.mu.Lock()
	auto := a.settings.AutoConnect
	a.mu.Unlock()
	if auto {
		go a.connect()
	}
}

func (a *App) logf(f string, args ...any) {
	line := time.Now().Format("15:04:05") + "  " + fmt.Sprintf(f, args...)
	a.mu.Lock()
	a.logLines = append(a.logLines, line)
	if len(a.logLines) > 400 {
		a.logLines = a.logLines[len(a.logLines)-400:]
	}
	if a.logFile != nil {
		fmt.Fprintf(a.logFile, "%s %s\n", time.Now().Format("2006-01-02"), line)
	}
	a.mu.Unlock()
	a.changed()
}

func (a *App) changed() {
	a.mu.Lock()
	a.rev++
	r := a.rev
	for ch := range a.subs {
		select {
		case ch <- r:
		default:
		}
	}
	a.mu.Unlock()
}

func (a *App) saveSettings() {
	b, _ := json.MarshalIndent(a.settings, "", "  ")
	os.WriteFile(filepath.Join(a.dir, "graphteccutter.json"), b, 0644)
}

func (a *App) client() *gpgl.Client {
	return &gpgl.Client{Addr: a.settings.Addr, Timeout: 4 * time.Second,
		BlockSize: a.settings.BlockSize, ConnBytes: a.settings.ConnBytes,
		Log: func(s string) { a.logf("%s", s) }}
}

func (a *App) job(id int) *Job {
	for _, j := range a.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

// ---------- jobs ----------

func (a *App) open(name string, data []byte) (*Job, error) {
	d, err := importer.Open(name, data)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	o := a.settings.Defaults
	o.Layers = map[string]bool{}
	o.OffX, o.OffY = 0, 0 // a shifted start belongs to one job only
	for _, l := range d.Layers {
		if on, ok := a.settings.Defaults.Layers[l.Name]; ok && !l.Marks {
			o.Layers[l.Name] = on
		}
	}
	j := &Job{ID: a.nextID, Name: name, Doc: d, Opt: o}
	a.nextID++
	if d.Format == "Onyx cut list" {
		// Onyx lists usually come turned: open them turned 90° (one Rotate
		// click) — unless turned they would not fit across the media
		j.Opt.Rotate = 90
		a.rebuild(j)
		mw, _ := a.media()
		if mw <= 0 {
			mw = 54
		}
		across := j.Plan.Bounds.W()
		if r := j.Plan.RegJob; r != nil {
			across = r.DistY
		}
		if across > mw {
			j.Opt.Rotate = 0
		}
	}
	a.rebuild(j)
	ref := j.Plan.Ref
	j.Opt.Ref = &ref // from now on, moving one shape does not shift the rest
	a.jobs = append(a.jobs, j)
	a.cur = j.ID
	return j, nil
}

// mediaW: the media width in use (from the cutter or typed in).
func (a *App) media() (float64, float64) {
	if a.settings.Media.Auto && a.cutter.MediaW > 0 {
		return a.cutter.MediaW, a.cutter.MediaL
	}
	return a.settings.Media.W, a.settings.Media.L
}

// rebuild with the program-wide settings filled in. Called with a.mu held.
func (a *App) rebuild(j *Job) {
	if j.Comb != nil {
		a.layout(j)
	}
	o := j.Opt
	o.MediaW, _ = a.media()
	ad := a.settings.Advanced
	o.LayerByLayer = ad.AfterLayer == "await"
	o.Direction = ad.Direction
	o.Weld = ad.Weld
	o.StrokeOutlines = ad.StrokeOutlines
	o.UseMarks = !ad.IgnoreMarks
	j.Plan = plan.Build(j.Doc, o)
	j.Rev++
}

func (a *App) rebuildAll() {
	for _, j := range a.jobs {
		a.rebuild(j)
	}
}

// ---------- cutter ----------

func (a *App) connect() {
	a.mu.Lock()
	if a.cutter.Checking {
		a.mu.Unlock()
		return
	}
	a.cutter.Checking = true
	a.cutter.Error = ""
	addr := a.settings.Addr
	a.mu.Unlock()
	a.changed()
	a.logf("connecting to the cutter at %s", addr)
	a.syncInfo(false)
}

// syncInfo reads the model, media size and cutting conditions from the
// cutter. It runs on connect, when a file is opened and whenever the cutter
// comes back to ready (after loading media or changing a setting on its panel).
func (a *App) syncInfo(quiet bool) {
	a.mu.Lock()
	if a.syncing || (a.run.Busy && !a.run.Waiting) {
		if !quiet {
			a.cutter.Checking = false
		}
		a.mu.Unlock()
		return
	}
	a.syncing = true
	a.cutter.Checking = !quiet
	c := a.client()
	oldW, oldL, oldCond := a.cutter.MediaW, a.cutter.MediaL, a.cutter.Condition
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	info, err := c.ReadInfo(ctx)
	cancel()
	a.mu.Lock()
	a.syncing = false
	a.cutter.Checking = false
	if err != nil && (info == nil || info.Model == "") {
		if !quiet {
			a.cutter.Connected = false
			a.cutter.Error = err.Error()
		}
		a.mu.Unlock()
		if !quiet {
			a.logf("not connected: %v", err)
		}
		a.changed()
		return
	}
	a.cutter.Connected = true
	a.cutter.Error = ""
	a.cutter.Model = info.Model
	a.cutter.Status = info.Status
	a.cutter.StatusText = gpgl.StatusText(info.Status)
	a.infoPending = err != nil
	synced := false
	if len(info.Conditions) > 0 {
		a.cutter.Conditions = info.Conditions
		a.cutter.Condition = info.Condition
		a.cutter.Settings = info.Settings
		if w, l := gpgl.MediaSize(info.Area); w > 0 {
			a.cutter.MediaW, a.cutter.MediaL = w, l
		}
		synced = true
		a.rebuildAll()
	}
	a.cutter.Seen = time.Now()
	if a.pollStop == nil {
		a.pollStop = make(chan struct{})
		go a.poll(a.pollStop)
	}
	w, l, cond := a.cutter.MediaW, a.cutter.MediaL, a.cutter.Condition
	a.mu.Unlock()
	switch {
	case err != nil && !quiet:
		a.logf("connected to %s — %s. The media size and conditions are read as soon as it is ready.", info.Model, gpgl.StatusText(info.Status))
	case err != nil:
	case !quiet:
		a.logf("connected: %s — media %.2f × %.2f in, condition %d on the cutter, %s", info.Model, w, l, cond, gpgl.StatusText(info.Status))
	case synced && (w != oldW || l != oldL || cond != oldCond):
		a.logf("read from the cutter: media %.2f × %.2f in, condition %d", w, l, cond)
	}
	a.changed()
}

// setCondition writes speed / force / accel into the cutter's own condition
// (the one selected here, or the cutter's current one when Off), then reads
// the conditions back so the screen shows what the cutter really has.
func (a *App) setCondition(field string, v int) error {
	lim := map[string][2]int{"speed": {1, 60}, "force": {1, 48}, "accel": {1, 8}}[field]
	if lim == [2]int{} {
		return fmt.Errorf("%s cannot be set from here yet", field)
	}
	if v < lim[0] || v > lim[1] {
		return fmt.Errorf("%s must be %d–%d", field, lim[0], lim[1])
	}
	a.mu.Lock()
	if !a.cutter.Connected {
		a.mu.Unlock()
		return errors.New("connect to the cutter first")
	}
	if a.run.Busy {
		a.mu.Unlock()
		return errors.New("wait until the job is finished")
	}
	cond := a.settings.Condition
	if cond == 0 {
		cond = a.cutter.Condition
	}
	c := a.client()
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := c.SetCondition(ctx, cond, field, v); err != nil {
		return err
	}
	a.logf("condition %d on the cutter: %s set to %d", cond, field, v)
	time.Sleep(300 * time.Millisecond)
	a.syncInfo(true)
	return nil
}

// checkMedia re-reads the media area and updates the board when the
// origin or the media changed on the cutter.
func (a *App) checkMedia() {
	a.mu.Lock()
	if a.syncing || a.run.Busy || !a.cutter.Connected {
		a.mu.Unlock()
		return
	}
	c := a.client()
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	area, err := c.MediaArea(ctx)
	if err != nil {
		return
	}
	w, l := gpgl.MediaSize(area)
	if w <= 0 {
		return
	}
	a.mu.Lock()
	changed := math.Abs(w-a.cutter.MediaW) > 0.005 || math.Abs(l-a.cutter.MediaL) > 0.005
	if changed {
		a.cutter.MediaW, a.cutter.MediaL = w, l
		a.rebuildAll()
	}
	a.mu.Unlock()
	if changed {
		a.logf("the cutter's media changed (origin moved or new media): now %.2f × %.2f in", w, l)
		a.changed()
	}
}

// runReg cuts a registration-mark job, copy by copy: read the copy's marks
// (4-mark jobs: ESC.C10: + TB…, wait for ESC.C11: = 2; long Onyx jobs: the
// TB26 block goes in front of the data and the cutter reads section by
// section), send its cuts, wait until the cutter is done, then feed to the
// next copy's marks — or, after the last one, past the job.
func (a *App) runReg(ctx context.Context, c *gpgl.Client, reg *plan.Reg, copies [][][]string, ends []float64, step, feedPast float64) {
	msg := func(m string) {
		a.mu.Lock()
		a.run.Message = m
		a.mu.Unlock()
		a.changed()
	}
	fail := func(err error) {
		res := "failed"
		if errors.Is(err, context.Canceled) {
			res = "stopped"
		}
		c.ResetMarks(context.Background())
		a.finishRun(res, err.Error())
	}
	n := len(copies)
	for k, sets := range copies {
		tag := ""
		if n > 1 {
			tag = fmt.Sprintf("copy %d of %d: ", k+1, n)
		}
		if k > 0 {
			// leave mark mode and move to just before the next copy's marks
			msg(tag + "moving to the next copy's marks")
			if err := c.FinishMarks(ctx, *reg, step-0.4); err != nil {
				fail(err)
				return
			}
			if err := a.waitReady(ctx, c); err != nil {
				fail(err)
				return
			}
		}
		if reg.Rows > 2 {
			msg(fmt.Sprintf("%ssending — the cutter reads the marks section by section (%d sections)", tag, reg.Rows-1))
		} else {
			msg(tag + "the cutter is reading the marks…")
			err := c.ReadMarks(ctx, *reg, func(m string) { msg(tag + m) })
			if err == nil {
				a.logf("%smarks read", tag)
				err = a.waitReady(ctx, c)
			}
			if err != nil {
				fail(err)
				return
			}
		}
		for i, cmds := range sets {
			if i > 0 {
				msg(fmt.Sprintf("%slayer %d of %d cut — waiting for the cutter", tag, i, len(sets)))
				if err := a.waitReady(ctx, c); err != nil {
					fail(err)
					return
				}
			}
			err := c.Send(ctx, cmds, func(p gpgl.Progress) {
				a.mu.Lock()
				a.run.Sent, a.run.Total = p.Sent, p.Total
				a.run.Message = fmt.Sprintf("%ssending %d%%", tag, p.Sent*100/max(1, p.Total))
				a.cutter.Status, a.cutter.StatusText = p.Status, gpgl.StatusText(p.Status)
				a.mu.Unlock()
				a.changed()
			})
			if err != nil {
				fail(err)
				return
			}
		}
		msg(tag + "all data sent — the cutter is working")
		if err := a.waitReady(ctx, c); err != nil {
			fail(err)
			return
		}
		if n > 1 {
			a.logf("%scut", tag)
		}
	}
	// after the last copy: leave mark mode and feed past the job
	if err := c.FinishMarks(ctx, *reg, ends[n-1]+feedPast); err != nil {
		fail(err)
		return
	}
	a.finishRun("done", "")
}

// qty: how many copies the job cuts (mark jobs: rows only).
func qty(j *Job) int {
	if j.Plan != nil && j.Plan.RegJob != nil {
		return max(1, j.Opt.Rows)
	}
	return max(1, j.Opt.Rows) * max(1, j.Opt.Cols)
}

// regOverhead: reading the 4 marks (~26 s on the FC8600) and the feed-out.
const regOverhead = 30.0

// estimate returns the run time for a job with the condition in use, in
// seconds: the motion model × the factor learned from real cuts, plus the
// fixed time for reading marks. Called with a.mu held.
func (a *App) estimate(j *Job) (total, raw, over float64) {
	if j == nil || j.Plan == nil {
		return 0, 0, 0
	}
	cond := a.settings.Condition
	if cond == 0 {
		cond = a.cutter.Condition
	}
	speed, acc := 25.0, 1
	for _, c := range a.cutter.Conditions {
		if c.No == cond {
			if v, err := strconv.ParseFloat(c.Speed, 64); err == nil && v > 0 {
				speed = v
			}
			if v, err := strconv.Atoi(c.Accel); err == nil && v > 0 {
				acc = v
			}
		}
	}
	raw = plan.Estimate(j.Plan, speed, acc)
	if r := j.Plan.RegJob; r != nil {
		over = regOverhead
		if r.Rows > 2 {
			over += float64(r.Rows-2) * 15 // each next section: 2 more marks
		}
		if j.Plan.RegCopies > 1 {
			over *= float64(j.Plan.RegCopies) // each copy reads its own marks
		}
	}
	f := a.settings.TimeFactor
	if f <= 0 {
		f = 1
	}
	return raw*f + over, raw, over
}

func clock(sec float64) string {
	n := int(math.Round(sec))
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

func (a *App) disconnect() {
	a.mu.Lock()
	if a.pollStop != nil {
		close(a.pollStop)
		a.pollStop = nil
	}
	a.cutter.Connected = false
	a.cutter.Status, a.cutter.StatusText = "", "—"
	a.mu.Unlock()
	a.logf("disconnected")
}

func (a *App) poll(stop chan struct{}) {
	fails := 0
	for {
		a.mu.Lock()
		every := time.Duration(math.Max(1, a.settings.PollSeconds) * float64(time.Second))
		a.mu.Unlock()
		select {
		case <-stop:
			return
		case <-time.After(every):
		}
		a.mu.Lock()
		sending := a.run.Busy && !a.run.Waiting
		c := a.client()
		a.mu.Unlock()
		if sending {
			continue // never interrupt a job transfer
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		st, err := c.Status(ctx)
		cancel()
		a.mu.Lock()
		old := a.cutter.Status
		if err != nil {
			fails++
			if fails >= 3 && a.cutter.Connected {
				a.cutter.Connected = false
				a.cutter.Error = err.Error()
				a.mu.Unlock()
				a.logf("lost the cutter: %v", err)
				a.changed()
				continue
			}
			a.mu.Unlock()
			continue
		}
		if !a.cutter.Connected {
			a.cutter.Connected = true
			a.cutter.Error = ""
		}
		fails = 0
		a.cutter.Status = st
		a.cutter.StatusText = gpgl.StatusText(st)
		a.cutter.Seen = time.Now()
		finished := false
		if a.run.Busy && a.run.Waiting && st == "0" {
			finished = true
		}
		a.mu.Unlock()
		if finished {
			a.finishRun("done", "")
		}
		resync := gpgl.Ready(st) && !a.run.Busy && (a.infoPending || (old != "" && !gpgl.Ready(old)))
		if old != st {
			a.changed()
		}
		if resync {
			go a.syncInfo(true) // media or settings may have changed on the panel
		} else if gpgl.Ready(st) && !a.run.Busy && time.Since(a.mediaChecked) > 4*time.Second {
			// the origin can be moved on the panel without leaving "ready":
			// read the media area again and resize the board when it changed
			a.mediaChecked = time.Now()
			go a.checkMedia()
		}
	}
}

// ---------- running jobs ----------

func (a *App) startRun(kind string) error {
	a.mu.Lock()
	if a.run.Busy {
		a.mu.Unlock()
		return errors.New("a job is already running")
	}
	j := a.job(a.cur)
	if j == nil {
		a.mu.Unlock()
		return errors.New("open a file first")
	}
	if len(j.Plan.Items) == 0 {
		a.mu.Unlock()
		return errors.New("nothing to cut — every layer is switched off")
	}
	cond := a.settings.Condition // 0 = Off: no condition command, the cutter's own settings
	ad := a.settings.Advanced
	reg := j.Plan.RegJob
	feedPast := a.settings.Advanced.FeedPast
	if a.settings.Advanced.AfterJob != "feed" {
		feedPast = 0
	}
	if reg != nil && kind == "frame" {
		a.mu.Unlock()
		return errors.New("Frame is not used with registration marks — the cutter finds the marks itself when you press CUT")
	}
	var sets [][]string
	switch kind {
	case "frame":
		sets = [][]string{gpgl.FrameCommands(j.Plan.Bounds)}
	default:
		end := ad.AfterJob
		if reg != nil || kind != "cut" {
			end = "" // reg jobs feed out after leaving mark mode (FinishMarks)
		}
		byLayer := ad.AfterLayer == "await" && kind == "cut"
		if reg != nil && reg.Rows > 2 {
			byLayer = false // the cutter goes section by section: one stream, as Onyx sends it
		}
		sets = gpgl.CommandSets(j.Plan, cond, kind == "dry", byLayer, end, ad.FeedPast)
	}
	var regSets [][][]string // mark jobs: the command sets of each copy
	var regEnds []float64
	if reg != nil {
		mw := 0.0
		if a.cutter.MediaW > 0 {
			mw = a.cutter.MediaW
		}
		byLayer := ad.AfterLayer == "await" && kind == "cut" && reg.Rows <= 2
		for _, cp := range plan.SplitRegCopies(j.Plan) {
			regSets = append(regSets, gpgl.RegJobSets(gpgl.CommandSets(cp, cond, kind == "dry", byLayer, "", 0), *reg, mw))
			regEnds = append(regEnds, gpgl.JobEnd(cp))
		}
		sets = regSets[0]
	}
	regStep := j.Plan.RegStep
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.run = Run{Busy: true, Kind: kind, JobID: j.ID, Started: time.Now(), Message: "connecting…"}
	if kind == "cut" {
		a.run.Est, a.run.raw, a.run.over = a.estimate(j)
	}
	c := a.client()
	if !ad.SplitSend {
		// the whole job in one connection, as Onyx sends it: the cutter takes
		// the data as fast as it cuts and never waits for the next piece
		c.ConnBytes = 1 << 30
	}
	name := j.Name
	shapes, cutLen := j.Plan.Shapes, j.Plan.CutLen
	a.mu.Unlock()
	a.changed()
	what := map[string]string{"cut": "CUT", "dry": "dry run (tool up)", "frame": "frame (tool up)"}[kind]
	cs := "condition Off (cutter's own settings)"
	if cond > 0 {
		cs = fmt.Sprintf("condition %d", cond)
	}
	a.logf("%s: %s — %d shapes, %.1f in of cutting, %s", what, name, shapes, cutLen, cs)

	if len(sets) > 1 {
		a.logf("%d layers: each is sent when the cutter is ready again", len(sets))
	}
	if reg != nil {
		if reg.Rows > 2 {
			a.logf("registration marks: %d marks in %d rows, %.3f × %.3f in, a row every %.2f in — %d sections, read one by one as the cutter goes", reg.Count, reg.Rows, reg.DistY, reg.DistX, reg.Interval, reg.Rows-1)
		} else {
			a.logf("registration marks: %d marks, %.3f × %.3f in apart — the cutter reads them first", reg.Count, reg.DistY, reg.DistX)
		}
	}
	if reg != nil {
		go a.runReg(ctx, c, reg, regSets, regEnds, regStep, feedPast)
		return nil
	}
	go func() {
		var err error
		if kind == "frame" {
			err = c.SendRaw(ctx, sets[0])
		} else {
			for n, cmds := range sets {
				if n > 0 {
					// After cutting a layer: await cutter ready
					a.mu.Lock()
					a.run.Message = fmt.Sprintf("layer %d of %d cut — waiting for the cutter", n, len(sets))
					a.mu.Unlock()
					a.changed()
					if err = a.waitReady(ctx, c); err != nil {
						break
					}
				}
				label := ""
				if len(sets) > 1 {
					label = fmt.Sprintf("layer %d/%d: ", n+1, len(sets))
				}
				err = c.Send(ctx, cmds, func(p gpgl.Progress) {
					a.mu.Lock()
					a.run.Sent, a.run.Total = p.Sent, p.Total
					a.run.Message = fmt.Sprintf("%ssending %d%%", label, p.Sent*100/max(1, p.Total))
					a.cutter.Status, a.cutter.StatusText = p.Status, gpgl.StatusText(p.Status)
					a.mu.Unlock()
					a.changed()
				})
				if err != nil {
					break
				}
			}
		}
		if err != nil {
			res := "failed"
			if errors.Is(err, context.Canceled) {
				res = "stopped"
			}
			a.finishRun(res, err.Error())
			return
		}
		a.mu.Lock()
		a.run.Waiting = true
		a.run.Message = "all data sent — the cutter is working"
		connected := a.cutter.Connected
		a.mu.Unlock()
		a.changed()
		if !connected || kind == "frame" {
			a.finishRun("done", "")
		}
	}()
	return nil
}

// waitReady polls the cutter until it reports ready (status 0).
func (a *App) waitReady(ctx context.Context, c *gpgl.Client) error {
	time.Sleep(1500 * time.Millisecond) // let the cutter start on what it got
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		st, err := c.Status(cctx)
		cancel()
		if err == nil {
			a.mu.Lock()
			a.cutter.Status, a.cutter.StatusText = st, gpgl.StatusText(st)
			a.mu.Unlock()
			a.changed()
			if st == "0" {
				return nil
			}
		}
	}
}

func (a *App) finishRun(result, msg string) {
	a.mu.Lock()
	if !a.run.Busy {
		a.mu.Unlock()
		return
	}
	r := a.run
	a.run = Run{JobID: r.JobID, Message: map[string]string{"done": "finished", "failed": "failed: " + msg, "stopped": "stopped"}[result]}
	took := time.Since(r.Started).Seconds()
	a.run.Est = took // after the run: how long it took
	learned := ""
	if result == "done" && r.Kind == "cut" && r.raw > 10 && took-r.over > 5 {
		// learn: real time / motion estimate, half old and half new
		f := a.settings.TimeFactor
		if f <= 0 {
			f = 1
		}
		nf := math.Max(0.3, math.Min(5, 0.5*f+0.5*(took-r.over)/r.raw))
		a.settings.TimeFactor = nf
		learned = fmt.Sprintf("took %s (estimated %s) — time estimates adjusted to the real cutter", clock(took), clock(r.Est))
		a.saveSettings()
	}
	j := a.job(r.JobID)
	h := HistoryEntry{Time: r.Started, Kind: r.Kind, Result: result, Seconds: time.Since(r.Started).Seconds()}
	if j != nil {
		h.File, h.Shapes, h.CutInch = j.Name, j.Plan.Shapes, math.Round(j.Plan.CutLen*10)/10
		switch {
		case result == "failed":
			j.Status = "failed"
		case r.Kind == "cut" && result == "done":
			j.Status = "cut"
			j.Cuts++
			if j.Comb != nil { // the jobs in it are cut too
				for _, id := range j.Comb.Members {
					if m := a.job(id); m != nil {
						m.Status = "cut"
						m.Cuts++
					}
				}
			}
		case r.Kind == "dry" && result == "done" && j.Status == "":
			j.Status = "dry"
		}
	}
	h.Cond = a.settings.Condition
	if h.Cond == 0 {
		h.Cond = a.cutter.Condition
	}
	if r.Kind != "frame" {
		a.history = append(a.history, h)
		if len(a.history) > 2000 {
			a.history = a.history[len(a.history)-2000:]
		}
		b, _ := json.MarshalIndent(a.history, "", " ")
		os.WriteFile(filepath.Join(a.dir, "graphteccutter-history.json"), b, 0644)
	}
	a.mu.Unlock()
	if msg != "" {
		a.logf("%s: %s", r.Kind, msg)
	} else {
		a.logf("%s %s (%s)", r.Kind, result, clock(h.Seconds))
	}
	if learned != "" {
		a.logf("%s", learned)
	}
	a.changed()
}

func (a *App) stop() {
	a.mu.Lock()
	c := a.cancel
	waiting := a.run.Waiting
	a.mu.Unlock()
	if c != nil {
		c()
	}
	if waiting {
		a.finishRun("stopped", "")
	}
	a.logf("STOP pressed — no more data is sent. Data already in the cutter's buffer is still cut: press PAUSE on the cutter and clear the buffer to halt it.")
}

// ---------- HTTP ----------

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/state", a.hState)
	mux.HandleFunc("/api/plan", a.hPlan)
	mux.HandleFunc("/api/events", a.hEvents)
	mux.HandleFunc("/api/open", a.hOpen)
	mux.HandleFunc("/api/queue/select", a.hSelect)
	mux.HandleFunc("/api/queue/remove", a.hRemove)
	mux.HandleFunc("/api/combine", a.hCombine)
	mux.HandleFunc("/api/separate", a.hSeparate)
	mux.HandleFunc("/api/options", a.hOptions)
	mux.HandleFunc("/api/edit", a.hEdit)
	mux.HandleFunc("/api/connect", func(w http.ResponseWriter, r *http.Request) { go a.connect(); ok(w) })
	mux.HandleFunc("/api/disconnect", func(w http.ResponseWriter, r *http.Request) { a.disconnect(); ok(w) })
	mux.HandleFunc("/api/cut", func(w http.ResponseWriter, r *http.Request) {
		kind := "cut"
		if r.URL.Query().Get("dry") == "1" {
			kind = "dry"
		}
		if err := a.startRun(kind); err != nil {
			fail(w, err)
			return
		}
		ok(w)
	})
	mux.HandleFunc("/api/frame", func(w http.ResponseWriter, r *http.Request) {
		if err := a.startRun("frame"); err != nil {
			fail(w, err)
			return
		}
		ok(w)
	})
	mux.HandleFunc("/api/condset", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Field string `json:"field"`
			Value int    `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			fail(w, err)
			return
		}
		if err := a.setCondition(q.Field, q.Value); err != nil {
			a.logf("could not change %s on the cutter: %v", q.Field, err)
			fail(w, err)
			return
		}
		ok(w)
	})
	mux.HandleFunc("/api/stop", func(w http.ResponseWriter, r *http.Request) { a.stop(); ok(w) })
	mux.HandleFunc("/api/settings", a.hSettings)
	mux.HandleFunc("/api/history", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		h := append([]HistoryEntry(nil), a.history...)
		a.mu.Unlock()
		sort.Slice(h, func(i, j int) bool { return h[i].Time.After(h[j].Time) })
		if len(h) > 200 {
			h = h[:200]
		}
		writeJSON(w, h)
	})
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		ok(w)
		if a.Quit != nil {
			go func() { time.Sleep(150 * time.Millisecond); a.Quit() }()
		}
	})
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}
func ok(w http.ResponseWriter) { writeJSON(w, map[string]any{"ok": true}) }
func fail(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(400)
	json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
}

type layerView struct {
	doc.Layer
	Cut bool `json:"cut"`
}

func (a *App) hState(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var js []map[string]any
	for _, j := range a.jobs {
		v := map[string]any{"id": j.ID, "name": j.Name, "status": j.Status, "cuts": j.Cuts,
			"w": j.Plan.Bounds.W(), "h": j.Plan.Bounds.H(), "shapes": j.Plan.Shapes, "marks": len(j.Doc.Marks), "qty": qty(j),
			"reg": j.Plan.RegJob != nil}
		if j.Comb != nil {
			v["members"], v["pieces"], v["stale"] = j.Comb.Members, len(j.Doc.Parts), j.Comb.Stale
		}
		js = append(js, v)
	}
	st := map[string]any{"version": Version, "rev": a.rev, "jobs": js, "current": a.cur,
		"cutter": a.cutter, "run": a.run, "settings": a.settings, "log": a.logLines}
	if j := a.job(a.cur); j != nil {
		var layers []layerView
		for _, l := range j.Doc.Layers {
			on, set := j.Opt.Layers[l.Name]
			layers = append(layers, layerView{Layer: l, Cut: !l.Marks && (!set || on)})
		}
		est, _, _ := a.estimate(j)
		st["job"] = map[string]any{"id": j.ID, "name": j.Name, "format": j.Doc.Format, "layers": layers,
			"info": j.Doc.Info, "warnings": j.Doc.Warnings, "options": j.Opt, "planRev": j.Rev,
			"canUndo": len(j.undo) > 0, "canRedo": len(j.redo) > 0, "dups": len(j.Plan.Dups), "dupsKept": j.DupsKept,
			"stats": map[string]any{"w": j.Plan.Bounds.W(), "h": j.Plan.Bounds.H(), "cutLen": j.Plan.CutLen,
				"travel": j.Plan.TravelLen, "shapes": j.Plan.Shapes, "weed": j.Plan.WeedCount, "small": j.Plan.Small,
				"marks": len(j.Doc.Marks), "reg": j.Plan.RegJob, "bounds": j.Plan.Bounds, "scale": j.Plan.Scale, "scaleY": j.Plan.ScaleY,
				"welded": j.Plan.Welded, "est": est}}
	}
	mw, ml := a.media()
	st["media"] = map[string]any{"w": mw, "l": ml}
	writeJSON(w, st)
}

// hPlan returns the current job's cut list for drawing (rounded to 0.001").
func (a *App) hPlan(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	j := a.job(a.cur)
	if j == nil {
		a.mu.Unlock()
		writeJSON(w, map[string]any{})
		return
	}
	p := j.Plan
	rev := j.Rev
	parts := j.Doc.Parts
	a.mu.Unlock()
	type it struct {
		P   []float64 `json:"p"`
		C   bool      `json:"c,omitempty"`
		K   string    `json:"k"`
		L   string    `json:"l,omitempty"`
		Col string    `json:"col,omitempty"`
		S   bool      `json:"s,omitempty"`
		D   bool      `json:"d,omitempty"`
		Cp  int       `json:"cp,omitempty"`
		Pt  int       `json:"pt,omitempty"`
		Src int       `json:"src"`
		G   int       `json:"g"`
	}
	var items []it
	for _, x := range p.Items {
		pts := make([]float64, 0, len(x.Pts)*2)
		for _, q := range x.Pts {
			pts = append(pts, math.Round(q.X*1000)/1000, math.Round(q.Y*1000)/1000)
		}
		items = append(items, it{P: pts, C: x.Closed, K: x.Kind, L: x.Layer, Col: x.Color, S: x.Small, D: x.Dup, Src: x.Src, G: x.Group, Cp: x.Copy, Pt: x.Part})
	}
	var skipped []it
	for _, x := range p.Skipped {
		pts := make([]float64, 0, len(x.Pts)*2)
		for _, q := range x.Pts {
			pts = append(pts, math.Round(q.X*1000)/1000, math.Round(q.Y*1000)/1000)
		}
		skipped = append(skipped, it{P: pts, C: x.Closed, K: "skip", L: x.Layer, Src: x.Src, G: x.Group})
	}
	var marks []map[string]any
	for _, m := range p.Marks {
		marks = append(marks, map[string]any{"x": m.At.X, "y": m.At.Y, "box": m.Box, "kind": m.Kind})
	}
	writeJSON(w, map[string]any{"rev": rev, "items": items, "skipped": skipped, "marks": marks, "reg": p.RegJob, "regStep": p.RegStep, "bounds": p.Bounds, "parts": parts})
}

func (a *App) hEvents(w http.ResponseWriter, r *http.Request) {
	fl, okf := w.(http.Flusher)
	if !okf {
		http.Error(w, "no streaming", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	ch := make(chan int, 1)
	a.mu.Lock()
	a.subs[ch] = true
	rev := a.rev
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.subs, ch); a.mu.Unlock() }()
	fmt.Fprintf(w, "data: %d\n\n", rev)
	fl.Flush()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case v := <-ch:
			time.Sleep(40 * time.Millisecond) // coalesce bursts
			select {
			case v = <-ch:
			default:
			}
			fmt.Fprintf(w, "data: %d\n\n", v)
			fl.Flush()
		case <-tick.C:
			fmt.Fprintf(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

func (a *App) hOpen(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(256 << 20); err != nil {
		fail(w, err)
		return
	}
	var errs []string
	opened := 0
	for _, fh := range r.MultipartForm.File["files"] {
		f, err := fh.Open()
		if err != nil {
			errs = append(errs, fh.Filename+": "+err.Error())
			continue
		}
		data, _ := io.ReadAll(f)
		f.Close()
		j, err := a.open(fh.Filename, data)
		if err != nil {
			errs = append(errs, fh.Filename+": "+err.Error())
			a.logf("could not open %s: %v", fh.Filename, err)
			continue
		}
		opened++
		a.logf("opened %s (%s): %d paths, %d marks, %.2f × %.2f in", j.Name, j.Doc.Format, len(j.Doc.Paths), len(j.Doc.Marks), j.Plan.Bounds.W(), j.Plan.Bounds.H())
		for _, w := range j.Doc.Warnings {
			a.logf("%s: %s", j.Name, w)
		}
		a.mu.Lock()
		conn := a.cutter.Connected
		a.mu.Unlock()
		if conn {
			go a.syncInfo(true)
		}
	}
	a.changed()
	if opened == 0 && len(errs) > 0 {
		fail(w, errors.New(strings.Join(errs, "\n")))
		return
	}
	writeJSON(w, map[string]any{"ok": true, "errors": errs})
}

func idParam(r *http.Request) int {
	var body struct {
		ID int `json:"id"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	if body.ID == 0 {
		body.ID, _ = strconv.Atoi(r.URL.Query().Get("id"))
	}
	return body.ID
}

func (a *App) hSelect(w http.ResponseWriter, r *http.Request) {
	id := idParam(r)
	a.mu.Lock()
	if a.job(id) != nil {
		a.cur = id
	}
	a.mu.Unlock()
	a.changed()
	ok(w)
}

func (a *App) hRemove(w http.ResponseWriter, r *http.Request) {
	id := idParam(r)
	a.mu.Lock()
	run := a.job(a.run.JobID)
	if a.run.Busy && (a.run.JobID == id || run != nil && run.Comb != nil && has(run.Comb.Members, id)) {
		a.mu.Unlock()
		fail(w, errors.New("this job is running"))
		return
	}
	for i, j := range a.jobs {
		if j.ID == id {
			a.jobs = append(a.jobs[:i], a.jobs[i+1:]...)
			break
		}
	}
	a.dropMember(id)
	if a.job(a.cur) == nil {
		a.cur = 0
		if n := len(a.jobs); n > 0 {
			a.cur = a.jobs[n-1].ID
		}
	}
	a.mu.Unlock()
	a.changed()
	ok(w)
}

// hOptions replaces the current job's options and rebuilds its plan.
// {"options": {...}, "remember": true} also keeps them as defaults.
func (a *App) hOptions(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Options  plan.Options `json:"options"`
		Remember bool         `json:"remember"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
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
	if body.Options.Layers == nil {
		body.Options.Layers = map[string]bool{}
	}
	if body.Options.Ref == nil || j.Comb != nil {
		body.Options.Ref = j.Opt.Ref
	}
	j.Opt = body.Options
	a.rebuild(j)
	if j.Comb == nil {
		a.memberChanged(j.ID)
	}
	// Remember the layer choices and the two cut settings that live in the
	// Settings window. Weeding, gaps and position are NOT carried over: new
	// files start from the defaults set in Settings.
	d := &a.settings.Defaults
	if d.Layers == nil {
		d.Layers = map[string]bool{}
	}
	for k, v := range j.Opt.Layers {
		d.Layers[k] = v
	}
	d.Order, d.Overcut, d.SmallArea, d.SmallSize = j.Opt.Order, j.Opt.Overcut, j.Opt.SmallArea, j.Opt.SmallSize
	a.saveSettings()
	a.mu.Unlock()
	a.changed()
	ok(w)
}

func (a *App) hSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		a.mu.Lock()
		s := a.settings
		a.mu.Unlock()
		writeJSON(w, s)
		return
	}
	var s Settings
	a.mu.Lock()
	s = a.settings
	a.mu.Unlock()
	if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
		fail(w, err)
		return
	}
	if _, _, err := net.SplitHostPort(s.Addr); err != nil {
		s.Addr = strings.TrimSpace(s.Addr) + ":9100"
	}
	if s.BlockSize < 200 {
		s.BlockSize = 1900
	}
	if s.ConnBytes < s.BlockSize {
		s.ConnBytes = 24000
	}
	d := &s.Defaults
	for _, v := range []*float64{&d.GapH, &d.GapV, &d.Weed.BorderMargin, &d.Weed.LineSpacing, &d.Weed.Clearance, &d.Weed.BoxMargin, &d.Weed.InsideMin} {
		if *v < 0 {
			*v = 0
		}
	}
	if d.Weed.LineSpacing < 0.25 {
		d.Weed.LineSpacing = plan.Defaults().Weed.LineSpacing
	}
	if s.Units != "mm" {
		s.Units = "in"
	}
	if s.Theme != "dark" {
		s.Theme = "light"
	}
	a.mu.Lock()
	if s.Theme != a.settings.Theme {
		s.ThemeChosen = true
	}
	addrChanged := s.Addr != a.settings.Addr
	smallChanged := s.Defaults.SmallSize != a.settings.Defaults.SmallSize || s.Defaults.SmallArea != a.settings.Defaults.SmallArea
	a.settings = s
	for _, j := range a.jobs {
		if smallChanged {
			j.Opt.SmallSize, j.Opt.SmallArea = s.Defaults.SmallSize, s.Defaults.SmallArea
		}
		a.rebuild(j)
	}
	a.saveSettings()
	a.mu.Unlock()
	a.changed()
	if addrChanged {
		go a.connect()
	}
	ok(w)
}

var _ = geom.Pt{}
