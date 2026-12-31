package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui"
	"github.com/yongjohnlee80/autodoc/tui/agents"
)

// `autodoc session …`: the work sessions without a window (docs/decisions/sessions.md).

const sessionUsage = `usage: autodoc session <command>

  autodoc session list [--all] [--json]    the live sessions; --all: those that are over too
  autodoc session history <session>        what happened in one
  autodoc session rename <session> <name>
  autodoc session end <session>            stop its agents and terminals

A session is named by its name, or by its id.
`

// sessionCommandArgs is args as sessionMain takes them, and the --config before them, when they are an
// `autodoc session …`.
func sessionCommandArgs(args []string) (rest []string, configPath string, ok bool) {
	if len(args) > 1 && (args[0] == "--config" || args[0] == "-config") {
		configPath, args = args[1], args[2:]
	}
	if len(args) == 0 || args[0] != "session" {
		return nil, "", false
	}
	return args[1:], configPath, true
}

// sessionMain runs them and is the exit code: 0, 1 for a failure, 2 for usage.
func sessionMain(ctx context.Context, configPath string, args []string, stdout, stderr io.Writer) int {
	return sessionsMain(ctx, "autodoc", sessionUsage, func(ctx context.Context) (*sessionCLI, error) { return sessionClient(ctx, configPath) }, args, stdout, stderr)
}

// sessionsMain is sessionMain for the program called name, whose sessions connect reaches.
func sessionsMain(ctx context.Context, name, usage string, connect func(context.Context) (*sessionCLI, error), args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprint(stdout, usage)
		return 0
	}
	want := map[string]int{"list": 0, "history": 1, "rename": 2, "end": 1}
	n, known := want[args[0]]
	fs := flag.NewFlagSet(name+" session "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	all, asJSON := new(bool), new(bool)
	if args[0] == "list" {
		fs.BoolVar(all, "all", false, "those that are over too")
		fs.BoolVar(asJSON, "json", false, "as session.list answers them")
	}
	if !known || fs.Parse(args[1:]) != nil || fs.NArg() != n {
		fmt.Fprint(stderr, usage)
		return 2
	}
	c, err := connect(ctx)
	if err == nil {
		defer c.Close()
		switch args[0] {
		case "list":
			err = c.list(ctx, *all, *asJSON, stdout)
		case "history":
			err = c.history(ctx, fs.Arg(0), stdout)
		case "rename":
			err = c.rename(ctx, fs.Arg(0), fs.Arg(1))
		case "end":
			err = c.end(ctx, fs.Arg(0), stdout)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, name+":", err)
		return 1
	}
	return 0
}

// sessionFlags say which session a window opens in: --session's, --new's, or neither.
type sessionFlags struct {
	name  string
	fresh bool
	next  string // the one that the AutoDoc this one replaces was sent to (tui.EnvSessionNext): over the others
}

// opening is what a window opens in: the session of that id, "" for none; the workspace; and, for a new
// session, the one whose files it opens, with its agents or not.
type opening struct {
	id, workspace, from string
	agents              bool
	instead             bool   // from was to be gone back to, and is over
	gone                string // the workspace that the session was in, when the daemon has it no more
}

// open says what to open: workspace, else the session's own. Only --session, which the user typed, can
// fail for its session: a program that takes another's place opens, whatever became of its session.
func (f sessionFlags) open(ctx context.Context, configPath, workspace string) (opening, error) {
	if f.next != "" {
		return f.after(ctx, configPath, workspace), nil
	}
	switch {
	case f.fresh && f.name != "":
		return opening{}, errors.New("--session goes back to a session, and --new starts one: give one of them")
	case f.fresh:
		return opening{id: sessionhost.NewID(), workspace: workspace}, nil
	case f.name == "":
		o := opening{workspace: workspace}
		if os.Getenv(tui.EnvSessionHost) == "" && sessionsOn(configPath) { // else that says which
			o.id = tui.AskSession
		}
		return o, nil
	}
	c, err := sessionClient(ctx, configPath)
	if err != nil {
		return opening{}, err
	}
	defer c.Close()
	w, err := c.find(ctx, f.name)
	if err != nil {
		return opening{}, err
	}
	if w.State != store.WorkLive || !sessionhost.Runs(ctx, c.stateDir, w.ID) {
		return opening{}, fmt.Errorf("session %q is over: autodoc session list names the live ones, and Go › Sessions opens it anew", f.name)
	}
	o := opening{id: w.ID, workspace: workspace}
	if workspace == "" {
		o.workspace, o.gone = c.workspaceOf(ctx, w)
	}
	return o, nil
}

