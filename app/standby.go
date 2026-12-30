package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// errNotReleased is a --serve --standby that was never told to serve: the restart that started it
// stopped nothing, failed, or ended.
var errNotReleased = errors.New("this backend stood by for a restart that did not go on: it ends without serving")

// checkServes is errNotServed unless this build serves protocol p.
func checkServes(p int64) error {
	if p < rpc.MinProtocol || p > rpc.Protocol {
		return fmt.Errorf("%w: it serves %d to %d, and %d was asked for", errNotServed, rpc.MinProtocol, rpc.Protocol, p)
	}
	return nil
}

// standBy is what --serve --standby P does before anything of the daemon's: it refuses a protocol
// this build does not serve, says on out that it is ready, and returns nil once in says to serve.
// in ending without the word is errNotReleased (client.StandByServe is the other side).
func standBy(ctx context.Context, p int64, in io.Reader, out io.Writer) error {
	if err := checkServes(p); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, client.StandbyReady); err != nil {
		return err
	}
	told := make(chan string, 1)
	go func() { // ends with in, or with the process
		line, _ := bufio.NewReader(in).ReadString('\n')
		told <- line
	}()
	select {
	case line := <-told:
		if line != client.StandbyServe+"\n" {
			return errNotReleased
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
