// Package integration has the tests that run the whole lab but the
// board: the controller with the GitHub client of the program, against
// githubtest's server, which speaks GitHub's protocol; and boardexec,
// the executor of the program, over a fake board.  The packages it
// joins do not import one another, and are tested apart, with a fake on
// the other side; these are the tests that they work together.
package integration
