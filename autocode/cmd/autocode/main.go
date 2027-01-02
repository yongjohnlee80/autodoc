// Command autocode is AutoCode: AutoDoc's UI over a project folder, on the daemon of the AutoDoc that
// is installed (docs/decisions/contract.md#another-program-runs-the-ui). It serves nothing itself.
//
//	autocode [--tui] [--no-session] [dir]   the project at dir, else the one last opened, in a window; in
//	                                        this terminal with --tui, or where the build has no window
//	autocode session …                      its sessions, without a window
//	autocode --version
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"

	"github.com/yongjohnlee80/autodoc/app"
	"github.com/yongjohnlee80/autodoc/autocode/i18n"
	"github.com/yongjohnlee80/autodoc/autocode/layout"
	"github.com/yongjohnlee80/autodoc/autocode/project"
	"github.com/yongjohnlee80/autodoc/autocode/start"
	"github.com/yongjohnlee80/autodoc/autocode/tree"
	autodocconfig "github.com/yongjohnlee80/autodoc/core/config"
	"github.com/yongjohnlee80/autodoc/internal/install"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/internal/userdirs"
	"github.com/yongjohnlee80/autodoc/tui"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// version and buildDate are stamped at build time (-ldflags "-X main.version=…"); with no stamp the
// version is the module's, as go install records it.
var (
	version   = "dev"
	buildDate = ""
)

// name is the program's: its folders', its sessions' and its commands'.
const name = "autocode"

// needsAutodoc is the first AutoDoc whose daemon speaks the protocol this is built with (rpc.Protocol, held
// by a test): it is raised with that.
const needsAutodoc = "v0.3.20"

// EnvAutodoc names the autodoc to run on, in place of the one on PATH.
const EnvAutodoc = "AUTOCODE_AUTODOC"

// exit is os.Exit, and runProduct app.RunProduct: a test sees what main does through them.
var (
	exit       = os.Exit
	runProduct = app.RunProduct
)

func main() {
	if info, ok := debug.ReadBuildInfo(); ok && version == "dev" && info.Main.Version != "" && info.Main.Version != "(devel)" {
		version = info.Main.Version
	}
	exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main, answering its exit code: 2 for arguments it does not take, 1 for what stopped it.
func run(args []string, stdout, stderr io.Writer) int {
	ctx := context.Background()
	if code, ran := app.ProductSession(ctx, name, args, stderr); ran { // needs no autodoc and no project
		return code
	}
	next, _ := app.ProductNext(name) // whatever the arguments are: no program started here is to have it
	if len(args) > 0 && args[0] == "session" {
		p, err := program()
		if err != nil {
			fmt.Fprintln(stderr, "autocode:", err)
			return 1
		}
		return app.ProductSessions(ctx, p, args[1:], stdout, stderr)
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	terminal := flags.Bool("tui", false, "run in this terminal, not in a window (a build without a window always does)")
	none := flags.Bool("no-session", !autodocconfig.Sessions{}.On(), "open no session: the terminals end with the window (=false opens one, where that is not the default)")
	says := flags.Bool("version", false, "print the version, and exit")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage: autocode [--tui] [--no-session] [dir]\n       autocode session <command>")
		flags.PrintDefaults()
	}
	switch err := flags.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return 0
	case err != nil:
		return 2
	case flags.NArg() > 1:
		fmt.Fprintf(stderr, "autocode: one folder at a time, not %q\n", flags.Args())
		return 2
	}
	if *says {
		fmt.Fprintln(stdout, "autocode "+version)
		return 0
	}
	window := hasWindow && !*terminal
	o, err := options(flags.Arg(0), window, next)
	if err != nil {
		fmt.Fprintln(stderr, "autocode:", err)
		return 1
	}
	o.NoSession = *none && next.Session == "" && next.From == "" // one chosen in the window goes over the flag
	return runProduct(ctx, o, window, stderr)
}

