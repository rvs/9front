// Package console turns a machine's serial output into a verdict.
//
// A BeagleV-Fire job's console runs through HSS, U-Boot, the job script
// ci.scr and then the kernel.  The classifier tracks how far the boot
// got, so that a run which never reached the kernel is reported as a lab
// fault (Infra) rather than as a failure of the commit under test, and it
// only believes pass/fail markers printed after U-Boot started this job's
// kernel, identified by the per-job nonce that ci.scr echoes.  A machine
// with no loader of its own to follow, an emulator or a card that a host
// loads, has the classifier of NewDirect.
package console

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Line is one sanitized console line, stamped relative to job start.
type Line struct {
	At   time.Duration
	Text string
}

type Stage int

const (
	StageNone   Stage = iota
	StageHSS          // the hart software services ran: the board power-cycled
	StageUBoot        // U-Boot started
	StageJob          // ci.scr for this job ran
	StageLoaded       // U-Boot fetched the kernel
	StageKernel       // booti handed over to the kernel
	StageRoot         // init started from the root file system
	StageTests        // this job's userland tests started
)

func (s Stage) String() string {
	return [...]string{"none", "HSS", "U-Boot", "job script", "kernel loaded", "kernel", "root mounted", "userland tests"}[s]
}

type Verdict string

const (
	Pending Verdict = ""
	Pass    Verdict = "pass"
	Fail    Verdict = "fail"  // the kernel under test failed
	Infra   Verdict = "infra" // the lab failed before the kernel ran
)

// Rules are the job-specific parts of classification.
type Rules struct {
	Nonce string           // echoed by ci.scr as "BVF-LAB-JOB <nonce>"
	Pass  []*regexp.Regexp // any match after kernel start passes
	Fail  []*regexp.Regexp // any match after kernel start fails
}

type Result struct {
	Verdict Verdict
	Stage   Stage
	Reason  string
	Stamps  map[Stage]time.Duration // when each stage was reached
}

var (
	reHSS      = regexp.MustCompile(`Hart Software Services`)
	reUBoot    = regexp.MustCompile(`^U-Boot 20\d\d\.`)
	reJob      = regexp.MustCompile(`^BVF-LAB-JOB (\S+)`)
	reLoaded   = regexp.MustCompile(`^Bytes transferred = `)
	reStart    = regexp.MustCompile(`Starting kernel`)
	reLinux    = regexp.MustCompile(`Linux version \d`)
	reLoadFail = regexp.MustCompile(`BVF-LAB-LOAD-FAILED`)
	reBootiErr = regexp.MustCompile(`BVF-LAB-BOOTI-FAILED|Bad Linux RISCV Image magic`)
	reInit     = regexp.MustCompile(`^init: starting`)
	reTests    = regexp.MustCompile(`^BVF-LAB-TESTS-START (\S+)`)
)

// A Judge classifies a console a line at a time.  *Classifier is one.
type Judge interface {
	// Feed consumes one line and reports whether the verdict is final.
	Feed(Line) bool
	// Result returns the verdict so far.
	Result() Result
	// Finish settles the verdict when the job times out.
	Finish() Result
}

type Classifier struct {
	rules  Rules
	direct bool
	lines  int
	result Result
}

func NewClassifier(r Rules) *Classifier {
	return &Classifier{rules: r, result: Result{Stamps: map[Stage]time.Duration{}}}
}

// NewDirect returns the classifier of a machine that starts the kernel
// itself: whatever the machine prints first is taken to be the kernel's,
// so that a machine that prints nothing is a lab fault, and any other
// failure is the kernel's.
func NewDirect(r Rules) *Classifier {
	c := NewClassifier(r)
	c.direct = true
	return c
}

func (c *Classifier) reach(s Stage, at time.Duration) {
	if s > c.result.Stage {
		c.result.Stage = s
		c.result.Stamps[s] = at
	}
}

func (c *Classifier) decide(v Verdict, format string, args ...any) bool {
	c.result.Verdict = v
	c.result.Reason = fmt.Sprintf(format, args...)
	return true
}

