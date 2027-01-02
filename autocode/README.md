<p><img src="icon/autocode.svg" alt="" width="96" height="96"></p>

# AutoCode

**An editor for a project folder, with your notes beside it and terminals that keep running.**

AutoCode opens a folder and gives you its files, an editor, terminals, and the knowledge base that
belongs to the project. Close the window and the terminals go on; open it again and they are there. It
runs in a window of its own, or in your terminal.

It is built on [AutoDoc](../README.md), a knowledge base of Markdown files, and **needs AutoDoc installed**.

![AutoCode with a project open: its files on the left, a source file in the middle, a terminal below](media/autocode.png)

> **This is a first release.** It is a small, quick editor for now. It has no language servers, no git
> view, no debugger and no AI agents yet: see [What isn't there yet](#what-isnt-there-yet).

## Install

**1. AutoDoc first**, if you don't have it. (Or go on to step 2: AutoCode's installer offers to install it.)
On Linux and macOS:

```sh
curl -fsSL https://github.com/yongjohnlee80/autodoc/releases/latest/download/install-autodoc.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://github.com/yongjohnlee80/autodoc/releases/latest/download/install-autodoc.ps1 | iex
```

AutoCode needs AutoDoc v0.3.20 or newer. If yours is older, update it in its own window, **Help › About**. AutoCode
tells you when AutoDoc is missing, too old, or still running in an older version.

