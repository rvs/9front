package qemu

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// A DTS is the source of a device tree that a test edits, as the CI's
// sed and awk filters did.  Every edit must change something, or the
// test fails: a filter that stopped matching would quietly test the
// unedited tree.
type DTS struct {
	text string
	errs []error
}

// NewDTS returns the tree whose source is text.
func NewDTS(text string) *DTS { return &DTS{text: text} }

// String is the edited source.
func (d *DTS) String() string { return d.text }

// Err is why an edit did not apply.
func (d *DTS) Err() error { return errors.Join(d.errs...) }

func (d *DTS) fail(format string, args ...any) {
	d.errs = append(d.errs, fmt.Errorf("dts: "+format, args...))
}

func (d *DTS) re(s string) *regexp.Regexp {
	re, err := regexp.Compile(s)
	if err != nil {
		d.fail("%v", err)
	}
	return re
}

func (d *DTS) lines() []string { return strings.SplitAfter(d.text, "\n") }

func (d *DTS) set(what string, ls []string, n int) {
	if n == 0 {
		d.fail("%s: no line matched", what)
		return
	}
	d.text = strings.Join(ls, "")
}

// Replace changes each old to new.
func (d *DTS) Replace(old, new string) {
	if !strings.Contains(d.text, old) {
		d.fail("Replace: no %q", old)
		return
	}
	d.text = strings.ReplaceAll(d.text, old, new)
}

// Sub is sed's s/re/repl/g on every line; repl may use $1.
func (d *DTS) Sub(re, repl string) { d.SubOn("", re, repl) }

// SubOn is Sub on the lines that match on.
func (d *DTS) SubOn(on, re, repl string) {
	r, o := d.re(re), d.re(on)
	if r == nil || o == nil {
		return
	}
	ls, n := d.lines(), 0
	for i, l := range ls {
		if o.MatchString(l) && r.MatchString(l) {
			ls[i] = r.ReplaceAllString(l, repl)
			n++
		}
	}
	d.set("Sub "+re, ls, n)
}

// SubIn is Sub on the lines of each range from the line that matches
// from to the next one that matches to, as sed's /from/,/to/ addresses.
func (d *DTS) SubIn(from, to, re, repl string) {
	r := d.re(re)
	ls, n := d.lines(), 0
	d.ranges(ls, from, to, func(i int) {
		if r.MatchString(ls[i]) {
			ls[i] = r.ReplaceAllString(ls[i], repl)
			n++
		}
	})
	d.set("SubIn "+from+" "+re, ls, n)
}

// Delete removes the lines that match re.
func (d *DTS) Delete(re string) {
	r := d.re(re)
	if r == nil {
		return
	}
	var out []string
	n := 0
	for _, l := range d.lines() {
		if r.MatchString(l) {
			n++
			continue
		}
		out = append(out, l)
	}
	d.set("Delete "+re, out, n)
}

// DeleteRange removes each range of lines from the one that matches
// from to the next that matches to, as sed's /from/,/to/d does.
func (d *DTS) DeleteRange(from, to string) {
	ls, n := d.lines(), 0
	del := make([]bool, len(ls))
	d.ranges(ls, from, to, func(i int) { del[i] = true; n++ })
	var out []string
	for i, l := range ls {
		if !del[i] {
			out = append(out, l)
		}
	}
	d.set("DeleteRange "+from, out, n)
}

// ranges calls f with the index of each line inside a range.
func (d *DTS) ranges(ls []string, from, to string, f func(i int)) {
	rf, rt := d.re(from), d.re(to)
	if rf == nil || rt == nil {
		return
	}
	in := false
	for i, l := range ls {
		if !in && rf.MatchString(l) {
			in = true
			f(i)
			continue
		}
		if in {
			f(i)
			if rt.MatchString(l) {
				in = false
			}
		}
	}
}

// InsertBefore puts text before each line that matches re, as awk
// printing it ahead of the line does.
func (d *DTS) InsertBefore(re, text string) { d.insert(re, text, true) }

// InsertAfter puts text after each line that matches re, as sed's a
// command does.
func (d *DTS) InsertAfter(re, text string) { d.insert(re, text, false) }

func (d *DTS) insert(re, text string, before bool) {
	r := d.re(re)
	if r == nil {
		return
	}
	text = nl(text)
	var out []string
	n := 0
	for _, l := range d.lines() {
		switch {
		case !r.MatchString(l):
			out = append(out, l)
		case before:
			out = append(out, text, l)
			n++
		default:
			out = append(out, l, text)
			n++
		}
	}
	d.set("Insert "+re, out, n)
}

// Add puts text, nodes and properties, at the end of the root node.
func (d *DTS) Add(text string) {
	ls := d.lines()
	for i := len(ls) - 1; i >= 0; i-- {
		if strings.TrimSpace(ls[i]) == "};" {
			out := append(append(append([]string{}, ls[:i]...), nl(text)), ls[i:]...)
			d.text = strings.Join(out, "")
			return
		}
	}
	d.fail("Add: no end of the root node")
}

// Append puts text, such as a /{ ... }; that dtc merges into the root
// node, after the source.
func (d *DTS) Append(text string) { d.text = nl(d.text) + nl(text) }

// MemReserve reserves [addr, addr+size) in the header's /memreserve/
// list, after those it has.
func (d *DTS) MemReserve(addr, size uint64) {
	ls := d.lines()
	if len(ls) == 0 {
		d.fail("MemReserve: empty source")
		return
	}
	at := 0
	for i, l := range ls {
		if i == 0 || strings.HasPrefix(l, "/memreserve/") {
			at = i + 1
		}
	}
	out := append(append(append([]string{}, ls[:at]...), fmt.Sprintf("/memreserve/ %#x %#x;\n", addr, size)), ls[at:]...)
	d.text = strings.Join(out, "")
}

func nl(s string) string {
	if s != "" && !strings.HasSuffix(s, "\n") {
		return s + "\n"
	}
	return s
}