// sessionsOn is [sessions] enabled. A config that can't be read is the window's to say.
func sessionsOn(configPath string) bool {
	e, err := endpoint.Load(configPath) // which knows the default file's path
	return err == nil && e.Config.Sessions.On()
}

// nextWait is how long a relaunch waits for the daemon to say which workspace the session is in.
const nextWait = 3 * time.Second

// after is what a relaunch opens (tui.RelaunchIn). The session's process is asked for by its id, not the
// daemon, which may be away, or not know it yet. One that doesn't answer is over: a new session opens
// with its files. The arguments' workspace is where the program began, so the session's own is taken
// when it is known, and without either the one last used is.
func (f sessionFlags) after(ctx context.Context, configPath, workspace string) opening {
	next := tui.ReadNext(f.next)
	o := opening{id: next.Session, from: next.From, agents: next.Agents}
	if next.From == "" {
		e, err := endpoint.Load(configPath)
		if err == nil {
			var p endpoint.Paths
			if p, err = e.Paths(); err == nil && !sessionhost.Runs(ctx, p.StateDir, next.Session) {
				o.from, o.instead = next.Session, true
			}
		}
		if err != nil {
			return opening{workspace: workspace} // the config's own error is the window's to say
		}
	}
	if o.from != "" {
		o.id = sessionhost.NewID()
	}
	o.workspace, o.gone = sessionWorkspace(ctx, configPath, cmp.Or(o.from, o.id))
	return o
}

// workspaceOf is the workspace that w is in, by the name it has now; or gone, the name it had, when the
// daemon has it no more. Both are "" when it is in none, or that can't be said.
func (c *sessionCLI) workspaceOf(ctx context.Context, w store.WorkSession) (now, gone string) {
	var all []struct{ UID, Name string }
	if w.Workspace == "" || c.ask(ctx, &all, "workspace.list") != nil {
		return "", ""
	}
	for _, x := range all {
		if w.WorkspaceUID != "" && x.UID == w.WorkspaceUID || w.WorkspaceUID == "" && x.Name == w.Workspace {
			return x.Name, ""
		}
	}
	return "", w.Workspace
}

// sessionWorkspace is workspaceOf the session of that id, waited for nextWait at most; a test's is its own.
var sessionWorkspace = func(ctx context.Context, configPath, id string) (now, gone string) {
	ctx, cancel := context.WithTimeout(ctx, nextWait)
	defer cancel()
	c, err := sessionClient(ctx, configPath)
	if err != nil {
		return "", ""
	}
	defer c.Close()
	w, err := c.find(ctx, id)
	if err != nil {
		return "", ""
	}
	return c.workspaceOf(ctx, w)
}

// sessionTold is how long a session that ends may take to say so: it waits two seconds for the daemon.
const sessionTold = 5 * time.Second

type sessionCLI struct {
	*client.Session
	stateDir string
	program  string // whose sessions they are
	projects bool   // each is in a folder, which stands where the workspace does
}

func sessionClient(ctx context.Context, configPath string) (*sessionCLI, error) {
	e, err := endpoint.Load(configPath)
	if err != nil {
		return nil, err
	}
	p, err := e.Paths()
	if err != nil {
		return nil, err
	}
	s := client.NewSession(p.Socket, func() (string, error) { return client.SpawnServe(e.ConfigPath, p.StateDir) }).As(rpc.CLIName).WithInfo(cliWho()).
		UseHandoffs(p.StateDir).ForPaths(p)
	if err := s.Connect(ctx); err != nil {
		return nil, err
	}
	c := &sessionCLI{Session: s, stateDir: p.StateDir, program: agents.HostProduct}
	_ = sessionhost.ReportLeft(ctx, p.StateDir, s) // what a session that is gone had not told; it is tried again
	return c, nil
}

