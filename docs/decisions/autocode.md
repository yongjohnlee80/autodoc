# AutoCode

AutoCode is AutoDoc's UI over a project folder: a program of its own, in this repository.

## A module of its own

`autocode/` is a Go module, `github.com/yongjohnlee80/autodoc/autocode`, with its own versions
(`autocode/vX.Y.Z`) and its own releases.

- **It is built on a released AutoDoc.** Its `go.mod` requires one and replaces nothing, so a release
  is compiled from exactly what a tag builds. On canary and in the release's pull request, CI builds
  it on the same commit's AutoDoc, with a `go.work` that is never committed.
- **AutoDoc never imports it.** CI checks that no package of the root module does.
- **It may use AutoDoc's `internal/` packages.** Go allows it by the import path, and the two change
  in one repository.
- **AutoDoc's latest release stays the repository's latest.** Installers ask GitHub for it, so
  AutoCode's are published without the mark, and the workflow fails if one ever has it.
- **It serves nothing.** It runs on the daemon of the AutoDoc that is installed: the one named in
  `$AUTOCODE_AUTODOC`, else the one on the PATH, else where AutoDoc's installer put it. Who has too old a one is
  told which release is needed; who has none is told in the window, for a program started from the desktop's menu
  has nobody who reads what it prints ([Another program runs the UI](contract.md#another-program-runs-the-ui)).

In the code: `autocode/go.mod`, `autocode/cmd/autocode`, `.github/workflows/release-autocode.yml`

## Its layout is AutoDoc's, and more

AutoCode's screen is the layout of the AutoDoc it is linked with, and a few pieces put in at named
places as the program starts. A copy would go stale, and would name commands that the AutoDoc a
release is built on may not have. A place that is gone, or there twice, is an error in the tests and
at the start.

**The menus are AutoCode's own**, in the place of AutoDoc's, grouped for a code editor: the project is in
File, and the KB with its todos in Workspace. AutoDoc's menus are about notes, and one list for both served
neither. So that a row AutoDoc adds isn't missed, a test fails until the row is in AutoCode's menus or is
named as left out, with a reason. The agents' rows are left out until AutoCode runs agents.

**F1 and the Space card are in AutoCode's words**, in every language: its catalogs replace AutoDoc's texts by their
ids. Its own keys, for a project and its tree, are on AutoDoc's card beside the others, in English alone for now:
AutoDoc translates only the keys that its own catalog knows.

In the code: `autocode/layout`

## A project is a folder

Any folder is a project once it is opened. The start page takes one opened before, one looked for, or a path
typed; for a path with no folder it asks whether to create it. File › New project… creates one by name, with a
git repository in it if asked. With none open, the place of the project's tree says so and offers both.

To open a project declares nothing, scans nothing and indexes nothing. Its identity is its folder's
whole path, symlinks resolved.

- **What is remembered of it is one file**, in AutoCode's state folder: the KB the user chose for it
  and when it was last opened. Every window shares it. A change is a read, a merge of the fields
  changed and a write under a lock, so two windows never lose each other's, and a field a later
  AutoCode wrote is kept.
- **With no folder named, the last project opens.** When its folder is gone the start page does:
  another project is never opened unasked.
- **A new file goes into the project's folder,** called just what was typed: no `.md` is added, whichever KB
  stands beside the project.
- **A move cannot half happen.** All that can fail comes first, and an error leaves the window where
  it was, with nothing told to anyone. Then the project, the KB and what follows them change in one
  turn of the loop.

In the code: `autocode/project`, `autocode/start`

## The tree shows the disk

The tree reads the project's folder from the disk, not from an index. A folder is read when it is
first opened, off the loop, and the folders that were read are watched for what comes and goes. A
folder opened under another stays open as the one above it is read again. Only `.git` is left out.

**The tree is in no one's way.** Windows lets a folder be neither deleted nor renamed while certain
handles to it, or to anything beneath it, are open. So there the project is watched whole, by one watch
on its folder, and every folder is read beneath a handle on the project's: another program can delete
or rename any folder in it, open in the tree or not. Linux has no watch of a whole tree but one for each
folder in it, so there, and on macOS, each folder that was read has a watch of its own.

In the code: `autocode/tree`

## Each project has a session of its own

Decided 2026-12-31. A project's terminals and open files go on without the window, in a
[session](sessions.md#another-programs-sessions) of AutoCode's own.

- **A session is in one project for good.** To open another project is to go to its session: the last used
  that is live there, else a new one. The window starts again for it, asked first over unsaved files. The
  session that is left goes on when something runs in it, and ends when nothing does. The other way, one
  session that moves along, would leave the terminals of several projects in one place.
- **A window that has no project yet keeps its session** for the first one opened, unless one is live there.
- **`autocode <folder>` asks nothing**: it opens that project's session. With no folder named, the user is
  asked when a session is live, and a new one is in the last project.
- **A session has one window.** A second window on the project asks whether to take it over. Left there, it
  has a new session of its own in the same project, so a project can have two.
- **No daemon is needed to find a project's session.** Each session keeps its folder in a file of its own.
- **When a session's folder is gone** the start page says which, and the session's terminals are there.
- **On macOS a window has no session yet**, as AutoDoc's: `autocode --no-session=false` opens one, to try it.
- **`autocode --no-session`** opens a window without one, whose terminals end with it. `autocode session`
  lists, renames and ends them without a window; a folder of that name is `autocode ./session`.

In the code: `autocode/cmd/autocode`, `ProjectSession` in `tui/productproject.go`, `LiveIn` in
`internal/sessionhost/journal.go`

## Installing it

Decided 2027-01-01. AutoCode has installers of its own, `autocode/install-autocode.sh` and
`install-autocode.ps1`, and nobody needs them to use AutoDoc. Each downloads a release's archive, checks it
against its sha256, and puts the program where AutoDoc's installer puts AutoDoc's: `~/.local/bin`, or
`%LOCALAPPDATA%\Programs\AutoCode`. An entry in the desktop's menu goes with it on Linux and Windows. Run
again, an installer updates.

- **The newest release is looked up in the list of releases.** AutoCode's are in AutoDoc's repository, under
  `autocode/v*` tags, and never marked the latest: AutoDoc's installers and its look for an update ask GitHub
  for that one. So the installer takes the highest version in the whole list. A draft, one marked a
  prerelease, and one with a suffix, a release candidate, are installed only when they are named.
- **AutoDoc is the user's.** When it is missing, or older than AutoCode needs, AutoCode is installed all the
  same. Of an older one the installer says what to run, and changes nothing: it may be Homebrew's or mise's.
  A missing one it offers to install, by AutoDoc's own installer, and only when somebody answers yes: with
  `--yes`, or nobody to ask, it says what to run. AutoCode's window says so too when it finds none. The
  version that is asked for is the one that `autocode` itself needs, and a test holds the two together.
- **Nothing changes before all is checked:** the checksum, and the version that the new program says. A
  failure leaves the old program as it was. Windows can't replace a program that runs, so there the old one
  is renamed first; an install that is cut off just then is put right by the next, before it needs the
  network.
- **Each archive has the licences** of AutoCode and of everything that build is made from, which
  `autocode/notices.sh` gathers from the modules themselves: from the folders of the packages that go into
  it, and of the files they embed. A part without a licence stops the release.
- **The icon is one drawing,** `autocode/icon/autocode.svg`. `make-icon.sh` beside it makes the picture for
  Linux and the resource that puts it into `autocode.exe`; both are committed.
- **The release can be rehearsed.** Run by hand, its workflow builds every archive under a version that says
  what it is, and keeps them with the run. Only a pushed `autocode/v*` tag publishes.
- **A release is public only when it is whole.** It is a draft while its files are uploaded, which the
  installers skip. Published once, no run changes it: a file of a later build wouldn't match the checksum
  of an earlier one. One that lacks a file is an error, for a person to look at.

In the code: `autocode/install-autocode.sh`, `autocode/install-autocode.ps1`, `autocode/install-test`,
`autocode/notices.sh`, `autocode/publish.sh`, `autocode/icon`, `.github/workflows/release-autocode.yml`
