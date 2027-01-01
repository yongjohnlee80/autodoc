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
- **It serves nothing.** It runs on the daemon of the AutoDoc that is installed, found on the PATH or
  named in `$AUTOCODE_AUTODOC` ([Another program runs the UI](contract.md#another-program-runs-the-ui)).

In the code: `autocode/go.mod`, `autocode/cmd/autocode`, `.github/workflows/release-autocode.yml`

## Its layout is AutoDoc's, and more

AutoCode's screen is the layout of the AutoDoc it is linked with, and a few pieces put in at named
places as the program starts. The menu entries that do nothing in AutoCode yet, the agents' and the
Inbox's, are left out by name in the same way. A copy would go stale, and would name commands that the AutoDoc a
release is built on may not have. A place that is gone, or there twice, is an error in the tests and
at the start.

In the code: `autocode/layout`

## A project is a folder

To open a project declares nothing, scans nothing and indexes nothing. Its identity is its folder's
whole path, symlinks resolved.

- **What is remembered of it is one file**, in AutoCode's state folder: the KB the user chose for it
  and when it was last opened. Every window shares it. A change is a read, a merge of the fields
  changed and a write under a lock, so two windows never lose each other's, and a field a later
  AutoCode wrote is kept.
- **With no folder named, the last project opens.** When its folder is gone the start page does:
  another project is never opened unasked.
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
  same, and the installer says what to run. It changes nothing of AutoDoc's. The version it asks for is the
  one that `autocode` itself needs, and a test holds the two together.
- **Nothing changes before all is checked:** the checksum, and the version that the new program says. A
  failure leaves the old program as it was. Windows can't replace a program that runs, so there the old one
  is renamed first; an install that is cut off just then is put right by the next, before it needs the
  network.
- **Each archive has the licences** of AutoCode and of everything that build is made from, which
  `autocode/notices.sh` gathers from the modules themselves: from the folders of the packages that go into
  it, and of the files they embed. A part without a licence stops the release.

- **The icon is one drawing,** `autocode/icon/autocode.svg`. `make-icon.sh` beside it makes the picture for
  Linux and the resource that puts it into `autocode.exe`; both are committed.

In the code: `autocode/install-autocode.sh`, `autocode/install-autocode.ps1`, `autocode/install-test`,
`autocode/notices.sh`, `autocode/icon`, `.github/workflows/release-autocode.yml`
