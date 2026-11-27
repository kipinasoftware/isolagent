package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kipinasoftware/isolagent/internal/egress"
	"github.com/kipinasoftware/isolagent/internal/instance"
	"github.com/kipinasoftware/isolagent/internal/proto"
)

// fakeQuery is the guest as the control server in supervisor_test.go
// reports it: guestQueries over a fake agent.
var fakeQuery = guestQueries(func(op string, _ ...string) (proto.Response, error) {
	if op == "procs" {
		return proto.Response{Output: `{"cpus":2,"cpu_total":1000,"list":[{"pid":1,"name":"agentd","rss":4096,"ticks":7}]}`}, nil
	}
	return proto.Response{Output: `{"cpus":2,"cpu_total":1000,"cpu_idle":400,"mem_total":4294967296,"mem_avail":3221225472}`}, nil
})

func TestControlGuest(t *testing.T) {
	sock, _, _ := controlServer(t, nil)
	var s proto.Stats
	if err := requestGuest(sock, "stats", 5*time.Second, &s); err != nil {
		t.Fatal(err)
	}
	if want := (proto.Stats{CPUs: 2, CPUTotal: 1000, CPUIdle: 400, MemTotal: 4 << 30, MemAvail: 3 << 30}); s != want {
		t.Errorf("got %+v, want %+v", s, want)
	}
	var p proto.Procs
	if err := requestGuest(sock, "procs", 5*time.Second, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.List) != 1 || p.List[0] != (proto.Proc{PID: 1, Name: "agentd", RSS: 4096, Ticks: 7}) {
		t.Errorf("procs %+v", p)
	}
	if err := requestGuest(filepath.Join(t.TempDir(), "nobody.sock"), "stats", time.Second, &s); err == nil {
		t.Error("stats from a missing socket succeeded")
	}
}

func TestGuestCache(t *testing.T) {
	calls := 0
	c := &guestCache[proto.Stats]{call: func() (proto.Response, error) {
		calls++
		return proto.Response{Output: `{"cpus":2,"mem_total":100,"extra":"dropped"}`}, nil
	}}
	for range 2 {
		out, err := c.get()
		var s proto.Stats
		if err != nil || json.Unmarshal(out, &s) != nil || s.CPUs != 2 || s.MemTotal != 100 || strings.Contains(string(out), "extra") {
			t.Fatalf("got %s %v", out, err)
		}
	}
	if calls != 1 {
		t.Errorf("%d guest calls for two requests within 1s", calls)
	}
	// Anything but the type's JSON from the guest is an error, not passed on.
	c = &guestCache[proto.Stats]{call: func() (proto.Response, error) { return proto.Response{Output: "ok\nhi"}, nil }}
	if _, err := c.get(); err == nil {
		t.Error("garbage from the guest accepted")
	}
	c = &guestCache[proto.Stats]{call: func() (proto.Response, error) { return proto.Response{}, errors.New("unknown op stats") }}
	if _, err := c.get(); err == nil {
		t.Error("guest error lost")
	}
	// A newline in a guest string stays escaped: the reply is one line.
	pc := &guestCache[proto.Procs]{call: func() (proto.Response, error) {
		return proto.Response{Output: `{"list":[{"pid":1,"cmd":"a\nok {}"}]}`}, nil
	}}
	if out, err := pc.get(); err != nil || strings.Contains(string(out), "\n") {
		t.Errorf("got %q %v", out, err)
	}
}

func TestCPUPercent(t *testing.T) {
	a := proto.Stats{CPUTotal: 1000, CPUIdle: 800}
	for _, c := range []struct {
		cur  proto.Stats
		want float64
	}{
		{proto.Stats{CPUTotal: 1200, CPUIdle: 850}, 75},
		{proto.Stats{CPUTotal: 1200, CPUIdle: 1000}, 0},
		{a, 0}, // no time passed
		{proto.Stats{CPUTotal: 10, CPUIdle: 5}, 0}, // guest rebooted
	} {
		if got := cpuPercent(a, c.cur); got != c.want {
			t.Errorf("%+v: %v, want %v", c.cur, got, c.want)
		}
	}
}

