// flybrain — whole-brain LIF fruit fly in one file, stdlib only.
//
// Model: leaky integrate-and-fire, parameters from Shiu et al. 2024 (Nature),
// wiring + neurotransmitter signs from the FlyWire connectome (Codex CSV export).
//
// Unix-style I/O so you can bolt anything onto it:
//
//	stdout: one line per spike   "<t_ms> <root_id> [label]"
//	stdin  (with -live):         "stim <regex> <hz>" | "kill <regex>" | "revive <regex>" | "list <regex>"
package main

import (
	"bufio"
	"compress/gzip"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Shiu et al. 2024 parameters (mV, ms)
const (
	vRest  = -52.0
	vReset = -52.0
	vTh    = -45.0
	tMbr   = 20.0  // membrane time constant
	tSyn   = 5.0   // synaptic decay
	tRef   = 2.2   // refractory
	tDly   = 1.8   // synaptic delay
	wSyn   = 0.275 // mV per synapse
	fPoi   = 250.0 // poisson input weight multiplier
	dt     = 0.1
)

type Brain struct {
	ids    []int64
	idx    map[int64]int32
	label  []string
	rowPtr []int32 // CSR: outgoing edges of neuron i are col/w[rowPtr[i]:rowPtr[i+1]]
	col    []int32
	w      []float32

	v, g      []float32
	refUntil  []int32
	rate      []float32 // poisson drive, Hz
	dead      []bool
	count     []int32
	lastSpike []int32
	learn     *Plastic
	watches   []*watch
	window    int32 // report watches every this many steps
	onWindow  func()

	active   []int32
	isActive []bool
	ring     [][]int32 // spikes in flight, indexed by step % len(ring)
	step     int32
	rng      *rand.Rand
}

func open(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(path, ".gz") {
		return f, nil
	}
	z, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{z, f}, nil
}

// readCSV calls fn(row) with a header->column lookup.
func readCSV(path string, fn func(col func(string) string) error) error {
	rc, err := open(path)
	if err != nil {
		return err
	}
	defer rc.Close()
	r := csv.NewReader(bufio.NewReaderSize(rc, 1<<20))
	r.ReuseRecord = true
	r.FieldsPerRecord = -1
	hdr, err := r.Read()
	if err != nil {
		return err
	}
	pos := map[string]int{}
	for i, h := range hdr {
		pos[strings.TrimSpace(h)] = i
	}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := fn(func(k string) string {
			if i, ok := pos[k]; ok && i < len(rec) {
				return rec[i]
			}
			return ""
		}); err != nil {
			return err
		}
	}
}

func load(connPath string, labelPaths []string, minSyn int) (*Brain, error) {
	b := &Brain{idx: map[int64]int32{}}
	id := func(s string) int32 {
		n, _ := strconv.ParseInt(s, 10, 64)
		if i, ok := b.idx[n]; ok {
			return i
		}
		i := int32(len(b.ids))
		b.idx[n] = i
		b.ids = append(b.ids, n)
		return i
	}
	var pre, post []int32
	var wt []float32
	err := readCSV(connPath, func(c func(string) string) error {
		n, _ := strconv.Atoi(c("syn_count"))
		if n < minSyn {
			return nil
		}
		sign := float32(1)
		switch strings.ToUpper(c("nt_type")) {
		case "GABA", "GLUT": // inhibitory in Shiu et al.
			sign = -1
		}
		pre = append(pre, id(c("pre_root_id")))
		post = append(post, id(c("post_root_id")))
		wt = append(wt, sign*float32(n)*wSyn)
		return nil
	})
	if err != nil {
		return nil, err
	}
	N := len(b.ids)
	b.rowPtr = make([]int32, N+1)
	for _, p := range pre {
		b.rowPtr[p+1]++
	}
	for i := 0; i < N; i++ {
		b.rowPtr[i+1] += b.rowPtr[i]
	}
	b.col = make([]int32, len(pre))
	b.w = make([]float32, len(pre))
	fill := append([]int32(nil), b.rowPtr[:N]...)
	for e, p := range pre {
		k := fill[p]
		fill[p]++
		b.col[k], b.w[k] = post[e], wt[e]
	}

	b.label = make([]string, N)
	for _, lp := range labelPaths {
		// every non-id column is folded into a searchable label
		rc, err := open(lp)
		if err != nil {
			return nil, err
		}
		r := csv.NewReader(bufio.NewReader(rc))
		r.FieldsPerRecord = -1
		hdr, _ := r.Read()
		for {
			rec, err := r.Read()
			if err != nil {
				break
			}
			var rid int64 = -1
			var parts []string
			for i, h := range hdr {
				if i >= len(rec) || rec[i] == "" {
					continue
				}
				if h == "root_id" {
					rid, _ = strconv.ParseInt(rec[i], 10, 64)
				} else {
					parts = append(parts, rec[i])
				}
			}
			if i, ok := b.idx[rid]; ok {
				b.label[i] = strings.TrimSpace(b.label[i] + " " + strings.Join(parts, " "))
			}
		}
		rc.Close()
	}

	b.v = make([]float32, N)
	for i := range b.v {
		b.v[i] = vRest
	}
	b.g = make([]float32, N)
	b.refUntil = make([]int32, N)
	b.rate = make([]float32, N)
	b.dead = make([]bool, N)
	b.count = make([]int32, N)
	b.lastSpike = make([]int32, N)
	for i := range b.lastSpike {
		b.lastSpike[i] = -1 << 30
	}
	b.isActive = make([]bool, N)
	b.ring = make([][]int32, int(tDly/dt)+0)
	b.rng = rand.New(rand.NewSource(time.Now().UnixNano()))
	return b, nil
}

