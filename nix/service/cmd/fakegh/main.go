// Fakegh serves an in-memory GitHub with one completed push run whose
// riscv64 artifact holds the given kernel, for trying nixy serve
// against the real board without touching GitHub.  It prints check
// runs and comments as they change.
//
//	fakegh [-listen addr] [-repo owner/name] [-member path] kernel
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"bvflab/internal/githubtest"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8099", "`address` to serve on")
	repo := flag.String("repo", "aifoundry-org/9front", "`owner/name`")
	member := flag.String("member", "riscv64/9bvf", "kernel's `path` in the tarball")
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	kern, err := os.ReadFile(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	z, err := githubtest.ArtifactZip("root-riscv64.tar.gz", map[string][]byte{*member: kern, "riscv64/9rva23": []byte("not this one")})
	if err != nil {
		log.Fatal(err)
	}
	owner, name, _ := strings.Cut(*repo, "/")
	gs := &githubtest.Server{Owner: owner, Repo: name, InstallationID: 1,
		Runs: []githubtest.Run{{ID: 1, RunAttempt: 1, Event: "push", Status: "completed", Conclusion: "success",
			HeadSHA: "f00dfacef00dfacef00dfacef00dfacef00dface", HeadBranch: "main", CreatedAt: time.Now().UTC()}},
		Artifacts: []githubtest.Artifact{{ID: 1, RunID: 1, Name: "root-riscv64-f00dface", Zip: z}},
	}
	go func() {
		seen := map[string]bool{}
		for range time.Tick(time.Second) {
			gs.Lock()
			for _, c := range gs.Checks {
				k := fmt.Sprintf("%d %s %s %s", c.ID, c.Status, c.Conclusion, c.Title)
				if !seen[k] {
					seen[k] = true
					fmt.Printf("%s check %d %s: %s %s: %s\n", time.Now().Format("15:04:05"), c.ID, c.ExternalID, c.Status, c.Conclusion, c.Title)
					if c.Status == "completed" {
						fmt.Printf("summary:\n%s\ntext:\n%s\n", c.Summary, c.Text)
					}
				}
			}
			gs.Unlock()
		}
	}()
	log.Fatal(http.ListenAndServe(*listen, gs))
}
