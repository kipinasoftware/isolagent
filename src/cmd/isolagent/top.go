package main

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/kipinasoftware/isolagent/internal/egress"
	"github.com/kipinasoftware/isolagent/internal/instance"
	"github.com/kipinasoftware/isolagent/internal/proto"
)

// top shows running sandboxes live: CPU, memory, disk and egress.
// isolagent top [--flavor name] [--interval d]
func top(args []string) int {
	fs, env, flavorName, ok := commandEnv("top", args)
	if !ok {
		return 1
	}
	interval := fs.Duration("interval", 2*time.Second, "time between samples (at least 500ms)")
	_ = fs.Parse(args)
	*interval = max(*interval, 500*time.Millisecond)
	t := &topState{
		configDir: env.configDir,
		flavor:    *flavorName,
		stats: func(name string) (s proto.Stats, err error) {
			return s, askGuest(name, "stats", &s)
		},
		procs: func(name string) (p proto.Procs, err error) {
			return p, askGuest(name, "procs", &p)
		},
	}
	out, in := int(os.Stdout.Fd()), int(os.Stdin.Fd())
	if !term.IsTerminal(out) || !term.IsTerminal(in) {
		// Like top -b -n 1, but CPU % needs two samples.
		if rows, err := t.sample(time.Now()); err != nil || len(rows) > 0 {
			time.Sleep(*interval)
		}
		rows, err := t.sample(time.Now())
		if err != nil {
			log.Print(err)
			return 1
		}
		topTable(rows, time.Now(), os.Stdout)
		return 0
	}
	return topLive(t, *interval, in, out)
}

// askGuest asks the supervisor of sandbox name for op, into v.
func askGuest(name, op string, v any) error {
	sock, err := instance.SocketPath(name)
	if err != nil {
		return err
	}
	return requestGuest(sock, op, time.Second, v)
}

// parseKeys turns what the terminal sent in raw mode into key names.
func parseKeys(s string) []string {
	return parseTerminalKeys(s, map[byte]string{'q': "quit", 'Q': "quit", 3: "quit", 'k': "up", 'j': "down", 'e': "egress", '\r': "egress", 'p': "procs", 's': "sort", 0x1b: "close"})
}

func parseTerminalKeys(s string, bindings map[byte]string) []string {
	var ks []string
	for len(s) > 0 {
		k, n := "", 1
		switch {
		case strings.HasPrefix(s, "\x1b[A"), strings.HasPrefix(s, "\x1bOA"):
			k, n = "up", 3
		case strings.HasPrefix(s, "\x1b[B"), strings.HasPrefix(s, "\x1bOB"):
			k, n = "down", 3
		case strings.HasPrefix(s, "\x1b["), strings.HasPrefix(s, "\x1bO"):
			n = len(s) // some other sequence: ignore the rest of the read
		default:
			k = bindings[s[0]]
		}
		if k != "" {
			ks = append(ks, k)
		}
		s = s[n:]
	}
	return ks
}

// topView is what the user picked: a sandbox, and which panel is open
// below the table ("", "egress" or "procs").
type topView struct {
	sel   string
	panel string
	byMem bool // processes sorted by memory, not CPU
}

// fix keeps the selection on a running sandbox: the first if it stopped.
func (v *topView) fix(rows []*topRow) {
	for _, r := range rows {
		if r.name == v.sel {
			return
		}
	}
	v.sel = ""
	if len(rows) > 0 {
		v.sel = rows[0].name
	}
}

func (v *topView) key(k string, rows []*topRow) {
	i := slices.IndexFunc(rows, func(r *topRow) bool { return r.name == v.sel })
	switch k {
	case "up":
		i--
	case "down":
		i++
	case "egress", "procs":
		if v.panel == k {
			k = ""
		}
		v.panel = k
	case "close":
		v.panel = ""
	case "sort":
		v.byMem = !v.byMem
	}
	if i >= 0 && i < len(rows) {
		v.sel = rows[i].name
	}
}

