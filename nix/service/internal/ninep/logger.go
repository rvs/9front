// bvf-lab: replaces upstream's use of github.com/u-root/uio/ulog.

package ninep

// Logger logs protocol traffic.
type Logger interface {
	Printf(format string, v ...any)
}

type nullLogger struct{}

func (nullLogger) Printf(string, ...any) {}

// nullLog discards everything.
var nullLog Logger = nullLogger{}
