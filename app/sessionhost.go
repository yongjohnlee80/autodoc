package app

import (
	"context"
	"os"

	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
)

// runSessionHost is --session-host: it holds the terminals of session id until the session ends.
// Whoever started it reads its standard output up to the word that it is ready.
func runSessionHost(ctx context.Context, configPath, id, product string) error {
	e, err := endpoint.Load(configPath)
	if err != nil {
		return err
	}
	if err := e.MakeStateDir(); err != nil {
		return err
	}
	dir, err := e.StateDir()
	if err != nil {
		return err
	}
	ready := os.Stdout
	os.Stdout = os.Stderr // a pipe that goes with whoever started this
	return sessionhost.Run(ctx, dir, sessionhost.Options{Session: id, Product: product}, ready)
}