// topLive redraws the table in the alternate screen until q, Ctrl-C or a
// signal.
func topLive(t *topState, interval time.Duration, in, out int) int {
	old, err := term.MakeRaw(in)
	if err != nil {
		log.Print(err)
		return 1
	}
	fmt.Print("\x1b[?1049h\x1b[?25l") // alternate screen, hide the cursor
	defer func() {
		fmt.Print("\x1b[?25h\x1b[?1049l")
		term.Restore(in, old)
	}()

	color := useColor(os.Stdout)
	keys := make(chan string)
	go func() {
		defer close(keys)
		b := make([]byte, 64)
		for {
			n, err := os.Stdin.Read(b)
			if err != nil {
				return
			}
			for _, k := range parseKeys(string(b[:n])) {
				keys <- k
			}
		}
	}()
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGWINCH)
	defer signal.Stop(sigs)

	tick := time.NewTicker(interval)
	defer tick.Stop()
	var v topView
	rows, err := t.sample(time.Now())
	for {
		w, h, serr := term.GetSize(out)
		if serr != nil {
			w, h = 80, 24
		}
		v.fix(rows)
		t.procsFor = ""
		if v.panel == "procs" {
			t.procsFor = v.sel
		}
		frame := topFrame(rows, err, time.Now(), interval, w, h, color, v)
		// Raw mode: \n doesn't return the carriage.
		fmt.Print("\x1b[H\x1b[2J" + strings.ReplaceAll(frame, "\n", "\r\n"))
		select {
		case k, ok := <-keys:
			if !ok || k == "quit" {
				return 0
			}
			before := v
			v.key(k, rows)
			if r := t.rows[v.sel]; r != nil && v.panel == "procs" && (before.panel != "procs" || before.sel != v.sel) {
				t.showProcs(r) // fill the panel now, not at the next tick
			}
		case s := <-sigs:
			if s != syscall.SIGWINCH {
				return 0
			}
		case <-tick.C:
			rows, err = t.sample(time.Now())
		}
	}
}

// topRow is what top knows about one sandbox, kept across samples.
type topRow struct {
	name, flavor string
	started      time.Time
	cur, prev    *proto.Stats // nil until the guest answers
	cpu          []float64    // recent CPU %, oldest first
	allow, deny  int          // egress log lines since top started
	denied       time.Time    // when deny last grew
	logOff       int64
	logPartial   string
	seen         bool                  // the log offset has been set
	dests        map[string]*destStats // for the egress panel, by host:port
	procs        []procView            // for the processes panel
	procsErr     error
	procPrev     map[int]uint64 // each process's CPU ticks at the last sample
	procTotal    uint64         // the guest's CPU total then
}

// procView is one process in the processes panel. cpu is -1 until there
// are two samples.
type procView struct {
	pid       int
	name, cmd string
	rss       uint64
	cpu       float64
}

// setProcs takes a procs answer. CPU % is per core, like top's: a process
// keeping two vCPUs busy is at 200%.
func (r *topRow) setProcs(p proto.Procs, err error) {
	if r.procsErr = err; err != nil {
		return
	}
	if r.procTotal != 0 && p.CPUTotal == r.procTotal {
		return // the supervisor's cached answer again, not a new sample
	}
	prev := r.procPrev
	dt := float64(0)
	if p.CPUTotal > r.procTotal && r.procTotal > 0 {
		dt = float64(p.CPUTotal - r.procTotal)
	}
	r.procs, r.procPrev, r.procTotal = r.procs[:0], make(map[int]uint64, len(p.List)), p.CPUTotal
	for _, pr := range p.List {
		cpu := -1.0
		if was, ok := prev[pr.PID]; ok && dt > 0 && pr.Ticks >= was {
			cpu = float64(pr.Ticks-was) / dt * 100 * float64(max(p.CPUs, 1))
		}
		r.procPrev[pr.PID] = pr.Ticks
		r.procs = append(r.procs, procView{pr.PID, pr.Name, pr.Cmd, pr.RSS, cpu})
	}
}

// destStats is one destination in the egress panel.
type destStats struct {
	allow, deny int
	last        time.Time
	verdict     string // the last one
	note        string // the last rule, or why it was denied or failed
}

// maxDests caps the egress panel's memory.
// shortcut: forgets the least recent destination past this, raise it if
// sandboxes routinely reach more hosts.
const maxDests = 200