// ask calls verb, and reads its answer into out.
func (c *sessionCLI) ask(ctx context.Context, out any, verb string, params ...any) error {
	v, err := c.Call(ctx, verb, params...)
	if err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// find is the session of that id, or that name: of several, the one that is live, else the last used.
func (c *sessionCLI) find(ctx context.Context, name string) (store.WorkSession, error) {
	var l []store.WorkSession
	if err := c.ask(ctx, &l, "session.list", c.program, 1000); err != nil {
		return store.WorkSession{}, err
	}
	if i := slices.IndexFunc(l, func(w store.WorkSession) bool { return w.ID == name }); i >= 0 {
		return l[i], nil
	}
	var found []store.WorkSession
	for _, w := range l { // live ones first, then the last used
		if w.Name == name {
			found = append(found, w)
		}
	}
	switch {
	case len(found) == 0:
		return store.WorkSession{}, fmt.Errorf("no session %q: %s session list --all names them", name, c.program)
	case len(found) > 1 && found[1].State == store.WorkLive:
		return store.WorkSession{}, fmt.Errorf("several live sessions are named %q: give the id, %s or %s", name, found[0].ID, found[1].ID)
	}
	return found[0], nil
}

func (c *sessionCLI) list(ctx context.Context, all, asJSON bool, out io.Writer) error {
	l := []store.WorkSession{}
	if err := c.ask(ctx, &l, "session.list", c.program); err != nil {
		return err
	}
	if !all {
		l = slices.DeleteFunc(l, func(w store.WorkSession) bool { return w.State != store.WorkLive })
	}
	if asJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(l)
	}
	if len(l) == 0 {
		fmt.Fprintln(out, "no session is live")
		return nil
	}
	t := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	where := "WORKSPACE"
	if c.projects {
		where = "PROJECT"
	}
	fmt.Fprintln(t, "NAME\t"+where+"\tSTATE\tLAST WINDOW\tID")
	for _, w := range l {
		if c.projects {
			w.Workspace = w.Folder
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", w.Name, w.Workspace, w.State, when(w.LastAttached), w.ID)
	}
	return t.Flush()
}

func when(at int64) string { return time.Unix(0, at).Format("2006-01-02 15:04") }

func (c *sessionCLI) history(ctx context.Context, name string, out io.Writer) error {
	w, err := c.find(ctx, name)
	if err != nil {
		return err
	}
	var h struct{ Events []store.WorkEvent }
	if err := c.ask(ctx, &h, "session.history", w.ID); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s (%s), %s\n", w.Name, w.ID, w.State)
	if w.State == store.WorkLost {
		fmt.Fprintf(out, "  %s  lost: %s\n", when(*w.Ended), w.Why)
	}
	for _, e := range h.Events {
		fmt.Fprintf(out, "  %s  %s\n", when(e.At), strings.Join(strings.Fields(strings.ReplaceAll(e.What, "_", " ")+" "+e.Who+" "+e.Detail), " "))
	}
	return nil
}

func (c *sessionCLI) rename(ctx context.Context, name, to string) error {
	w, err := c.find(ctx, name)
	if err != nil {
		return err
	}
	_, err = c.Call(ctx, "session.rename", w.ID, to)
	return err
}

func (c *sessionCLI) end(ctx context.Context, name string, out io.Writer) error {
	w, err := c.find(ctx, name)
	if err != nil {
		return err
	}
	if w.State != store.WorkLive {
		return fmt.Errorf("the session %q is over already", w.Name)
	}
	if err := sessionhost.End(ctx, c.stateDir, w.ID); err != nil {
		return errors.Join(fmt.Errorf("the session %q did not end", w.Name), err)
	}
	for end := time.Now().Add(sessionTold); w.State == store.WorkLive && time.Now().Before(end); {
		select {
		// NOTE: can't announce: the session's process says that it ended as the last thing it does, to the
		// daemon alone
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		var h struct{ Session store.WorkSession }
		if err := c.ask(ctx, &h, "session.history", w.ID); err != nil {
			return err
		}
		w = h.Session
	}
	fmt.Fprintf(out, "%s has ended\n", w.Name)
	return nil
}