// options are the run's, on the project at dir ("" for the one last opened), in a window or a terminal.
// A dir that is named opens in its project's own session, the last used that is live, else a new one; with
// none the user is asked, when one is live. After a relaunch, next's session is opened, and its folder goes over dir. A folder that is gone opens
// the start page, with the session all the same: the terminals that run in it are reached.
func options(dir string, window bool, next tui.RelaunchIn) (tui.LaunchOptions, error) {
	product, err := program()
	if errors.Is(err, errNoAutodoc) && window { // started from a desktop's menu, it has nobody who reads stderr: the window says it
		product, err = programOn(usualAutodoc())
	}
	if err != nil {
		return tui.LaunchOptions{}, err
	}
	screen, err := layout.Main(tui.MainQML(window), slices.Concat((*start.Page).Keys(nil), (*tree.Tree).Keys(nil)))
	if err != nil {
		return tui.LaunchOptions{}, err
	}
	records := project.In(product.StateDir)
	var p project.Project
	gone := ""
	if next.Folder != "" {
		dir = next.Folder
		if at, err := os.Stat(dir); err != nil || !at.IsDir() {
			gone = dir
		}
	}
	if gone == "" {
		if p, err = records.Open(dir); err != nil {
			return tui.LaunchOptions{}, err
		}
	}
	cur := records.Hold(p)
	product.Project, product.KB, product.KBChosen, product.KBRenamed = cur.Root, cur.KB, cur.SetKB, cur.RenameKB
	product.Features = func(c feature.Core) []feature.Feature {
		cur.Use(c)
		return []feature.Feature{tree.New(c, cur), start.New(c, records, cur, gone)}
	}
	session := next.Session
	if dir != "" && p.Root != "" && session == "" && next.From == "" { // a project has its own: nothing is asked
		session = cmp.Or(sessionhost.LiveIn(context.Background(), product.StateDir, p.Root), tui.FreshSession)
	}
	return tui.LaunchOptions{
		Version: version, BuildDate: buildDate, Layout: screen, Product: product,
		Session: session, SessionFrom: next.From, FolderGone: gone,
	}, nil
}

// program is AutoCode as AutoDoc's UI knows it, in no project.
func program() (*tui.Product, error) {
	bin, err := autodocBin()
	if err != nil {
		return nil, err
	}
	return programOn(bin)
}

// programOn is program on the autodoc at bin, which need not be there yet.
func programOn(bin string) (*tui.Product, error) {
	config, state, err := folders()
	if err != nil {
		return nil, err
	}
	return &tui.Product{
		Name: name, Title: "AutoCode",
		Autodoc: bin, AutodocConfig: os.Getenv(app.EnvConfig), Needs: needsAutodoc,
		ConfigDir: config, StateDir: state,
		Project:      func() string { return "" },
		Translations: i18n.Files,
		Sessions:     true,
	}, nil
}

// autodocBin is the installed autodoc, by absolute path: $AUTOCODE_AUTODOC's, else PATH's, else where
// AutoDoc's installer put it. A program started from the desktop's menu often has a PATH without that place.
func autodocBin() (string, error) {
	if named := os.Getenv(EnvAutodoc); named != "" {
		bin, err := exec.LookPath(named)
		if err != nil {
			return "", fmt.Errorf("$%s names an AutoDoc that can't be run: %w", EnvAutodoc, err)
		}
		return filepath.Abs(bin)
	}
	bin, err := exec.LookPath("autodoc")
	if err == nil {
		return filepath.Abs(bin)
	}
	for _, at := range installed() {
		if bin, err := exec.LookPath(at); err == nil {
			return bin, nil
		}
	}
	return "", fmt.Errorf("%wAutoCode runs on AutoDoc %s or newer, and none was found.\nInstall it from https://github.com/yongjohnlee80/autodoc/releases, or name it in $%s", errNoAutodoc, needsAutodoc, EnvAutodoc)
}

// errNoAutodoc is that none is installed. It has no words of its own: what it is wrapped in says all.
var errNoAutodoc = errors.New("")

// installed are the places where AutoDoc's installer puts it, by absolute path: its record's, and the one it
// takes when none is asked for.
func installed() (at []string) {
	if r, ok, err := install.Current(); ok && err == nil && filepath.IsAbs(r.Bin) {
		at = append(at, r.Bin)
	}
	if usual := usualAutodoc(); usual != "" {
		at = append(at, usual)
	}
	return at
}

// usualAutodoc is where AutoDoc's installer puts it when it isn't told otherwise; "" for a user with no home.
func usualAutodoc() string {
	if runtime.GOOS == "windows" {
		dir, err := userdirs.State(nil) // %LocalAppData%
		if err != nil {
			return ""
		}
		return filepath.Join(dir, "Programs", "AutoDoc", "autodoc.exe")
	}
	home, err := userdirs.Home(nil)
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "bin", "autodoc")
}

// folders are AutoCode's own, beside AutoDoc's: what the user writes, and what it keeps.
func folders() (config, state string, err error) {
	beside, err := autodocconfig.DefaultPath() // <folder>/autodoc/config.toml
	if err != nil {
		return "", "", err
	}
	state, err = userdirs.State(nil)
	if err != nil {
		return "", "", err
	}
	return filepath.Join(filepath.Dir(filepath.Dir(beside)), name), filepath.Join(state, name), nil
}