// backlog is how much of an existing egress log the panel reads when top
// starts, so it can show what was denied before.
const backlog = 64 << 10

const sparkLen = 5

// topState samples the running sandboxes. stats asks one for its guest's
// stats, procs its processes; tests replace them.
type topState struct {
	configDir, flavor string
	stats             func(name string) (proto.Stats, error)
	procs             func(name string) (proto.Procs, error)
	procsFor          string // the sandbox whose processes to fetch, if any
	rows              map[string]*topRow
}

// sample refreshes every running sandbox (matching the flavor filter) and
// returns them by name. Sandboxes that stopped drop out.
func (t *topState) sample(now time.Time) ([]*topRow, error) {
	entries, err := instance.List(t.configDir)
	if err != nil {
		return nil, err
	}
	if t.rows == nil {
		t.rows = map[string]*topRow{}
	}
	var rows []*topRow
	live := map[string]bool{}
	for _, e := range entries {
		if !e.Running || (t.flavor != "" && e.Info.Flavor != t.flavor) {
			continue
		}
		r := t.rows[e.Name]
		if r == nil {
			r = &topRow{name: e.Name}
			t.rows[e.Name] = r
		}
		r.flavor, r.started = e.Info.Flavor, e.Info.Started
		live[e.Name] = true
		rows = append(rows, r)
	}
	for name := range t.rows {
		if !live[name] {
			delete(t.rows, name)
		}
	}

	var wg sync.WaitGroup
	for _, r := range rows {
		wg.Go(func() {
			if r.name == t.procsFor {
				r.setProcs(t.procs(r.name))
			}
			s, err := t.stats(r.name)
			switch {
			case err != nil:
				// Booting, busy, or an older supervisor: show -, not the last
				// good numbers as if they were current.
				r.cur, r.prev, r.cpu = nil, nil, nil
			case r.cur != nil && s.CPUTotal == r.cur.CPUTotal:
				// The supervisor's cache answered again: the meters are fresh
				// enough, but there is no interval to work a CPU % over.
				r.cur = &s
			default:
				r.prev, r.cur = r.cur, &s
				if r.prev != nil {
					r.cpu = append(r.cpu, cpuPercent(*r.prev, s))
					if len(r.cpu) > sparkLen {
						r.cpu = r.cpu[1:]
					}
				}
			}
		})
		r.readEgress(instance.EgressLog(t.configDir, r.name), now)
	}
	wg.Wait()
	return rows, nil
}

// showProcs fills the processes panel for r, just opened or switched to:
// CPU % counts from now, not from when the panel last showed r.
func (t *topState) showProcs(r *topRow) {
	t.procsFor = r.name
	r.procs, r.procPrev, r.procTotal = nil, nil, 0
	r.setProcs(t.procs(r.name))
}

// readEgress reads the lines added to the egress log since the last read.
// The first read goes back up to backlog bytes for the panel, but the counts
// in the table start from when top did. A log that doesn't exist yet when
// first looked for is new: all of it counts once it appears.
func (r *topRow) readEgress(path string, now time.Time) {
	f, err := os.Open(path)
	if err != nil {
		if !r.seen && errors.Is(err, fs.ErrNotExist) {
			r.seen = true
		}
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return
	}
	first := !r.seen
	if first {
		r.seen, r.logOff = true, max(0, fi.Size()-backlog)
	}
	if fi.Size() < r.logOff { // a new, shorter log: count it from the start
		r.logOff, r.logPartial = 0, ""
	}
	if _, err := f.Seek(r.logOff, io.SeekStart); err != nil {
		return
	}
	br := bufio.NewReader(f)
	if first && r.logOff > 0 { // started mid-line: skip to the next
		line, _ := br.ReadString('\n')
		r.logOff += int64(len(line))
	}
	deny := r.deny
	for {
		line, err := br.ReadString('\n')
		r.logOff += int64(len(line))
		if err != nil { // a line still being written: finish it next time
			r.logPartial += line
			break
		}
		e, perr := egress.ParseEntry(r.logPartial + line)
		r.logPartial = ""
		if perr != nil {
			continue
		}
		r.addDest(e)
		if first {
			continue
		}
		switch e.Verdict {
		case "ALLOW":
			r.allow++
		case "DENY":
			r.deny++
		}
	}
	if r.deny > deny {
		r.denied = now
	}
}

