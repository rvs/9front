// Copyright 2018 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package ninep

// bvf-lab: gVisor's 9P2000.L.Google.N versions are gone; a version
// string names a dialect, nothing more.

import "strings"

type baseVersion string

const (
	undetermined   baseVersion = ""
	version9P2000  baseVersion = "9P2000"
	version9P2000L baseVersion = "9P2000.L"
)

// parseVersion returns the dialect a Tversion string asks for.
//
// From version(5): "if the client string contains one or more period
// characters, the initial substring up to but not including any
// single period in the version string defines a version of the
// protocol." So 9P2000.L and its extensions are 9P2000.L, and any other
// 9P2000.x, such as 9P2000.u, falls back to plain 9P2000.
func parseVersion(str string) (baseVersion, bool) {
	switch {
	case str == "9P2000.L" || strings.HasPrefix(str, "9P2000.L."):
		return version9P2000L, true
	case str == "9P2000" || strings.HasPrefix(str, "9P2000."):
		return version9P2000, true
	}
	return undetermined, false
}