// Feed consumes one line and reports whether the verdict is final.
func (c *Classifier) Feed(l Line) bool {
	if c.result.Verdict != Pending {
		return true
	}
	c.lines++
	if c.direct {
		c.reach(StageKernel, l.At)
	}
	t := l.Text
	st := c.result.Stage
	switch {
	case st >= StageKernel:
		if reInit.MatchString(t) {
			c.reach(StageRoot, l.At)
		}
		if m := reTests.FindStringSubmatch(t); m != nil && m[1] == c.rules.Nonce {
			c.reach(StageTests, l.At)
		}
		for _, re := range c.rules.Fail {
			if re.MatchString(t) {
				return c.decide(Fail, "kernel printed %q", t)
			}
		}
		for _, re := range c.rules.Pass {
			if re.MatchString(t) {
				return c.decide(Pass, "kernel printed %q", t)
			}
		}
	case reHSS.MatchString(t):
		// A new power cycle: anything seen before belonged to another boot.
		c.result.Stage = StageNone
		c.reach(StageHSS, l.At)
	case reUBoot.MatchString(t) && st >= StageHSS:
		c.reach(StageUBoot, l.At)
	case reLinux.MatchString(t) && st >= StageUBoot:
		if st == StageUBoot {
			return c.decide(Infra, "the board booted Linux: U-Boot did not run this job's ci.scr")
		}
		return c.decide(Infra, "U-Boot fell through to Linux after the job script")
	case st >= StageUBoot:
		if m := reJob.FindStringSubmatch(t); m != nil && m[1] == c.rules.Nonce {
			c.reach(StageJob, l.At)
			return false
		}
		if st < StageJob {
			return false
		}
		switch {
		case reLoadFail.MatchString(t):
			return c.decide(Infra, "U-Boot could not load the kernel or device tree")
		case reBootiErr.MatchString(t):
			return c.decide(Fail, "U-Boot rejected the kernel: %q", t)
		case reLoaded.MatchString(t):
			c.reach(StageLoaded, l.At)
		case reStart.MatchString(t):
			c.reach(StageKernel, l.At)
		}
	}
	return false
}

// Result returns the verdict so far.
func (c *Classifier) Result() Result { return c.result }

// Finish settles the verdict when the job times out.
func (c *Classifier) Finish() Result {
	if c.result.Verdict != Pending {
		return c.result
	}
	switch c.result.Stage {
	case StageNone:
		if c.direct {
			c.decide(Infra, "no console output: did the machine start?")
		} else if c.lines == 0 {
			c.decide(Infra, "no console output: is the board powered and the UART connected?")
		} else {
			c.decide(Infra, "no HSS banner: the board did not power-cycle")
		}
	case StageHSS:
		c.decide(Infra, "the board stopped before U-Boot")
	case StageUBoot:
		c.decide(Infra, "U-Boot never ran this job's ci.scr")
	case StageJob:
		c.decide(Infra, "U-Boot did not load the kernel")
	case StageLoaded:
		c.decide(Infra, "U-Boot loaded the kernel but booti never started it")
	case StageKernel:
		c.decide(Fail, "the kernel started but printed no pass marker before the timeout")
	case StageRoot:
		c.decide(Fail, "the root was mounted but the tests never started")
	case StageTests:
		c.decide(Fail, "the tests printed no result before the timeout")
	}
	return c.result
}

// MaxLine caps a line; longer runs are split.
const MaxLine = 4096

// Splitter cuts a byte stream into sanitized lines.  CR, LF and CRLF
// all end a line.
type Splitter struct {
	buf    []byte
	lastCR bool
}

func (s *Splitter) Write(p []byte, at time.Duration, emit func(Line)) {
	for _, b := range p {
		switch {
		case b == '\n' && s.lastCR:
			s.lastCR = false
		case b == '\n' || b == '\r':
			emit(Line{At: at, Text: Sanitize(string(s.buf))})
			s.buf = s.buf[:0]
			s.lastCR = b == '\r'
		default:
			s.lastCR = false
			s.buf = append(s.buf, b)
			if len(s.buf) == MaxLine {
				emit(Line{At: at, Text: Sanitize(string(s.buf))})
				s.buf = s.buf[:0]
			}
		}
	}
}

// Flush emits a pending partial line, such as a prompt.
func (s *Splitter) Flush(at time.Duration, emit func(Line)) {
	if len(s.buf) > 0 {
		emit(Line{At: at, Text: Sanitize(string(s.buf))})
		s.buf = s.buf[:0]
	}
}

// Sanitize removes terminal escape sequences and control characters
// other than tab, and replaces invalid UTF-8.
func Sanitize(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == 0x1b && i+1 < len(s) && s[i+1] == '[':
			i = skipCSI(s, i+2)
			continue
		case r == 0x1b && i+1 < len(s) && s[i+1] == ']':
			i = skipOSC(s, i+2)
			continue
		case r == utf8.RuneError && n == 1:
			b.WriteRune(utf8.RuneError)
		case r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
		default:
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	return b.String()
}

// skipCSI skips parameter and intermediate bytes and the final byte.
func skipCSI(s string, i int) int {
	for i < len(s) && s[i] >= 0x20 && s[i] < 0x40 {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] < 0x7f {
		i++
	}
	return i
}

// skipOSC skips to BEL or ST (ESC \).
func skipOSC(s string, i int) int {
	for i < len(s) {
		switch {
		case s[i] == 0x07:
			return i + 1
		case s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\':
			return i + 2
		}
		i++
	}
	return i
}