func (r *topRow) addDest(e egress.Entry) {
	if r.dests == nil {
		r.dests = map[string]*destStats{}
	}
	d := r.dests[e.Dest]
	if d == nil {
		if len(r.dests) >= maxDests {
			oldest := ""
			for k, o := range r.dests {
				if oldest == "" || o.last.Before(r.dests[oldest].last) {
					oldest = k
				}
			}
			delete(r.dests, oldest)
		}
		d = &destStats{}
		r.dests[e.Dest] = d
	}
	switch e.Verdict {
	case "ALLOW":
		d.allow++
	case "DENY":
		d.deny++
	}
	d.last, d.verdict, d.note = e.Time, e.Verdict, e.Rule
	if e.Reason != "" {
		d.note = e.Reason
	}
}

// cpuPercent is how busy the guest's CPUs were between two samples, 0-100
// across all of them. Counters that went backwards (a guest reboot) give 0.
func cpuPercent(prev, cur proto.Stats) float64 {
	if cur.CPUTotal <= prev.CPUTotal || cur.CPUIdle < prev.CPUIdle {
		return 0
	}
	total, idle := cur.CPUTotal-prev.CPUTotal, cur.CPUIdle-prev.CPUIdle
	if idle > total {
		return 0
	}
	return 100 * float64(total-idle) / float64(total)
}

// The look is btop's: a rounded box, meters and graphs shaded green to red.
// 256-color codes, since macOS Terminal has no truecolor.
const (
	stBorder = "38;5;240"
	stTitle  = "1;38;5;75"
	stHead   = "1;38;5;250"
	stName   = "38;5;254"
	stFlavor = "38;5;110"
	stMuted  = "38;5;245"
	stEmpty  = "38;5;237"
	stOK     = "38;5;114"
	stWarn   = "38;5;179"
	stBad    = "38;5;167"
	stAlert  = "1;38;5;203"
)

// heat is the style for a load of p percent.
func heat(p float64) string {
	switch {
	case p >= 80:
		return stBad
	case p >= 50:
		return stWarn
	}
	return stOK
}

// seg is text in one style ("" for none). A cell is a few of them.
type seg struct{ s, style string }
type cell []seg

func (c cell) text() string {
	var b strings.Builder
	for _, g := range c {
		b.WriteString(g.s)
	}
	return b.String()
}

func (c cell) width() int { return utf8.RuneCountInString(c.text()) }

// render writes c with its colors, or without when color is off.
func (c cell) render(color bool) string {
	var b strings.Builder
	for _, g := range c {
		if color && g.style != "" {
			b.WriteString("\x1b[" + g.style + "m" + g.s + "\x1b[0m")
		} else {
			b.WriteString(g.s)
		}
	}
	return b.String()
}

// clipTo cuts c to n runes, marking a cut with an ellipsis.
func (c cell) clipTo(n int) cell {
	if c.width() <= n {
		return c
	}
	var out cell
	left := n - 1
	for _, g := range c {
		rs := []rune(g.s)
		if len(rs) >= left {
			out = append(out, seg{string(rs[:left]), g.style})
			break
		}
		out = append(out, g)
		left -= len(rs)
	}
	return append(out, seg{"…", stMuted})
}

func sparkline(ps []float64) cell {
	bars := []rune("▁▂▃▄▅▆▇█")
	c := cell{{strings.Repeat(" ", sparkLen-len(ps)), ""}}
	for _, p := range ps {
		c = append(c, seg{string(bars[min(int(p/100*8), 7)]), heat(p)})
	}
	return c
}

const meterLen = 6

func meter(used, total uint64) cell { return meterN(used, total, meterLen) }

// meterN is a btop bar of n blocks for used of total: each filled block
// shaded by where it sits, so a fuller bar runs into yellow and red.
func meterN(used, total uint64, n int) cell {
	filled := 0
	if total > 0 {
		filled = int(float64(used)/float64(total)*float64(n) + 0.5)
	}
	var c cell
	for i := range n {
		if i < filled {
			c = append(c, seg{"■", heat(100 * float64(i+1) / float64(n))})
		} else {
			c = append(c, seg{"■", stEmpty})
		}
	}
	return c
}

