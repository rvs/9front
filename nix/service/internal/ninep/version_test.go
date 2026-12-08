// bvf-lab: replaces upstream's tests of the 9P2000.L.Google.N versions.

package ninep

import "testing"

func TestParseVersion(t *testing.T) {
	for _, tc := range []struct {
		s    string
		want baseVersion
		ok   bool
	}{
		{"9P2000", version9P2000, true},
		{"9P2000.u", version9P2000, true},
		{"9P2000.L", version9P2000L, true},
		{"9P2000.L.Google.7", version9P2000L, true},
		{"9P2000.Lx", version9P2000, true},
		{"9P", undetermined, false},
		{"9P2001", undetermined, false},
		{"", undetermined, false},
	} {
		got, ok := parseVersion(tc.s)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseVersion(%q) = %q, %v; want %q, %v", tc.s, got, ok, tc.want, tc.ok)
		}
	}
}
