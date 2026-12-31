package app

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui"
)

// ProductSession is the process of a session of the program called name (tui.Product.Sessions), when args,
// the program's own, ask for one: it holds the session's terminals until the session ends. ran is false for
// any other arguments. A program calls it before anything else, for the process needs no project, and no
// installed autodoc to begin.
func ProductSession(ctx context.Context, name string, args []string, stderr io.Writer) (code int, ran bool) {
	if len(args) == 0 || args[0] != tui.SessionHostFlag {
		return 0, false
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	of := func(f string) *string {
		return flags.String(strings.TrimLeft(f, "-"), "", "a session's process: "+name+" starts it itself")
	}
	id, state, bin, config := of(tui.SessionHostFlag), of(tui.SessionStateFlag), of(tui.SessionAutodocFlag), of(tui.SessionConfigFlag)
	if err := flags.Parse(args); err != nil {
		return 2, true
	}
	if *state == "" || *bin == "" || flags.NArg() > 0 {
		fmt.Fprintf(stderr, "%s: %s is how %s starts a session's process itself\n", name, tui.SessionHostFlag, name)
		return 2, true
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	s := client.NewSession("", nil).As(name + "-session").UseFinder(tui.FindDaemon(*bin, *config))
	defer s.Close()
	ready := os.Stdout
	os.Stdout = os.Stderr // a pipe that goes with whoever started this
	if err := sessionhost.Run(ctx, *state, sessionhost.Options{Session: *id, Product: name, Daemon: s, NoCrew: true}, ready); err != nil {
		fmt.Fprintln(stderr, name+":", err)
		return 1, true
	}
	return 0, true
}

// nextOf is the variable in which the program called name tells the one that takes its place which session
// to open: tui.EnvSessionNext is AutoDoc's.
func nextOf(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, strings.ToUpper(name)) + "_SESSION_NEXT"
}

// ProductNext is the session that the program called name was started again to open, and its folder, which
// goes before the arguments' own; false for any other start. It is said once: the variable is taken out, so
// that no program started here has it, and AutoDoc's own with it.
func ProductNext(name string) (tui.RelaunchIn, bool) {
	s := os.Getenv(nextOf(name))
	_, _ = os.Unsetenv(nextOf(name)), os.Unsetenv(tui.EnvSessionNext)
	return tui.ReadNext(s), s != ""
}