func gib(b uint64) string { return fmt.Sprintf("%.1f", float64(b)/(1<<30)) }

// uptime is short: 45s, 12m05s, 3h07m, 4d21h.
func uptime(d time.Duration) string {
	switch d = d.Round(time.Second); {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd%02dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

// usage is a meter and "used/totalG" for memory or disk.
func usage(used, total uint64) cell {
	used = min(used, total)
	return append(meter(used, total), seg{" " + gib(used) + "/" + gib(total) + "G", stName})
}

// topCells is the table: a header and one row per sandbox. capName caps NAME
// and FLAVOR (0: no cap).
func topCells(rows []*topRow, now time.Time, capName int) [][]cell {
	h := func(s string) cell { return cell{{s, stHead}} }
	out := [][]cell{{h("NAME"), h("FLAVOR"), h("UP"), h("CPU"), h("MEM"), h("DISK"), h("EGRESS ok/deny")}}
	none := cell{{"-", stEmpty}}
	for _, r := range rows {
		alert := !r.denied.IsZero() && now.Sub(r.denied) < 10*time.Second
		name := cell{{r.name, stName}}
		if alert {
			name = cell{{r.name, stAlert}}
		}
		if capName > 0 {
			name = name.clipTo(capName)
		}
		flavor := cell{{r.flavor, stFlavor}}
		if capName > 0 {
			flavor = flavor.clipTo(capName)
		}
		up := cell{{"?", stMuted}}
		if !r.started.IsZero() {
			up = cell{{uptime(now.Sub(r.started)), stMuted}}
		}
		cpu, mem, disk := none, none, none
		if s := r.cur; s != nil {
			if len(r.cpu) > 0 {
				p := r.cpu[len(r.cpu)-1]
				cpu = append(sparkline(r.cpu), seg{fmt.Sprintf(" %3.0f%%", p), heat(p)})
			}
			mem = usage(s.MemTotal-min(s.MemAvail, s.MemTotal), s.MemTotal)
			disk = usage(s.DiskTotal-min(s.DiskFree, s.DiskTotal), s.DiskTotal)
		}
		denyStyle := stMuted
		if r.deny > 0 {
			denyStyle = stBad
		}
		if alert {
			denyStyle = stAlert
		}
		egressCell := cell{{strconv.Itoa(r.allow), stOK}, {"/", stMuted}, {strconv.Itoa(r.deny), denyStyle}}
		out = append(out, []cell{name, flavor, up, cpu, mem, disk, egressCell})
	}
	return out
}

// align pads every column to its widest cell, two spaces apart.
func align(table [][]cell) []cell {
	var widths []int
	for _, row := range table {
		for i, c := range row {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], c.width())
		}
	}
	lines := make([]cell, len(table))
	for j, row := range table {
		for i, c := range row {
			lines[j] = append(lines[j], c...)
			if i < len(row)-1 {
				lines[j] = append(lines[j], seg{strings.Repeat(" ", widths[i]-c.width()+2), ""})
			}
		}
	}
	return lines
}

// topTable prints the rows once, plain, for a pipe.
func topTable(rows []*topRow, now time.Time, w io.Writer) {
	for _, l := range align(topCells(rows, now, 0)) {
		fmt.Fprintln(w, strings.TrimRight(l.text(), " "))
	}
}

// printable makes text that came from the guest safe to draw and to measure
// (command lines, deny reasons, errors). Control and format characters
// (escapes, bidi overrides, zero-width) become '?', and so do combining marks
// and wide characters, since cell widths count one column per rune.
// shortcut: replaces everything from U+1100 up rather than measuring East
// Asian width; use a width table if guests often show non-Latin text.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0x1100 || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Mn, unicode.Me) {
			return '?'
		}
		return r
	}, s)
}

