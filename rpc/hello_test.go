package rpc

import (
	"bufio"
	"context"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"
)

// pipe is a raw connection to a server: requests are written back to back, without waiting for
// any answer, as a client that pipelines does.
type pipe struct {
	t     *testing.T
	codec golibrpc.Codec
	r     *bufio.Reader
	w     *bufio.Writer
}

func rawServer(t *testing.T) *pipe {
	t.Helper()
	sock := shortSocket(t)
	ln, err := ipc.Listen(sock, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := New(Fixed(), "v1", WithListener(ln))
	done := make(chan struct{})
	go func() { _ = srv.Run(ctx); close(done) }()
	conn, err := ipc.Dial(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(); cancel(); <-done })
	return &pipe{t: t, codec: msgpackrpc.New(nil), r: bufio.NewReader(conn), w: bufio.NewWriter(conn)}
}

// send writes requests and flushes once, after the last.
func (p *pipe) send(ms ...*golibrpc.Message) {
	p.t.Helper()
	for _, m := range ms {
		m.Kind = golibrpc.KindRequest
		if err := p.codec.Write(p.w, m); err != nil {
			p.t.Fatal(err)
		}
	}
	if err := p.w.Flush(); err != nil {
		p.t.Fatal(err)
	}
}

// answers reads n responses, by request id.
func (p *pipe) answers(n int) map[uint32]*golibrpc.Message {
	p.t.Helper()
	out := map[uint32]*golibrpc.Message{}
	for len(out) < n {
		m, err := p.codec.Read(p.r)
		if err != nil {
			p.t.Fatal(err)
		}
		out[m.ID] = m
	}
	return out
}

func errCode(m *golibrpc.Message) int64 {
	if m.Err == nil {
		return 0
	}
	e, _ := m.Err.(map[string]any)
	switch c := e["code"].(type) {
	case int64:
		return c
	case uint64:
		return int64(c)
	}
	return -1
}

func hold(t *testing.T, d time.Duration) {
	t.Helper()
	beforeHello = func() { time.Sleep(d) }
	t.Cleanup(func() { beforeHello = nil })
}

// TestAVerbPipelinedBehindHelloIsServed: a verb written right behind sys.hello, before its answer,
// waits at the gate for the hello and is served, however long the hello takes within the bound.
func TestAVerbPipelinedBehindHelloIsServed(t *testing.T) {
	hold(t, 300*time.Millisecond)
	p := rawServer(t)
	p.send(&golibrpc.Message{ID: 1, Method: "sys.hello", Params: []any{map[string]any{"protocol": Protocol, "name": CLIName}}},
		&golibrpc.Message{ID: 2, Method: "sys.capabilities"})
	got := p.answers(2)
	if errCode(got[1]) != 0 || errCode(got[2]) != 0 {
		t.Fatalf("hello: %+v; the verb behind it: %+v; want both served", got[1].Err, got[2].Err)
	}
}

// TestTheGateWaitsOnlyForAHello: a hello that is refused, a probe (no protocol) and a hello with
// malformed params all answer, and the verb behind each is refused at once, not after the bound;
// a hello held past the bound leaves the verb behind it refused as before, never hung.
func TestTheGateWaitsOnlyForAHello(t *testing.T) {
	saved := helloWait
	helloWait = 2 * time.Second
	t.Cleanup(func() { helloWait = saved })
	for _, c := range []struct {
		name  string
		hello []any
		want  int64
	}{
		{"a probe", []any{map[string]any{}}, CodeHandshakeRequired},
		{"malformed params", []any{"not a map"}, CodeHandshakeRequired},
		{"a refused protocol", []any{map[string]any{"protocol": Protocol + 1, "name": CLIName}}, CodeProtocolMismatch},
	} {
		p := rawServer(t)
		start := time.Now()
		p.send(&golibrpc.Message{ID: 1, Method: "sys.hello", Params: c.hello}, &golibrpc.Message{ID: 2, Method: "sys.capabilities"})
		got := p.answers(2)
		if code := errCode(got[2]); code != c.want || time.Since(start) > time.Second {
			t.Errorf("%s: the verb behind it answered %d after %s; want %d at once", c.name, code, time.Since(start), c.want)
		}
	}
	helloWait = 100 * time.Millisecond
	hold(t, 600*time.Millisecond)
	p := rawServer(t)
	start := time.Now()
	p.send(&golibrpc.Message{ID: 1, Method: "sys.hello", Params: []any{map[string]any{"protocol": Protocol, "name": CLIName}}},
		&golibrpc.Message{ID: 2, Method: "sys.capabilities"})
	got := p.answers(2)
	if errCode(got[2]) != CodeHandshakeRequired || time.Since(start) < 100*time.Millisecond || errCode(got[1]) != 0 {
		t.Fatalf("past the bound: verb %+v, hello %+v after %s; want the verb refused, the hello served", got[2].Err, got[1].Err, time.Since(start))
	}
}

// callersFunc is a module.Callers that answers as the function does.
type callersFunc func() (string, bool)

func (f callersFunc) Caller(context.Context, string, string) (string, bool) { return f() }

// TestASessionOpensOnceItSaysWhoItIs: a hello puts the session's protocol, name, token and caller
// in place before the gate admits anything, so a request sent right behind the first hello is never
// one of nobody's, nor an agent's taken for the user's. The caller's check, which can take a while,
// is the moment looked at: the gate is still closed, and the name is there.
func TestASessionOpensOnceItSaysWhoItIs(t *testing.T) {
	s := New(Fixed(), "v")
	sess := &golibrpc.Session{}
	asked := 0
	s.callers = callersFunc(func() (string, bool) {
		asked++
		if err := s.gate(sess, "grants.list"); err == nil {
			t.Error("the gate admits a request before the hello has said who its caller is")
		}
		if id := identOf(sess); id.name != "standin" || id.client == "" || sessionProtocol(sess) != Protocol {
			t.Errorf("while its caller is checked the session has %+v at protocol %d; want its name, a token and %d", id, sessionProtocol(sess), Protocol)
		}
		return "peer@scope", true
	})
	info := map[string]any{"protocol": Protocol, "name": "standin", "crew": map[string]any{"credential": "k"}}
	if _, err := s.hello(context.WithValue(context.Background(), sessionKey{}, sess), sysHello{Info: optionMap{raw: info}}); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("the caller was checked %d times, want once", asked)
	}
	if err := s.gate(sess, "grants.list"); err != nil {
		t.Errorf("after the hello the gate refuses: %v", err)
	}
	if c := callerOf(sess); c != "peer@scope" {
		t.Errorf("the session's caller is %q", c)
	}
}
