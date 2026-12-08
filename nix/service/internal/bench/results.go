package bench

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

// A Line is a console line and when the host got it; At is zero when
// unknown.
type Line struct {
	At   time.Duration
	Text string
}

// Result is one benchmark's measurement in one mode.
type Result struct {
	Name    string  `json:"name"`
	Mode    string  `json:"mode"`           // One or All
	Copies  int     `json:"copies"`         // how many ran at once, one a hart
	Seconds float64 `json:"seconds"`        // by the system's clock
	Host    float64 `json:"host,omitempty"` // by the host's, between the two lines
	Output  string  `json:"output,omitempty"`
	Err     string  `json:"error,omitempty"` // wrong output, or none
}

// Run is a system's results.
type Run struct {
	Target  string    `json:"target"` // e.g. maxion or bvf
	CPU     string    `json:"cpu"`    // /dev/cputype
	NCPU    int       `json:"ncpu"`
	Kernel  string    `json:"kernel,omitempty"`
	Clock   int       `json:"mhz,omitempty"` // MHz given, when /dev/cputype has 0
	Wired   []int     `json:"wired"`         // the harts wiring was checked on
	Date    time.Time `json:"date"`
	Results []Result  `json:"results"`
}

// SetMHz sets the clock rate, if not 0, for a system whose /dev/cputype
// gives it as 0.
func (r *Run) SetMHz(n int) {
	if n != 0 {
		r.Clock = n
	}
}

// MHz is the clock rate set or, if none, the one /dev/cputype gives;
// 0 if neither.
func (r *Run) MHz() int {
	if r.Clock != 0 {
		return r.Clock
	}
	f := strings.Fields(r.CPU)
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}

// Parse reads the benchmarks' lines from a console's, which may hold
// anything else too, such as the commands typed.  Wiring that did not
// work, or was not checked, and a benchmark whose result is missing
// are errors; a benchmark that printed the wrong output has Err set.
func Parse(lines []Line, bs []Bench) (*Run, error) {
	r := &Run{}
	start := map[string]time.Duration{}
	got := map[string]Result{}
	wiredAll := -1
	var oneTook, allTook time.Duration
	for _, l := range lines {
		t := strings.TrimSpace(strings.TrimRight(l.Text, "\r"))
		// a line may start with a prompt: "% BENCH-START x one"
		if i := strings.Index(t, "BENCH"); i > 0 {
			t = t[i:]
		}
		f := strings.Fields(t)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "BENCH-CPU":
			r.CPU = strings.Join(f[1:], " ")
		case "BENCH-NCPU":
			if len(f) == 2 {
				r.NCPU, _ = strconv.Atoi(f[1])
			}
		case "BENCH-WIRED":
			if len(f) != 5 {
				continue
			}
			t0, err0 := strconv.ParseInt(f[2], 10, 64)
			t1, err1 := strconv.ParseInt(f[3], 10, 64)
			if err0 != nil || err1 != nil {
				continue // the echo of a typed command: $t0(2)
			}
			d := time.Duration(t1 - t0)
			if f[1] == "all" {
				if n, err := strconv.Atoi(f[4]); err == nil {
					wiredAll, allTook = n, d
				}
				continue
			}
			h, errh := strconv.Atoi(f[1])
			c, errc := strconv.Atoi(f[4])
			if errh != nil {
				continue
			}
			if errc != nil || c != h {
				return r, fmt.Errorf("bench: a process wired to hart %d made its system calls on %s", h, f[4])
			}
			r.Wired = append(r.Wired, h)
			oneTook = max(oneTook, d)
		case "BENCH-START":
			if len(f) == 3 {
				start[f[1]+" "+f[2]] = l.At
			}
		case "BENCH":
			if len(f) < 6 {
				continue
			}
			n, errn := strconv.Atoi(f[3])
			t0, err0 := strconv.ParseInt(f[4], 10, 64)
			t1, err1 := strconv.ParseInt(f[5], 10, 64)
			if errn != nil || err0 != nil || err1 != nil {
				continue // the echo of a typed command: $n $t0(2)
			}
			res := Result{Name: f[1], Mode: f[2], Copies: n, Seconds: float64(t1-t0) / 1e9, Output: strings.Join(f[6:], " ")}
			key := f[1] + " " + f[2]
			if s, ok := start[key]; ok && l.At != 0 {
				res.Host = (l.At - s).Seconds()
			}
			got[key] = res
		}
	}
	if len(r.Wired) == 0 || wiredAll < 0 {
		return r, fmt.Errorf("bench: wiring was not checked")
	}
	if wiredAll != r.NCPU {
		return r, fmt.Errorf("bench: wired to each of %d harts at once, the copies ran on %d", r.NCPU, wiredAll)
	}
	if r.NCPU > 1 && allTook >= 2*oneTook {
		return r, fmt.Errorf("bench: wired to each of %d harts at once, the copies took %v, one alone %v: they did not run at once", r.NCPU, allTook, oneTook)
	}
	for _, mode := range []string{One, All} {
		for _, b := range bs {
			if mode == All && b.OneOnly {
				continue
			}
			res, ok := got[b.Name+" "+mode]
			if !ok {
				return r, fmt.Errorf("bench: no result for %s on %s", b.Name, mode)
			}
			if want := strings.TrimSpace(strings.Repeat(b.Want+" ", res.Copies)); res.Output != want {
				res.Err = fmt.Sprintf("printed %q, want %q", res.Output, want)
			}
			r.Results = append(r.Results, res)
		}
	}
	return r, nil
}

