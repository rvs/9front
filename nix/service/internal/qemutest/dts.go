package qemutest

import (
	"regexp"
	"strings"
)

// An Edit changes device tree source as dtc prints it: one node or
// property a line, tab-indented.
type Edit func(dts string) string

// Edits applies edits in order.
func Edits(edits ...Edit) Edit {
	return func(s string) string {
		for _, e := range edits {
			s = e(s)
		}
		return s
	}
}

// Replace replaces every old with new.
func Replace(old, new string) Edit {
	return func(s string) string { return strings.ReplaceAll(s, old, new) }
}

// ReplaceRe replaces every match of the regular expression, which is
// in multi-line mode, as regexp.ReplaceAllString does.
func ReplaceRe(re, repl string) Edit {
	r := regexp.MustCompile("(?m)" + re)
	return func(s string) string { return r.ReplaceAllString(s, repl) }
}

// lines splits s after each newline.
func lines(s string) []string { return strings.SplitAfter(s, "\n") }

// Lines applies e to each line containing match.
func Lines(match string, e Edit) Edit {
	return func(s string) string {
		l := lines(s)
		for i := range l {
			if strings.Contains(l[i], match) {
				l[i] = e(l[i])
			}
		}
		return strings.Join(l, "")
	}
}

// Within applies e to each range of lines from one containing start to
// the next one after it containing end, as sed's /start/,/end/ does.
func Within(start, end string, e Edit) Edit {
	return func(s string) string {
		var b strings.Builder
		l := lines(s)
		for i := 0; i < len(l); i++ {
			if !strings.Contains(l[i], start) {
				b.WriteString(l[i])
				continue
			}
			j := i + 1
			for j < len(l) && !strings.Contains(l[j], end) {
				j++
			}
			if j < len(l) {
				j++
			}
			b.WriteString(e(strings.Join(l[i:j], "")))
			i = j - 1
		}
		return b.String()
	}
}

// Delete removes the ranges of lines Within finds.
func Delete(start, end string) Edit {
	return Within(start, end, func(string) string { return "" })
}

// Before inserts text before the first line that is line, without its
// newline; text should end in one.
func Before(line, text string) Edit {
	return func(s string) string {
		l := lines(s)
		for i := range l {
			if strings.TrimSuffix(l[i], "\n") == line {
				return strings.Join(l[:i], "") + text + strings.Join(l[i:], "")
			}
		}
		return s
	}
}

// After inserts text after the first line that is line.
func After(line, text string) Edit {
	return func(s string) string {
		l := lines(s)
		for i := range l {
			if strings.TrimSuffix(l[i], "\n") == line {
				return strings.Join(l[:i+1], "") + text + strings.Join(l[i+1:], "")
			}
		}
		return s
	}
}

// InRoot adds text at the end of the root node, before its closing
// line; text is indented by one tab and ends in a newline.
func InRoot(text string) Edit {
	return func(s string) string {
		i := strings.LastIndex(strings.TrimRight(s, "\n"), "\n};")
		if i < 0 {
			return s
		}
		return s[:i+1] + text + s[i+1:]
	}
}

// Overlay adds text, such as a second / node that dtc merges into the
// first, at the end.
func Overlay(text string) Edit {
	return func(s string) string { return s + text }
}