func (b *Brain) wake(i int32) {
	if !b.isActive[i] {
		b.isActive[i] = true
		b.active = append(b.active, i)
	}
}

// match returns neurons whose root id or label matches re.
func (b *Brain) match(expr string) ([]int32, error) {
	// "a&b" = must match regex a AND regex b (labels have side before type, so "DNa02&left")
	var res []*regexp.Regexp
	for _, part := range strings.Split(expr, "&") {
		re, err := regexp.Compile(part)
		if err != nil {
			return nil, err
		}
		res = append(res, re)
	}
	var out []int32
	for i, id := range b.ids {
		ok := true
		for _, re := range res {
			if !re.MatchString(strconv.FormatInt(id, 10)) && !re.MatchString(b.label[i]) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, int32(i))
		}
	}
	return out, nil
}

// Exact integration constants for one step of
//
//	tMbr dv/dt = vRest - v + g,  tSyn dg/dt = -g
var (
	decV = float32(math.Exp(-dt / tMbr))
	decG = float32(math.Exp(-dt / tSyn))
	gToV = float32(tSyn / (tSyn - tMbr) * (math.Exp(-dt/tSyn) - math.Exp(-dt/tMbr)))
)

// Step advances 0.1 ms; emit is called for each spike.
// Follows Shiu et al. / Brian2: inputs arriving while refractory are lost,
// reset clears v and g, poisson events add straight to v and ignore refractoriness.
func (b *Brain) Step(emit func(i int32)) {
	slot := int(b.step) % len(b.ring)
	for _, p := range b.ring[slot] { // deliver spikes fired tDly ago
		for k := b.rowPtr[p]; k < b.rowPtr[p+1]; k++ {
			q := b.col[k]
			if b.step < b.refUntil[q] {
				continue
			}
			b.g[q] += b.w[k]
			b.wake(q)
		}
	}
	b.ring[slot] = b.ring[slot][:0]

	keep := b.active[:0]
	refSteps := int32(tRef / dt)
	for _, i := range b.active {
		if b.dead[i] {
			b.v[i], b.g[i], b.isActive[i] = vRest, 0, false
			continue
		}
		refractory := b.step < b.refUntil[i]
		if !refractory {
			u := b.v[i] - vRest
			b.v[i] = vRest + u*decV + b.g[i]*gToV
			b.g[i] *= decG
		}
		stim := b.rate[i] > 0
		if stim && b.rng.Float32() < b.rate[i]*dt/1000 {
			b.v[i] += wSyn * fPoi
		}
		if b.v[i] >= vTh && (!refractory || stim) {
			b.v[i], b.g[i] = vReset, 0
			b.refUntil[i] = b.step + refSteps
			b.ring[slot] = append(b.ring[slot], i)
			b.count[i]++
			b.lastSpike[i] = b.step
			if b.learn != nil && b.learn.isDAN[i] {
				b.learn.dopamine(b, i)
			}
			emit(i)
		}
		quiet := !stim && b.step >= b.refUntil[i] &&
			abs(b.g[i]) < 1e-3 && abs(b.v[i]-vRest) < 1e-3
		if quiet {
			b.v[i], b.g[i], b.isActive[i] = vRest, 0, false
		} else {
			keep = append(keep, i)
		}
	}
	b.active = keep
	b.step++
	if b.onWindow != nil && b.window > 0 && b.step%b.window == 0 && len(b.watches) > 0 {
		b.onWindow()
	}
}

