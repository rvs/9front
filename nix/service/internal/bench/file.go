package bench

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

// Save parses the benchmarks' results from a console, prints them to w
// and writes them to out as JSON.  A benchmark that printed the wrong
// output is an error, after the file is written.
func Save(w io.Writer, lines []Line, bs []Bench, target, kernel, out string) error {
	r, err := Parse(lines, bs)
	if err != nil {
		return err
	}
	r.Target, r.Kernel, r.Date = target, kernel, time.Now().UTC()
	Print(w, r)
	b, err := json.MarshalIndent(r, "", "\t")
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	for _, res := range r.Results {
		if res.Err != "" {
			return fmt.Errorf("%s: %s", res.Name, res.Err)
		}
	}
	return nil
}

// Load reads the results Save wrote to path.
func Load(path string) (*Run, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Run
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}
