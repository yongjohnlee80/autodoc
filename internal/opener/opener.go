// Package opener hands a file or an address to the desktop's default app for it: an HTML file to the
// browser, a PDF to its reader, a mailto: address to the mail program.
//
// The OS-specific part is Open, in this package's per-OS files. unsupported.go fails the build on any
// other OS, naming the seam.
package opener

import (
	"context"
	"time"
)

// grace is how long an opener has to fail before it is taken to have handed over.
const grace = 2 * time.Second

// handOver waits for run, an opener under way: one that ends within the grace answers what it ended with,
// since a failure at once (no app for the kind) is worth reporting. One still running then, or when ctx
// ends, may be the app itself. It is left to run, and its end collected when it comes.
func handOver(ctx context.Context, run func() error) error {
	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case err := <-done:
		return err
		// NOTE: an opener ends at once when it fails, and may run as long as the app when it doesn't. Nothing
		// tells the two apart but time.
	case <-time.After(grace):
	case <-ctx.Done():
	}
	return nil
}