// startedSandbox makes configDir hold one running instance, locked by this
// process, with an egress log.
func startedSandbox(t *testing.T, configDir, name string) (logPath string) {
	t.Helper()
	dir := filepath.Join(configDir, "isolagent", "instances", name)
	l, ok, err := instance.TryLock(dir) // flock is per open file: this process's List sees it held
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	t.Cleanup(l.Release)
	if err := instance.WriteInfo(dir, instance.Info{Name: name, Flavor: "claude-sandbox", Started: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	return instance.EgressLog(configDir, name)
}

func TestTopSample(t *testing.T) {
	configDir := t.TempDir()
	logPath := startedSandbox(t, configDir, "claude-sandbox-abc")
	os.MkdirAll(filepath.Dir(logPath), 0o700)
	allow := "2026-10-11T12:00:00.123Z ALLOW CONNECT api.github.com:443 rule=.github.com\n"
	deny := `2026-10-11T12:00:01.456Z DENY  CONNECT example.com:443 reason="no rule matches example.com"` + "\n"
	os.WriteFile(logPath, []byte(allow), 0o600) // before top started: not counted

	n := uint64(0)
	ts := &topState{configDir: configDir, stats: func(string) (proto.Stats, error) {
		n += 100
		return proto.Stats{CPUTotal: 10 * n, CPUIdle: 5 * n, MemTotal: 1 << 30}, nil
	}}
	now := time.Now()
	rows, err := ts.sample(now)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %v, %v", rows, err)
	}

	f, _ := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(allow + deny[:20]) // the deny line is half written
	rows, _ = ts.sample(now)
	if r := rows[0]; r.allow != 1 || r.deny != 0 || len(r.cpu) != 1 || r.cpu[0] != 50 {
		t.Errorf("after one line: %+v", r)
	}
	f.WriteString(deny[20:])
	f.Close()
	rows, _ = ts.sample(now)
	if r := rows[0]; r.allow != 1 || r.deny != 1 || r.denied != now {
		t.Errorf("after the rest of the deny line: %+v", r)
	}

	// The panel has the line from before top started too, and why the deny was.
	if d := rows[0].dests["api.github.com:443"]; d == nil || d.allow != 2 || d.note != ".github.com" {
		t.Errorf("api.github.com: %+v", d)
	}
	if d := rows[0].dests["example.com:443"]; d == nil || d.deny != 1 || d.verdict != "DENY" || d.note != "no rule matches example.com" {
		t.Errorf("example.com: %+v", d)
	}

	var out bytes.Buffer
	topTable(rows, now, &out)
	if s := out.String(); !strings.Contains(s, "claude-sandbox-abc") || !strings.Contains(s, "50%") || !strings.Contains(s, "1/1") || strings.Contains(s, "\x1b") {
		t.Errorf("table:\n%s", s)
	}

	ts.flavor = "opencode-dev"
	if rows, _ := ts.sample(now); len(rows) != 0 {
		t.Errorf("flavor filter kept %d rows", len(rows))
	}
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

func TestTopFrame(t *testing.T) {
	now := time.Date(2026, 11, 24, 13, 45, 2, 0, time.UTC)
	rows := []*topRow{
		{name: "claude-sandbox-0123456789abcdef", flavor: "claude-sandbox", started: now.Add(-time.Hour), cur: &proto.Stats{MemTotal: 4 << 30, MemAvail: 3 << 30, DiskTotal: 20 << 30, DiskFree: 10 << 30}, cpu: []float64{0, 50, 100}, deny: 1, denied: now},
		{name: "opencode-dev-1", flavor: "opencode-dev"}, // no stats yet
	}
	// Every line is exactly the screen's width, at any size, and the box
	// fills the screen.
	for _, size := range [][2]int{{40, 3}, {80, 24}, {200, 10}, {5, 1}} {
		f := topFrame(rows, errors.New("boom"), now, 2*time.Second, size[0], size[1], true, topView{})
		lines := strings.Split(f, "\n")
		w, h := max(size[0], 20), max(size[1], 3)
		if len(lines) != h {
			t.Errorf("%v: %d lines", size, len(lines))
		}
		for _, l := range lines {
			if n := utf8.RuneCountInString(ansi.ReplaceAllString(l, "")); n != w {
				t.Errorf("%v: line of %d runes: %q", size, n, l)
			}
		}
	}

	wide := topFrame(rows, nil, now, 2*time.Second, 200, 10, true, topView{})
	plain := ansi.ReplaceAllString(wide, "")
	for _, want := range []string{"╭─ isolagent top ─", "2 running", "13:45:02", "▁▅█ 100%", "■■■■■■ 1.0/4.0G", "10.0/20.0G", "1h00m", "opencode-dev-1", "0/1", "q quit ─╯"} {
		if !strings.Contains(plain, want) {
			t.Errorf("frame lacks %q:\n%s", want, plain)
		}
	}
	// A just-denied sandbox's name is in the alert color; full bars run into red.
	for _, want := range []string{"\x1b[" + stAlert + "mclaude-sandbox-", "\x1b[" + stBad + "m█"} {
		if !strings.Contains(wide, want) {
			t.Errorf("frame lacks %q", want)
		}
	}
	if strings.Contains(topFrame(rows, nil, now, time.Second, 80, 24, false, topView{}), "\x1b") {
		t.Error("escape codes with color off")
	}
	if !strings.Contains(topFrame(nil, nil, now, time.Second, 80, 24, true, topView{}), "no sandboxes running") {
		t.Error("empty frame says nothing")
	}
}

func TestUptime(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Second:               "45s",
		12*time.Minute + 5*time.Second: "12m05s",
		3*time.Hour + 7*time.Minute:    "3h07m",
		117*time.Hour + 6*time.Minute:  "4d21h",
	} {
		if got := uptime(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

func TestParseKeys(t *testing.T) {
	got := parseKeys("j\x1b[Ak\x1bOBe\r\x1b\x03x\x1b[1;5C")
	want := []string{"down", "up", "up", "down", "egress", "egress", "close", "quit"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTopViewKeys(t *testing.T) {
	rows := []*topRow{{name: "a"}, {name: "b"}}
	var v topView
	v.fix(rows)
	if v.sel != "a" {
		t.Fatalf("selected %q", v.sel)
	}
	for _, k := range []string{"down", "down", "egress"} { // stops at the last
		v.key(k, rows)
	}
	if v.sel != "b" || v.panel != "egress" {
		t.Errorf("after down down e: %+v", v)
	}
	v.key("up", rows)
	v.key("close", rows)
	if v.sel != "a" || v.panel != "" {
		t.Errorf("after up esc: %+v", v)
	}
	v.fix(rows[1:]) // a stopped
	if v.sel != "b" {
		t.Errorf("selection after a stopped: %q", v.sel)
	}
}

func TestEgressPanel(t *testing.T) {
	now := time.Date(2026, 11, 24, 13, 45, 2, 0, time.UTC)
	r := &topRow{name: "claude-sandbox-abc", flavor: "claude-sandbox"}
	r.addDest(egress.Entry{Time: now.Add(-time.Minute), Verdict: "ALLOW", Dest: "api.github.com:443", Rule: ".github.com"})
	r.addDest(egress.Entry{Time: now, Verdict: "DENY", Dest: "evil.example:443", Reason: "no rule\x1b[2Jmatches"})
	rows := []*topRow{r, {name: "other"}}
	f := topFrame(rows, nil, now, time.Second, 100, 20, true, topView{sel: r.name, panel: "egress"})
	lines := strings.Split(f, "\n")
	if len(lines) != 20 {
		t.Fatalf("%d lines", len(lines))
	}
	plain := ansi.ReplaceAllString(f, "")
	if strings.Count(plain, "╭─") != 2 || !strings.Contains(plain, " egress claude-sandbox-abc ") || !strings.Contains(plain, "e close") {
		t.Errorf("no egress box:\n%s", plain)
	}
	// Newest first; the guest's escape sequence is defused.
	deny, allow := strings.Index(plain, "evil.example:443"), strings.Index(plain, "api.github.com:443")
	if deny < 0 || allow < deny || !strings.Contains(plain, "no rule?[2Jmatches") {
		t.Errorf("panel:\n%s", plain)
	}
	if !strings.Contains(f, "\x1b["+stAlert+"mevil.example:443") {
		t.Error("denied destination isn't in the alert color")
	}
	// The selected row is highlighted.
	if !strings.Contains(f, "\x1b["+stSelect+";"+stName+"mclaude-sandbox-abc") {
		t.Error("selection not highlighted")
	}
	// Unstyled gaps keep the background too: no SGR ending in ";", which
	// terminals read as a reset.
	if strings.Contains(f, ";m") || !strings.Contains(f, "\x1b["+stSelect+"m  ") {
		t.Error("gaps in the selected row lose the highlight")
	}

	r.dests = nil
	for i := range maxDests + 5 {
		r.addDest(egress.Entry{Time: now.Add(time.Duration(i) * time.Second), Verdict: "ALLOW", Dest: strconv.Itoa(i)})
	}
	if _, ok := r.dests["0"]; len(r.dests) != maxDests || ok {
		t.Errorf("%d dests, oldest kept %v", len(r.dests), ok)
	}
}

func TestProcsPanel(t *testing.T) {
	r := &topRow{name: "claude-sandbox-abc", cur: &proto.Stats{MemTotal: 4 << 30}}
	r.setProcs(proto.Procs{CPUs: 2, CPUTotal: 1000, List: []proto.Proc{
		{PID: 1, Name: "agentd", RSS: 8 << 20, Ticks: 10},
		{PID: 40, Name: "node", Cmd: "node /usr/bin/claude", RSS: 2 << 30, Ticks: 100},
		{PID: 41, Name: "kworker/0:1", Ticks: 5},
	}}, nil)
	if r.procs[0].cpu != -1 {
		t.Errorf("CPU %% from one sample: %v", r.procs[0].cpu)
	}
	// 200 jiffies over 2 vCPUs: node used 100 of them, a whole core.
	r.setProcs(proto.Procs{CPUs: 2, CPUTotal: 1200, List: []proto.Proc{
		{PID: 1, Name: "agentd", RSS: 8 << 20, Ticks: 20},
		{PID: 40, Name: "node", Cmd: "node /usr/bin/claude\x1b[2J", RSS: 2 << 30, Ticks: 200},
		{PID: 41, Name: "kworker/0:1", Ticks: 5},
		{PID: 99, Name: "new", Ticks: 50},
	}}, nil)
	cpu := map[int]float64{}
	for _, p := range r.procs {
		cpu[p.pid] = p.cpu
	}
	if cpu[40] != 100 || cpu[1] != 10 || cpu[41] != 0 || cpu[99] != -1 {
		t.Errorf("cpu %v", cpu)
	}

	plain := func(cs []cell) string {
		var b strings.Builder
		for _, c := range cs {
			b.WriteString(c.text() + "\n")
		}
		return b.String()
	}
	byCPU := plain(procsPanel(r, false))
	if !strings.Contains(byCPU, "CPU% ▼") || strings.Index(byCPU, "node /usr/bin/claude?[2J") > strings.Index(byCPU, "agentd") {
		t.Errorf("by CPU:\n%s", byCPU)
	}
	if !strings.Contains(byCPU, "[kworker/0:1]") || !strings.Contains(byCPU, "■■ 2.0G") {
		t.Errorf("kernel thread or meter:\n%s", byCPU)
	}
	byMem := plain(procsPanel(r, true))
	if !strings.Contains(byMem, "MEM ▼") || strings.Index(byMem, "node /usr") > strings.Index(byMem, "[agentd]") {
		t.Errorf("by memory:\n%s", byMem)
	}

	rows := []*topRow{r}
	f := ansi.ReplaceAllString(topFrame(rows, nil, time.Now(), time.Second, 100, 20, true, topView{sel: r.name, panel: "procs"}), "")
	if !strings.Contains(f, " processes claude-sandbox-abc ") || !strings.Contains(f, " 4 procs ") || !strings.Contains(f, "s sort") {
		t.Errorf("frame:\n%s", f)
	}
	r.setProcs(proto.Procs{}, errors.New("unknown op procs"))
	if got := plain(procsPanel(r, false)); !strings.Contains(got, "unknown op procs") {
		t.Errorf("error not shown: %s", got)
	}
}

func TestTopViewPanels(t *testing.T) {
	rows := []*topRow{{name: "a"}}
	v := topView{sel: "a"}
	for _, c := range []struct{ key, panel string }{
		{"procs", "procs"},
		{"egress", "egress"}, // switches
		{"egress", ""},       // the same key closes
		{"procs", "procs"},
		{"close", ""},
	} {
		v.key(c.key, rows)
		if v.panel != c.panel {
			t.Errorf("after %s: panel %q, want %q", c.key, v.panel, c.panel)
		}
	}
	v.key("sort", rows)
	if !v.byMem {
		t.Error("sort didn't switch to memory")
	}
	if got := parseKeys("ps"); !slices.Equal(got, []string{"procs", "sort"}) {
		t.Errorf("keys %q", got)
	}
}

// A repeated (cached) answer must not put a 0% into the history, and a failed
// call must not leave the last good numbers on screen.
func TestSampleCachedAndFailedStats(t *testing.T) {
	configDir := t.TempDir()
	startedSandbox(t, configDir, "claude-sandbox-abc")

	var answers []proto.Stats
	var fail bool
	var procsAsked int
	ts := &topState{configDir: configDir,
		stats: func(string) (proto.Stats, error) {
			if fail {
				return proto.Stats{}, errors.New("timeout")
			}
			return answers[0], nil
		},
		procs: func(string) (proto.Procs, error) {
			procsAsked++
			return proto.Procs{}, nil
		},
	}
	now := time.Now()
	answers = []proto.Stats{{CPUTotal: 1000, CPUIdle: 500, MemTotal: 1 << 30}}
	rows, _ := ts.sample(now)
	answers = []proto.Stats{{CPUTotal: 2000, CPUIdle: 1000, MemTotal: 1 << 30}}
	rows, _ = ts.sample(now)
	if r := rows[0]; len(r.cpu) != 1 || r.cpu[0] != 50 {
		t.Fatalf("setup: cpu %v", r.cpu)
	}

	// The same counters again, with fresher memory: no new CPU sample.
	answers = []proto.Stats{{CPUTotal: 2000, CPUIdle: 1000, MemTotal: 1 << 30, MemAvail: 7}}
	rows, _ = ts.sample(now)
	if r := rows[0]; len(r.cpu) != 1 || r.cpu[0] != 50 || r.cur.MemAvail != 7 {
		t.Errorf("cached answer: cpu %v, cur %+v", r.cpu, r.cur)
	}

	// A failing guest: back to -, and the processes panel still refreshes.
	fail = true
	ts.procsFor = rows[0].name
	rows, _ = ts.sample(now)
	if r := rows[0]; r.cur != nil || r.prev != nil || len(r.cpu) != 0 {
		t.Errorf("after a failed call the row kept %+v, %v", r.cur, r.cpu)
	}
	if procsAsked != 1 {
		t.Errorf("procs asked %d times after a stats failure, want 1", procsAsked)
	}
}

// A guest that never answers must not pile up blocked handlers: while one
// call waits, others return at once.
func TestGuestCacheDoesNotQueue(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	c := &guestCache[proto.Stats]{call: func() (proto.Response, error) {
		close(started)
		<-release
		return proto.Response{Output: `{"cpus":1}`}, nil
	}}
	go c.get()
	<-started
	done := make(chan error, 1)
	go func() { _, err := c.get(); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, errGuestBusy) {
			t.Errorf("busy guest: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a second request waited for the stuck guest call")
	}
	close(release)
}

func TestGuestCacheRejectsHugeAnswers(t *testing.T) {
	c := &guestCache[proto.Procs]{call: func() (proto.Response, error) {
		return proto.Response{Output: `{"list":[{"cmd":"` + strings.Repeat("a", maxGuestAnswer) + `"}]}`}, nil
	}}
	if _, err := c.get(); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("huge answer: %v", err)
	}
}

// The supervisor's 1s cache hands back the same answer to a quick second
// sample; that's not a 0% reading.
func TestTopSampleSkipsCachedAnswers(t *testing.T) {
	configDir := t.TempDir()
	startedSandbox(t, configDir, "claude-sandbox-abc")
	total := uint64(1000)
	procsTotal := uint64(1000)
	ts := &topState{configDir: configDir,
		stats: func(string) (proto.Stats, error) { return proto.Stats{CPUTotal: total, CPUIdle: total / 2}, nil },
		procs: func(string) (proto.Procs, error) {
			return proto.Procs{CPUs: 1, CPUTotal: procsTotal, List: []proto.Proc{{PID: 1, Ticks: procsTotal / 4}}}, nil
		},
	}
	ts.sample(time.Now())
	total = 2000
	ts.sample(time.Now())
	rows, _ := ts.sample(time.Now()) // cached: same total
	if r := rows[0]; len(r.cpu) != 1 || r.cpu[0] != 50 {
		t.Errorf("cpu history %v, want [50]", r.cpu)
	}

	r := rows[0]
	ts.showProcs(r)
	procsTotal = 2000
	ts.sample(time.Now())
	ts.sample(time.Now()) // cached procs: same total
	if len(r.procs) != 1 || r.procs[0].cpu != 25 {
		t.Errorf("procs %+v, want 25%%", r.procs)
	}
	// Switching back later starts over, rather than averaging since the
	// panel last showed this sandbox.
	procsTotal = 9000
	ts.showProcs(r)
	if r.procs[0].cpu != -1 {
		t.Errorf("CPU %% against an old snapshot: %v", r.procs[0].cpu)
	}
}

// A log created after top started is new: its lines count.
func TestTopCountsANewLog(t *testing.T) {
	configDir := t.TempDir()
	logPath := startedSandbox(t, configDir, "claude-sandbox-abc")
	ts := &topState{configDir: configDir, stats: func(string) (proto.Stats, error) { return proto.Stats{}, errors.New("old") }}
	ts.sample(time.Now()) // no log yet
	os.MkdirAll(filepath.Dir(logPath), 0o700)
	os.WriteFile(logPath, []byte(`2026-10-11T12:00:01.456Z DENY  CONNECT example.com:443 reason="no rule matches example.com"`+"\n"), 0o600)
	now := time.Now()
	rows, _ := ts.sample(now)
	if r := rows[0]; r.deny != 1 || r.denied != now {
		t.Errorf("first deny of a new log: %+v", r)
	}
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"npm install --save": "npm install --save",
		"café":               "café",
		"a\x1b[2Jb\x9bc":     "a?[2Jb?c",
		"evil\u202ecod.exe":  "evil?cod.exe", // bidi override
		"zero\u200bwidth":    "zero?width",
		"e\u0301":            "e?", // combining accent
		"漢字🙂":                "???",
		"bad\xffutf8":        "bad?utf8",
	} {
		if got := printable(in); got != want {
			t.Errorf("printable(%q) = %q, want %q", in, got, want)
		}
	}
}
