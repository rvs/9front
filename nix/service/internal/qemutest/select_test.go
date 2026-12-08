package qemutest

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSelect(t *testing.T) {
	for _, tt := range []struct {
		kernel string
		n      int
		dir    string
	}{
		{"/x/riscv64/9rva23", 35, ""},
		{"9bvf", 35, ""},
		{"riscv64/9rva20", 1, "rva20/"},
		{"9maxion", 6, "maxion/"},
		{"9maxioncpuwait", 1, "maxion/cpuwait"},
	} {
		all, err := Select(tt.kernel, nil)
		if err != nil || len(all) != tt.n {
			t.Errorf("%s: %d tests, %v", tt.kernel, len(all), err)
		}
		for _, x := range all {
			if !strings.HasPrefix(x.Name, tt.dir) || tt.dir == "" && strings.Contains(x.Name, "/") {
				t.Errorf("%s: %s", tt.kernel, x.Name)
			}
		}
	}
	some, err := Select("9rva23", []string{"rva20/smoke", "virt"})
	if err != nil || len(some) != 2 || some[0].Name != "rva20/smoke" || some[1].Name != "virt" {
		t.Errorf("%v %v", some, err)
	}
	if _, err := Select("9rva23", []string{"nope"}); err == nil || err.Error() != "no test nope" {
		t.Errorf("%v", err)
	}
}

func TestRunAllReportsInOrder(t *testing.T) {
	defer func(d time.Duration) { WantTimeout = d }(WantTimeout)
	WantTimeout = 200 * time.Millisecond
	kernel, out := fake(t, `plic: 95 sources, context 1\nbootargs is\n`)
	tests, _ := Select(kernel, []string{"virt", "smp", "uzero1g"})
	var got []string
	rs := RunAll(context.Background(), tests, kernel, out, 3, func(r Result) {
		got = append(got, r.Name+":"+map[bool]string{true: "ok", false: "fail"}[r.Err == nil])
	})
	if strings.Join(got, " ") != "virt:ok smp:fail uzero1g:fail" || len(rs) != 3 {
		t.Errorf("%q", got)
	}
}