**2. Then AutoCode.** On Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/yongjohnlee80/autodoc/main/autocode/install-autocode.sh | sh
```

On Windows:

```powershell
irm https://raw.githubusercontent.com/yongjohnlee80/autodoc/main/autocode/install-autocode.ps1 | iex
```

It is installed for you alone, with no `sudo` and no administrator rights, and its checksum is verified.
AutoDoc isn't changed.

**To update**, run the same line again. AutoCode doesn't look for new versions by itself yet.

**Or with a package manager**, on Linux and macOS:

- Homebrew, with AutoDoc. Name both, as Homebrew installs from a tap only what you name yourself. On Linux,
  both are the terminal version:

  ```sh
  brew install yongjohnlee80/tap/autodoc yongjohnlee80/tap/autocode
  ```

- mise, beside an AutoDoc you already have. Use both lines as they are: the two programs come from one
  repository, and the first line tells mise which is which.

  ```sh
  mise tool-alias set autocode 'github:yongjohnlee80/autodoc[version_prefix=autocode/v,matching=autocode-,rename_exe=autocode]'
  mise use -g autocode
  ```

  mise leaves out releases that are less than a day old, and the list it reads can be some hours behind.
  So for a new release it says `no versions found`. To have it at once, set both aside for the second line:

  ```sh
  MISE_USE_VERSIONS_HOST=0 MISE_MINIMUM_RELEASE_AGE=0s mise use -g autocode
  ```

These two update it in their own way: `brew upgrade autocode`, `mise upgrade autocode`. With mise, a new
release needs the same two settings in front of `mise upgrade autocode`, or a day's patience.

If mise no longer finds `autodoc` afterwards, AutoCode's options went to AutoDoc's entry instead. This puts it
back: `mise unuse -g github:yongjohnlee80/autodoc`, then `mise use -g github:yongjohnlee80/autodoc`.

| System | What works |
|---|---|
| Linux (x86-64) | The window and the terminal version |
| Linux (ARM64) | The same two. Built automatically; the terminal version starts under an emulator, and **nobody has tried it on a real machine yet** |
| Windows 11 (x86-64) | The window and the terminal version. The program isn't signed, so Windows may say that the publisher is unknown |
| macOS (Intel, Apple silicon) | It is built and tested automatically, but **nobody has tried it by hand yet**. Start it from a terminal: there is no app to click. Terminals end with the window there, unless you start it with `--no-session=false` |

## First steps

```sh
autocode ~/work/greeter        # open a folder in a window
autocode --tui ~/work/greeter  # the same, in this terminal
autocode                       # the project you had open last, or a page to choose one
```

The terminal version, which Homebrew installs on Linux, has no window: it needs no `--tui`.

In Windows PowerShell, write `$HOME\work\greeter`: the `~` isn't understood there.

If the command isn't found, the folder it's in isn't on your `PATH` yet. The installer's last lines say what
to do: add the line it prints to your shell's rc file (on Windows, run it), then open a new terminal.
AutoCode is in your applications menu as well, on Linux and Windows.

The first start asks whether you use Vim's keys. Either answer is fine, and **Options › Editor mode**
changes it later.

- **Open a file:** click it in the tree on the left and press Enter. **Ctrl+S** saves it.
- **Make a file:** **File › New file…** (Ctrl+N) opens a new page. **Ctrl+S** in it asks for its name,
  `hello.go` for example, and puts it in the project's folder.
- **Open a terminal** with **Terminal › Terminal**. It starts in the project's folder.
- **Go to another project** with **File › Open project…**: choose one you had open before, type a folder, or look
  for one with **Browse…**. Any folder is a project. One that doesn't exist yet is created, if you say so.
- **Start a new project** with **File › New project…**: give it a name and a place. Tick the box to start a git
  repository in it.
- **Choose the project's knowledge base** with **Workspace › Choose KB…**. AutoCode remembers it for the project.
  If the list is empty, **Manage…** there makes one from a folder of notes; then choose it. **Ctrl+G**
  searches it by words. To search by meaning too, add a model under **Workspace › Search models…** and choose
  it for the KB in **Manage…**.
- **Every key** is under **Help › Keys** (F1). With Vim's keys, Space shows a card of commands;
  **Ctrl+Space** shows it in every mode. On it, **P** opens a project, **N** makes a new one, and **E** is the
  project's tree.

## Sessions: your terminals go on without the window

Each project has a **session**: its terminals and its open files. It doesn't end with the window.

- **Closing the window** while something runs asks what to do. **Keep it live** is the first answer: your
  build, server or test run goes on. If the window crashes, it goes on as well.
- **Coming back:** `autocode <folder>` opens that project as you left it. `autocode` alone asks which
  session to open when one is live.
- **Changing project** leaves the first one's terminals running, and brings them back when you return.
- **Terminal › Sessions…** lists them, with what happened in each; there you can rename one or end it.

Without a window:

```sh
autocode session list              # those that are live; --all adds those that are over
autocode session end <name>        # stop its terminals
autocode --no-session <folder>     # a window whose terminals end with it
```

A session lasts until you end it, log out or restart the computer.

## Where its files are

AutoCode writes nothing into your project, and leaves AutoDoc's files alone.

| | Linux and macOS | Windows |
|---|---|---|
| The program | `~/.local/bin/autocode` | `%LOCALAPPDATA%\Programs\AutoCode\autocode.exe` |
| Your settings, keys and themes | `~/.config/autocode` | `%USERPROFILE%\.config\autocode` |
| Its projects and sessions | `~/.local/state/autocode` | `%LOCALAPPDATA%\autocode` |

**To remove it**, end its sessions (`autocode session list` names them), then delete the program. Delete the
other two as well to lose your settings, and its list of projects and sessions; the projects themselves are
not touched. What the installer added besides: on Linux
`~/.local/share/applications/autocode.desktop` and
`~/.local/share/icons/hicolor/512x512/apps/autocode.png`, on Windows AutoCode in the Start menu.

AutoCode uses the AutoDoc on your `PATH`, or the one that its installer put in place. To use another, name
it in `$AUTOCODE_AUTODOC`.

## What isn't there yet

In the order planned:

1. **Editor:** split views, folding, search and replace across the project's files, quick file pickers,
   making and moving files in the tree.
2. **Language servers:** errors, completion, go to definition.
3. **Git**, then **running and debugging**, then **AI agents** that work in the project.

For AI agents beside your notes today, use [AutoDoc](../README.md).

## More

- [Why it is as it is](../docs/decisions/autocode.md): the decisions behind AutoCode.
- [Report a problem](https://github.com/yongjohnlee80/autodoc/issues). Say `autocode --version` and
  `autodoc --version`, and your system.
- AutoCode is in AutoDoc's repository, in the folder `autocode/`, under [the same licence](../LICENSE).
