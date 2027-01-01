package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/yongjohnlee80/autodoc/tui"
)

// RunProduct runs AutoDoc's UI as another program: o.Product must be set. It is --ui's, or with
// window --gui's (which needs the gui build tag), with what those add to o: the terminal's options
// and the charts of a page the browser opens. It returns the exit code, an error printed to stderr
// after the program's name. In a window it does not return: the window's end is the process's.
func RunProduct(ctx context.Context, o tui.LaunchOptions, window bool, stderr io.Writer) int {
	if o.Product == nil {
		fmt.Fprintln(stderr, "app.RunProduct: no program is named (LaunchOptions.Product)")
		return 1
	}
	ctx, stop := uiSignals(ctx)
	defer stop()
	o.TermOptions, o.Chart = append(terminalOptions(), o.TermOptions...), chartSVG
	run := func() error {
		return afterRunOf(nextOf(o.Product.Name), finishRun(tui.Launch(ctx, o)), o.Product.StateDir)
	}
	if window {
		run = func() error { return runGUI(ctx, o, nil, nil) }
	}
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(stderr, o.Product.Name+":", err)
		return 1
	}
	return 0
}