// Lines collects what is written to it as Lines, stamped with the time
// since it was made.  It is safe for concurrent use.
type Lines struct {
	mu    sync.Mutex
	start time.Time
	part  []byte
	lines []Line
	now   func() time.Time
}

func NewLines() *Lines { return &Lines{start: time.Now(), now: time.Now} }

func (w *Lines) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	at := w.now().Sub(w.start)
	w.part = append(w.part, b...)
	for {
		i := bytes.IndexByte(w.part, '\n')
		if i < 0 {
			break
		}
		w.lines = append(w.lines, Line{At: at, Text: string(w.part[:i])})
		w.part = w.part[i+1:]
	}
	return len(b), nil
}

// Lines returns the complete lines so far.
func (w *Lines) Lines() []Line {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]Line(nil), w.lines...)
}

func find(bs []Bench, name string) (Bench, bool) {
	for _, b := range bs {
		if b.Name == name {
			return b, true
		}
	}
	return Bench{}, false
}

// Rate is the result of copies run at once as a rate or a time per
// unit, e.g. "1234 MiB/s".
func (b Bench) Rate(copies int, seconds float64) string {
	if seconds <= 0 || b.Work == 0 || b.Unit == "s" {
		return ""
	}
	if copies < 1 {
		copies = 1
	}
	work := b.Work * float64(copies)
	if b.Per {
		return fmt.Sprintf("%.2f µs/%s", seconds/work*1e6, b.Unit)
	}
	return fmt.Sprintf("%.3g %s/s", work/seconds, b.Unit)
}

// lookup finds a result.
func (r *Run) lookup(name, mode string) *Result {
	for i := range r.Results {
		if res := &r.Results[i]; res.Name == name && res.Mode == mode {
			return res
		}
	}
	return nil
}

// Scale is how many times the work one hart does all the harts do in
// the same time: Copies for perfect scaling.  It is 0 for a result of
// one hart, or when there is none.
func (r *Run) Scale(res Result) float64 {
	one := r.lookup(res.Name, One)
	if res.Mode != All || one == nil || res.Seconds <= 0 {
		return 0
	}
	return one.Seconds * float64(res.Copies) / res.Seconds
}

// Print writes a run's results as a table.
func Print(w io.Writer, r *Run) {
	fmt.Fprintf(w, "%s: %s, %d cpus\n", r.Target, r.CPU, r.NCPU)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "bench\tharts\tseconds\thost\trate\tscale\t\n")
	for _, res := range r.Results {
		b, _ := find(Benches, res.Name)
		host, scale := "", ""
		if res.Host != 0 {
			host = fmt.Sprintf("%.2f", res.Host)
		}
		if x := r.Scale(res); x != 0 {
			scale = fmt.Sprintf("%.2f of %d", x, res.Copies)
		}
		rate := b.Rate(res.Copies, res.Seconds)
		if res.Err != "" {
			rate, scale = "WRONG: "+res.Err, ""
		}
		fmt.Fprintf(tw, "%s\t%d\t%.3f\t%s\t%s\t%s\t\n", res.Name, res.Copies, res.Seconds, host, rate, scale)
	}
	tw.Flush()
}

// Compare writes a's results against b's: how many times faster a is
// on one hart and on all of them and, scaled by the two clock rates
// and numbers of harts, per hart and clock cycle.  On all harts, the
// speed is the ratio of the rates: the work of all the copies in their
// time.
func Compare(w io.Writer, a, b *Run) {
	fmt.Fprintf(w, "a: %s: %s, %d cpus\nb: %s: %s, %d cpus\n", a.Target, a.CPU, a.NCPU, b.Target, b.CPU, b.NCPU)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "bench\tharts\ta s\tb s\ta rate\tb rate\ta/b speed\ta/b per hart-clock\t\n")
	for _, ra := range a.Results {
		rb := b.lookup(ra.Name, ra.Mode)
		if rb == nil {
			continue
		}
		bn, _ := find(Benches, ra.Name)
		harts := fmt.Sprintf("%d", ra.Copies)
		if rb.Copies != ra.Copies {
			harts = fmt.Sprintf("%d:%d", ra.Copies, rb.Copies)
		}
		speed, clock := "", ""
		if ra.Seconds > 0 && rb.Seconds > 0 && bn.Unit != "s" {
			x := rb.Seconds / ra.Seconds * float64(max(ra.Copies, 1)) / float64(max(rb.Copies, 1))
			speed = fmt.Sprintf("%.2f", x)
			if a.MHz() > 0 && b.MHz() > 0 {
				clock = fmt.Sprintf("%.2f", x*float64(b.MHz()*max(rb.Copies, 1))/float64(a.MHz()*max(ra.Copies, 1)))
			}
		}
		if ra.Err != "" || rb.Err != "" {
			speed, clock = "wrong output", ""
		}
		fmt.Fprintf(tw, "%s\t%s\t%.3f\t%.3f\t%s\t%s\t%s\t%s\t\n", ra.Name, harts, ra.Seconds, rb.Seconds,
			bn.Rate(ra.Copies, ra.Seconds), bn.Rate(rb.Copies, rb.Seconds), speed, clock)
	}
	tw.Flush()
}