// fitTable is the table, NAME and FLAVOR shortened only as far as it needs
// to fit in width.
func fitTable(rows []*topRow, now time.Time, width int) []cell {
	capName := 0
	for {
		table := align(topCells(rows, now, capName))
		w := 0
		for _, l := range table {
			w = max(w, l.width())
		}
		if w <= width || capName == 12 {
			return table
		}
		if capName == 0 {
			for _, r := range rows {
				capName = max(capName, utf8.RuneCountInString(r.name), utf8.RuneCountInString(r.flavor))
			}
		}
		capName = max(12, capName-(w-width))
	}
}

const stSelect = "48;5;237"

// box draws a btop box of width x height: title on the left of the top
// border, status on its right, foot on the bottom border, and body inside.
// Line 0 of body is a header that stays when the body scrolls to keep line
// sel (-1: none) in view; sel is highlighted.
func box(title, status, foot cell, body []cell, sel, width, height int, color bool) []string {
	inner := width - 4 // "│ " and " │"
	b := func(s string) string { return cell{{s, stBorder}}.render(color) }
	bar := func(n int) string { return b(strings.Repeat("─", max(n, 0))) }
	title = title.clipTo(width - 4)
	if title.width()+status.width()+4 > width {
		status = nil
	}
	if foot.width()+3 > width {
		foot = nil
	}
	out := []string{b("╭─") + title.render(color) + bar(width-4-title.width()-status.width()) + status.render(color) + b("─╮")}

	rows := height - 2
	if skip := sel - rows + 1; skip > 0 && len(body) > 0 {
		body = append([]cell{body[0]}, body[1+skip:]...)
		sel -= skip
	}
	for i := range rows {
		var l cell
		if i < len(body) {
			l = body[i].clipTo(inner)
		}
		l = append(l, seg{strings.Repeat(" ", inner-l.width()), ""})
		if i == sel {
			hl := make(cell, len(l))
			for j, g := range l {
				// No trailing ";": an empty SGR parameter is 0, a reset.
				hl[j] = seg{g.s, strings.TrimSuffix(stSelect+";"+g.style, ";")}
			}
			l = hl
		}
		out = append(out, b("│ ")+l.render(color)+b(" │"))
	}
	return append(out, b("╰")+bar(width-3-foot.width())+foot.render(color)+b("─╯"))
}

// keyHints is the help on the bottom border: keys bright, words muted.
func keyHints(pairs ...string) cell {
	c := cell{{" ", ""}}
	for i := 0; i < len(pairs); i += 2 {
		c = append(c, seg{pairs[i], stTitle}, seg{" " + pairs[i+1] + " ", stMuted})
	}
	return c
}

// egressPanel is the selected sandbox's destinations, most recent first:
// what it reached, how often, and why it was denied.
func egressPanel(r *topRow) []cell {
	h := func(s string) cell { return cell{{s, stHead}} }
	table := [][]cell{{h("DESTINATION"), h("OK"), h("DENY"), h("LAST"), h("RULE / REASON")}}
	ds := make([]string, 0, len(r.dests))
	for k := range r.dests {
		ds = append(ds, k)
	}
	slices.SortFunc(ds, func(a, b string) int { return r.dests[b].last.Compare(r.dests[a].last) })
	for _, k := range ds {
		d := r.dests[k]
		dest, note := cell{{printable(k), stName}}, cell{{printable(d.note), stMuted}}
		switch d.verdict {
		case "DENY":
			dest, note = cell{{printable(k), stAlert}}, cell{{printable(d.note), stBad}}
		case "ERROR":
			dest, note = cell{{printable(k), stWarn}}, cell{{printable(d.note), stWarn}}
		}
		deny := cell{{strconv.Itoa(d.deny), stMuted}}
		if d.deny > 0 {
			deny = cell{{strconv.Itoa(d.deny), stBad}}
		}
		table = append(table, []cell{dest, {{strconv.Itoa(d.allow), stOK}}, deny,
			{{d.last.Local().Format("15:04:05"), stMuted}}, note})
	}
	if len(ds) == 0 {
		return []cell{{{"no egress in the recent log", stMuted}}}
	}
	return align(table)
}

// human is a byte count the way btop shows it: 512M, 1.4G.
func human(b uint64) string {
	if b < 1<<30 {
		return fmt.Sprintf("%dM", b>>20)
	}
	return fmt.Sprintf("%.1fG", float64(b)/(1<<30))
}