func abs(x float32) float32 {
	if x < 0 {
		return -x
	}
	return x
}

func (b *Brain) command(line string) {
	f := strings.Fields(line)
	if len(f) == 0 || strings.HasPrefix(f[0], "#") {
		return
	}
	switch f[0] { // commands that don't take a neuron regex
	case "watch", "unwatch":
		b.watchCmd(f)
		return
	case "reset":
		clear(b.count)
		for _, w := range b.watches {
			w.prev = 0
		}
		return
	case "mem", "save", "load":
		if b.learn == nil {
			fmt.Fprintln(os.Stderr, "# learning is off (run with -learn)")
			return
		}
		var err error
		switch {
		case f[0] == "mem":
			b.learn.mem(b, 10)
		case len(f) < 2:
			err = fmt.Errorf("%s needs a file", f[0])
		case f[0] == "save":
			err = b.learn.save(b, f[1])
		default:
			err = b.learn.load(b, f[1])
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "#", err)
		}
		return
	}
	if len(f) < 2 {
		return
	}
	// the regex is everything after the command; for stim a trailing number is the rate
	args := f[1:]
	hz := 150.0
	if f[0] == "stim" && len(args) > 1 {
		if v, err := strconv.ParseFloat(args[len(args)-1], 64); err == nil {
			hz, args = v, args[:len(args)-1]
		}
	}
	expr := strings.Join(args, " ")
	ns, err := b.match(expr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "#", err)
		return
	}
	switch f[0] {
	case "stim":
		for _, i := range ns {
			b.rate[i] = float32(hz)
			b.wake(i)
		}
	case "kill":
		for _, i := range ns {
			b.dead[i] = true
		}
	case "revive":
		for _, i := range ns {
			b.dead[i] = false
		}
	case "count": // spikes since last reset
		n := 0
		for _, i := range ns {
			n += int(b.count[i])
		}
		fmt.Printf("# count %s %d\n", expr, n)
		return
	case "list":
		for _, i := range ns {
			fmt.Fprintf(os.Stderr, "# %d %s\n", b.ids[i], b.label[i])
		}
	}
	fmt.Fprintf(os.Stderr, "# %s -> %d neurons\n", f[0], len(ns))
}

const defaultConn = "connections_princeton.csv.gz"

var defaultLabels = []string{"classification.csv.gz", "consolidated_cell_types.csv.gz", "names.csv.gz"}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(s string) error { *m = append(*m, s); return nil }

