package gpgl

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"graphteccutter/internal/importer"
	"graphteccutter/internal/plan"
	"graphteccutter/internal/sim"
)

// Every coordinate CM3 sent must come out of Num() identically.
func TestNumberFormatMatchesCM3(t *testing.T) {
	b, _ := os.ReadFile("../../testdata/cm3_job_part1.bin")
	re := regexp.MustCompile(`[MD](-?[\d.]+),(-?[\d.]+)\x03`)
	n := 0
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		for _, s := range m[1:] {
			v, _ := strconv.ParseFloat(s, 64)
			back, _ := strconv.ParseFloat(Num(v), 64)
			if back != v || (strings.Contains(Num(v), ".") && len(Num(v))-strings.Index(Num(v), ".") != 3) {
				t.Fatalf("Num(%v)=%q, CM3 sent %q", v, Num(v), s)
			}
			n++
		}
	}
	if !strings.HasPrefix(strings.ReplaceAll(string(b), "\x1b.v:\x1b.C2;1:", ""), "\x1b.v:\x1b.C1:\x1b.v:TC38\x03TC1002,1,6\x03L0,0,0,0,0\x03B400\x03M") {
		t.Fatal("CM3 header differs from Header()")
	}
	t.Logf("%d numbers match CM3", n)
}

func TestParseConditions(t *testing.T) {
	raw, _ := os.ReadFile("../sim/fc8600_conditions.txt")
	cs, set := ParseConditions(string(raw))
	if len(cs) != 8 || !cs[5].Active || cs[5].Speed != "25" || cs[5].Force != "22" {
		t.Fatalf("bad parse: %+v", cs)
	}
	t.Logf("model=%q lan ip=%q armsType=%q", set["MODEL"], set["LAN/IP ADDRESS192.168.  1.154"], set["ARMS/MARK TYPE"])
}

func TestSendThroughSimulator(t *testing.T) {
	var logs []string
	s := &sim.Sim{Addr: "127.0.0.1:0", OutDir: t.TempDir(), Log: func(m string) { logs = append(logs, m) }}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := &Client{Addr: s.Addr, Timeout: 2 * time.Second}
	info, err := c.ReadInfo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("info: model=%q status=%q cond=%d n=%d area=%q", info.Model, info.Status, info.Condition, len(info.Conditions), info.Area)
	if info.Condition != 6 || len(info.Conditions) != 8 {
		t.Fatal("bad info")
	}

	data, _ := os.ReadFile("../../testdata/onyx.xml")
	d, err := importer.Open("onyx.xml", data)
	if err != nil {
		t.Fatal(err)
	}
	o := plan.Defaults()
	o.Weed.Border = true
	p := plan.Build(d, o)
	cmds := Commands(p, 4, false)
	var prog []Progress
	if err := c.Send(context.Background(), cmds, func(pr Progress) { prog = append(prog, pr) }); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.Jobs() == 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	for _, l := range logs {
		t.Log(l)
	}
	if s.Jobs() != 1 {
		t.Fatal("simulator got no job")
	}
	last := prog[len(prog)-1]
	if last.Sent != last.Total {
		t.Fatalf("progress %d/%d", last.Sent, last.Total)
	}
	info2, _ := c.ReadInfo(context.Background())
	if info2.Condition != 4 {
		t.Fatalf("condition not switched: %d", info2.Condition)
	}
	t.Logf("commands=%d blocks=%d", len(cmds), len(Blocks(cmds, 1900)))
}
