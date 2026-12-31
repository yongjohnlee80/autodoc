// Command autocode is AutoCode: AutoDoc's UI over a project folder, on the daemon of the AutoDoc that
// is installed (docs/decisions/contract.md#another-program-runs-the-ui). It serves nothing itself.
//
//	autocode [--tui] [dir]   the project at dir, else the one last opened
//	autocode --version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"

	"github.com/yongjohnlee80/autodoc/app"
	"github.com/yongjohnlee80/autodoc/autocode/i18n"
	"github.com/yongjohnlee80/autodoc/autocode/layout"
	"github.com/yongjohnlee80/autodoc/autocode/project"
	"github.com/yongjohnlee80/autodoc/autocode/start"
	"github.com/yongjohnlee80/autodoc/autocode/tree"
	autodocconfig "github.com/yongjohnlee80/autodoc/core/config"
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
	flags := flag.NewFlagSet("autocode", flag.ContinueOnError)
	flags.SetOutput(stderr)
	terminal := flags.Bool("tui", false, "run in this terminal, not in a window")
	says := flags.Bool("version", false, "print the version, and exit")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage: autocode [--tui] [dir]")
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
	o, err := options(flags.Arg(0), !*terminal)
	if err != nil {
		fmt.Fprintln(stderr, "autocode:", err)
		return 1
	}
	return runProduct(context.Background(), o, !*terminal, stderr)
}

// options are the run's, on the project at dir ("" for the one last opened), in a window or a terminal.
func options(dir string, window bool) (tui.LaunchOptions, error) {
	bin, err := autodocBin()
	if err != nil {
		return tui.LaunchOptions{}, err
	}
	config, state, err := folders()
	if err != nil {
		return tui.LaunchOptions{}, err
	}
	screen, err := layout.Main(tui.MainQML(window))
	if err != nil {
		return tui.LaunchOptions{}, err
	}
	records := project.In(state)
	p, err := records.Open(dir)
	if err != nil {
		return tui.LaunchOptions{}, err
	}
	cur := records.Hold(p)
	return tui.LaunchOptions{
		Version: version, BuildDate: buildDate, Layout: screen,
		Product: &tui.Product{
			Name: "autocode", Title: "AutoCode",
			Autodoc: bin, AutodocConfig: os.Getenv(app.EnvConfig),
			ConfigDir: config, StateDir: state,
			Project: cur.Root, KB: cur.KB, KBChosen: cur.SetKB, KBRenamed: cur.RenameKB,
			Translations: i18n.Files,
			Features: func(c feature.Core) []feature.Feature {
				cur.Use(c)
				return []feature.Feature{tree.New(c, cur), start.New(c, records, cur)}
			},
		},
	}, nil
}

// autodocBin is the installed autodoc, by absolute path: $AUTOCODE_AUTODOC's, else PATH's.
func autodocBin() (string, error) {
	name := os.Getenv(EnvAutodoc)
	if name == "" {
		name = "autodoc"
	}
	bin, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("AutoCode runs on AutoDoc, and none was found (%w).\nInstall it from https://github.com/yongjohnlee80/autodoc/releases, or name it in $%s", err, EnvAutodoc)
	}
	return filepath.Abs(bin)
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
	return filepath.Join(filepath.Dir(filepath.Dir(beside)), "autocode"), filepath.Join(state, "autocode"), nil
}