// procsPanel is the selected sandbox's processes, busiest first (or largest,
// byMem), with memory as a share of the guest's.
func procsPanel(r *topRow, byMem bool) []cell {
	if r.procsErr != nil {
		return []cell{{{printable(r.procsErr.Error()), stBad}}}
	}
	if len(r.procs) == 0 {
		return []cell{{{"waiting for the guest", stMuted}}}
	}
	ps := slices.Clone(r.procs)
	slices.SortStableFunc(ps, func(a, b procView) int {
		if byMem {
			return cmp.Compare(b.rss, a.rss)
		}
		return cmp.Or(cmp.Compare(b.cpu, a.cpu), cmp.Compare(b.rss, a.rss))
	})
	h := func(s string) cell { return cell{{s, stHead}} }
	cpuH, memH := h("CPU% ▼"), h("MEM")
	if byMem {
		cpuH, memH = h("CPU%"), h("MEM ▼")
	}
	table := [][]cell{{h("PID"), cpuH, memH, h("COMMAND")}}
	var total uint64
	if r.cur != nil {
		total = r.cur.MemTotal
	}
	for _, p := range ps {
		cpu := cell{{"-", stEmpty}}
		if p.cpu >= 0 {
			cpu = cell{{fmt.Sprintf("%5.1f", p.cpu), heat(p.cpu)}}
		}
		mem := cell{{human(p.rss), stName}}
		if total > 0 {
			mem = append(meterN(p.rss, total, 4), seg{" " + human(p.rss), stName})
		}
		cmd := cell{{printable(p.cmd), stName}}
		if p.cmd == "" {
			cmd = cell{{"[" + printable(p.name) + "]", stMuted}}
		}
		table = append(table, []cell{{{strconv.Itoa(p.pid), stMuted}}, cpu, mem, cmd})
	}
	return align(table)
}

// topFrame is one screen of the live view, width x height: the sandboxes'
// box, and below it the selected one's egress or processes box when one is
// open.
func topFrame(rows []*topRow, err error, now time.Time, interval time.Duration, width, height int, color bool, v topView) string {
	width, height = max(width, 20), max(height, 3)

	title := cell{{" isolagent top ", stTitle}}
	status := cell{{" ", ""}, {strconv.Itoa(len(rows)), stTitle}, {" running ", stMuted}, {"─", stBorder},
		{" " + interval.String() + " ", stMuted}, {"─", stBorder}, {" " + now.Format("15:04:05") + " ", stName}}
	if err != nil {
		status = cell{{" " + printable(err.Error()) + " ", stBad}}
	}

	var body []cell
	sel := -1
	var selRow *topRow
	if len(rows) == 0 {
		body = []cell{{{"no sandboxes running", stMuted}}}
	} else {
		body = fitTable(rows, now, width-4)
		for i, r := range rows {
			if r.name == v.sel {
				sel, selRow = i+1, r
			}
		}
	}

	if v.panel == "" || selRow == nil || height < 8 {
		foot := keyHints("↑↓", "select", "e", "egress", "p", "procs", "q", "quit")
		return strings.Join(box(title, status, foot, body, sel, width, height, color), "\n")
	}
	topH := max(3, min(len(body)+2, height/2))
	out := box(title, status, nil, body, sel, width, topH, color)
	var pTitle, pStatus, foot cell
	var pBody []cell
	if v.panel == "procs" {
		pTitle = cell{{" processes ", stTitle}, {selRow.name + " ", stName}}
		pStatus = cell{{fmt.Sprintf(" %d ", len(selRow.procs)), stTitle}, {"procs ", stMuted}}
		pBody = procsPanel(selRow, v.byMem)
		foot = keyHints("↑↓", "select", "s", "sort", "e", "egress", "p", "close", "q", "quit")
	} else {
		pTitle = cell{{" egress ", stTitle}, {selRow.name + " ", stName}}
		pStatus = cell{{" recent log ", stMuted}}
		pBody = egressPanel(selRow)
		foot = keyHints("↑↓", "select", "e", "close", "p", "procs", "q", "quit")
	}
	out = append(out, box(pTitle, pStatus, foot, pBody, -1, width, height-topH, color)...)
	return strings.Join(out, "\n")
}