func main() {
	conn := flag.String("conn", "", "Codex connections CSV (default: "+defaultConn+" next to the executable)")
	var labels, stims, kills multi
	flag.Var(&labels, "labels", "CSV with a root_id column; other columns become searchable labels (repeatable)")
	flag.Var(&stims, "stim", "regex=hz, poisson-drive matching neurons (repeatable)")
	flag.Var(&kills, "kill", "regex, silence matching neurons (repeatable)")
	ms := flag.Float64("t", 1000, "sim duration in ms (batch mode)")
	minSyn := flag.Int("min-syn", 5, "drop connections weaker than this")
	live := flag.Bool("live", false, "run forever in real time, read commands from stdin")
	quiet := flag.Bool("q", false, "don't print spikes to stdout")
	top := flag.Int("top", 20, "print N most active neurons at the end")
	script := flag.String("script", "", "run commands from file ('-' = stdin) as fast as possible; 'wait <ms>' advances time")
	learn := flag.Bool("learn", false, "enable dopamine-gated KC->MBON plasticity in the mushroom body")
	kcRe := flag.String("kc", `\bKC|Kenyon`, "regex selecting Kenyon cells")
	mbonRe := flag.String("mbon", `\bMBON`, "regex selecting mushroom body output neurons")
	danRe := flag.String("dan", `\b(PAM|PPL1)`, "regex selecting dopamine neurons")
	lr := flag.Float64("lr", 0.03, "depression per DAN spike paired with recent KC activity")
	rec := flag.Float64("rec", 0.005, "recovery toward naive weight per unpaired DAN spike")
	tauE := flag.Float64("tau-e", 300, "KC eligibility trace time constant, ms")
	var watches multi
	flag.Var(&watches, "watch", "name=regex, report this group's spike count every -window ms (repeatable)")
	window := flag.Float64("window", 50, "watch reporting window, ms")
	memFile := flag.String("memory", "", "load memories from this file at start (if present), save on exit")
	flag.Parse()

	t0 := time.Now()
	// defaults: the FlyWire Codex downloads, sitting next to the executable
	if *conn == "" || len(labels) == 0 {
		dir := "."
		if exe, err := os.Executable(); err == nil {
			if exe, err = filepath.EvalSymlinks(exe); err == nil {
				dir = filepath.Dir(exe)
			}
		}
		if *conn == "" {
			*conn = filepath.Join(dir, defaultConn)
		}
		if len(labels) == 0 {
			for _, f := range defaultLabels {
				p := filepath.Join(dir, f)
				if _, err := os.Stat(p); err != nil {
					fmt.Fprintln(os.Stderr, "# skipping missing label file", p)
					continue
				}
				labels = append(labels, p)
			}
		}
	}

	b, err := load(*conn, labels, *minSyn)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "# %d neurons, %d edges, loaded in %v\n", len(b.ids), len(b.col), time.Since(t0).Round(time.Millisecond))

	if *learn {
		if err := b.setupLearning(*kcRe, *mbonRe, *danRe, *lr, *rec, *tauE); err != nil {
			fmt.Fprintln(os.Stderr, "#", err)
			os.Exit(1)
		}
		if *memFile != "" {
			if _, err := os.Stat(*memFile); err == nil {
				b.command("load " + *memFile)
			}
			defer b.command("save " + *memFile)
		}
	}
	sig := make(chan os.Signal, 1)
	if *live {
		signal.Notify(sig, os.Interrupt)
	}

	for _, s := range stims {
		re, hz := s, "150"
		if k := strings.LastIndex(s, "="); k > 0 {
			re, hz = s[:k], s[k+1:]
		}
		b.command("stim " + re + " " + hz)
	}
	for _, k := range kills {
		b.command("kill " + k)
	}

	out := bufio.NewWriterSize(os.Stdout, 1<<16)
	defer out.Flush()
	emit := func(i int32) {
		if *quiet {
			return
		}
		fmt.Fprintf(out, "%.1f %d", float64(b.step)*dt, b.ids[i])
		if l := b.label[i]; l != "" {
			fmt.Fprintf(out, " %s", l)
		}
		out.WriteByte('\n')
	}
	b.window = int32(*window / dt)
	b.onWindow = func() { b.report(out) }
	for _, w := range watches {
		if k := strings.Index(w, "="); k > 0 {
			b.command("watch " + w[:k] + " " + w[k+1:])
		}
	}

	if *live {
		cmds := make(chan string)
		go func() {
			sc := bufio.NewScanner(os.Stdin)
			for sc.Scan() {
				cmds <- sc.Text()
			}
		}()
		start := time.Now()
		for {
		drain: // apply every pending command before the next 10 ms
			for {
				select {
				case c := <-cmds:
					b.command(c)
				case <-sig: // Ctrl-C: keep the memories
					if b.learn != nil && *memFile != "" {
						b.command("save " + *memFile)
					}
					out.Flush()
					os.Exit(0)
				default:
					break drain
				}
			}
			for n := 0; n < 100; n++ { // 10 ms of brain time
				b.Step(emit)
			}
			out.Flush()
			if lag := time.Duration(float64(b.step)*dt*float64(time.Millisecond)) - time.Since(start); lag > 0 {
				time.Sleep(lag)
			}
		}
	}

	t1 := time.Now()
	if *script != "" {
		in := os.Stdin
		if *script != "-" {
			if in, err = os.Open(*script); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) == 2 && f[0] == "wait" {
				w, _ := strconv.ParseFloat(f[1], 64)
				for n := 0; n < int(w/dt); n++ {
					b.Step(emit)
				}
				out.Flush()
				continue
			}
			out.Flush()
			b.command(sc.Text())
		}
	} else {
		for n := 0; n < int(*ms/dt); n++ {
			b.Step(emit)
		}
	}
	*ms = float64(b.step) * dt
	wall := time.Since(t1)
	fmt.Fprintf(os.Stderr, "# simulated %.0f ms in %v (%.2fx realtime)\n", *ms, wall.Round(time.Millisecond), *ms/float64(wall.Milliseconds()+1))

	order := make([]int, len(b.ids))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(x, y int) bool { return b.count[order[x]] > b.count[order[y]] })
	for _, i := range order[:min(*top, len(order))] {
		if b.count[i] == 0 {
			break
		}
		fmt.Fprintf(os.Stderr, "# %7.1f Hz  %d  %s\n", float64(b.count[i])/(*ms/1000), b.ids[i], b.label[i])
	}
}
