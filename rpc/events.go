package rpc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/yongjohnlee80/golib/logger"
	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/store"
)

// EVENTS — what one client changed, for the others to see
// (docs/decisions/search.md#workspace-providers-and-peer-changes).
//
// Every connection is given a client token at sys.hello. A verb that changes configuration or a
// workspace's lifecycle logs an event once it succeeds: its kind, the workspace it is about, the
// token of the client that asked, and a short detail (a name; never a secret, never a file's
// content). A client follows the log with sys.events, as it follows index.changes, and tells its
// user about the events other clients caused. The server still sends nothing unasked: the log is
// pulled.

// Events is the daemon-wide event log (core/store's).
type Events interface {
	AppendEvent(ctx context.Context, e store.Event) (int64, error)
	Events(ctx context.Context, since int64, limit int) ([]store.Event, int64, bool, error)
}

// WithEvents keeps the event log in ev; without it, sys.events answers that the server keeps none.
func WithEvents(ev Events) Option { return func(o *options) { o.events = ev } }

// sessIdent is the session's ident: one value, so a request never sees half of one hello and half
// of another.
const sessIdent = "ident"

// ident is who a session's hello said it is: the name it gave, as given ("" when it gave none), and
// the client token made for it.
type ident struct{ name, client string }

func identOf(sess *golibrpc.Session) ident {
	if sess == nil {
		return ident{}
	}
	id, _ := sess.Value(sessIdent).(ident)
	return id
}

type identKey struct{}

// withIdent is ctx carrying the ident of the session a request came in on, read once: whatever
// wraps the handler first reads it, and what is inside sees the same. A connection may say hello
// again while a request of its own is under way, and a request's write and its events are of one ident.
func withIdent(ctx context.Context, sess *golibrpc.Session) context.Context {
	if _, ok := ctx.Value(identKey{}).(ident); ok {
		return ctx
	}
	return context.WithValue(ctx, identKey{}, identOf(sess))
}

// requestIdent is the ident the request was made under (withIdent).
func requestIdent(ctx context.Context) ident {
	id, _ := ctx.Value(identKey{}).(ident)
	return id
}

// maxEvents bounds one sys.events page.
const maxEvents = 500

// newClientToken is a session's token: the client's own name and a random suffix.
// who is the identity a CLI's hello carries, for its token: (agent=… pid=… cwd=…), each present
// key; "" for another client, or a CLI that sent none. A token is only compared whole and shown, so
// it may say who the client is; '#' is dropped from the parts, so the token's own '#' stays the last.
func who(name string, info map[string]any) string {
	if name != CLIName {
		return ""
	}
	var parts []string
	if a, _ := info["agent"].(string); a != "" {
		parts = append(parts, "agent="+a)
	}
	if p, ok := info["pid"].(int64); ok && p > 0 {
		parts = append(parts, "pid="+strconv.FormatInt(p, 10))
	}
	if c, _ := info["cwd"].(string); c != "" {
		parts = append(parts, "cwd="+c)
	}
	if len(parts) == 0 {
		return ""
	}
	return "(" + strings.ReplaceAll(strings.Join(parts, " "), "#", "") + ")"
}

func newClientToken(name string) string {
	if name == "" {
		name = "client"
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	return name + "#" + hex.EncodeToString(b[:])
}

// callerOf is who the session's hello proved its caller is (sessCaller); "" for the user's surface.
func callerOf(sess *golibrpc.Session) string {
	if sess == nil {
		return ""
	}
	c, _ := sess.Value(sessCaller).(string)
	return c
}

// logged wraps a verb's handler: once it succeeds, the events its contract names are logged, with
// the client token the request was made under. A log that fails is reported in the server's log and does not fail
// the verb, which has taken effect.
func (s *Server) logged(v module.Verb, h golibrpc.Handler) golibrpc.Handler {
	return func(ctx context.Context, req *golibrpc.Request) (any, error) {
		ctx = withIdent(ctx, req.Session)
		out, err := h(ctx, req)
		if err != nil || s.events == nil {
			return out, err
		}
		for _, e := range v.EventsOf(ctx, req.Params, out) {
			se := store.Event{Kind: e.Kind, Workspace: e.Workspace, Detail: e.Detail, Client: requestIdent(ctx).client}
			if _, lerr := s.events.AppendEvent(context.WithoutCancel(ctx), se); lerr != nil {
				logger.Warning(s.log, lerr, "logging event "+se.Kind)
			}
		}
		return out, nil
	}
}
