#!/bin/sh
# autocode/install-test/run.sh: the cells of AutoCode's installer (docs/decisions/autocode.md#installing-it).
#
# Each runs install-autocode.sh against a fake release made here (a file:// --base-url), in a fresh HOME,
# and checks what it did on disk. The fake autocode is a shell script that answers --version.
#
#   sh autocode/install-test/run.sh        (from the repo's root; Linux or macOS; needs curl, tar)
#
# It prints a PASS or FAIL line per cell; its exit status is the number of failures.
set -u

here=$(cd "$(dirname "$0")" && pwd)
script="$here/../install-autocode.sh"
work=$(mktemp -d 2>/dev/null || mktemp -d -t autocode-installer-test)
trap 'rm -rf "$work"' EXIT

# Nothing of the tester's own is reached, whatever a cell forgets: this script's home and its XDG folders are
# a folder that no cell may write into, and the last cell looks there.
watched="$work/watched"
mkdir -p "$watched" "$work/scratch"
HOME=$watched XDG_DATA_HOME=$watched/data XDG_STATE_HOME=$watched/state XDG_CONFIG_HOME=$watched/config XDG_CACHE_HOME=$watched/cache
export HOME XDG_DATA_HOME XDG_STATE_HOME XDG_CONFIG_HOME XDG_CACHE_HOME
pass=0
fail=0

case $(uname -s) in Linux) os=linux ;; Darwin) os=darwin ;; *) echo "linux or macOS only" >&2; exit 1 ;; esac
case $(uname -m) in x86_64 | amd64) arch=amd64 ;; aarch64 | arm64) arch=arm64 ;; *) arch=$(uname -m) ;; esac
if command -v sha256sum >/dev/null 2>&1; then sum() { sha256sum "$1" | cut -d' ' -f1; }; else sum() { shasum -a 256 "$1" | cut -d' ' -f1; }; fi

ok() { pass=$((pass + 1)); echo "PASS  $1"; }
bad() { fail=$((fail + 1)); echo "FAIL  $1: $2"; }

R="$work/release"

# fake FILE NAME VERSION makes a program that says "NAME VERSION".
fake() {
	mkdir -p "$(dirname "$1")"
	printf '#!/bin/sh\n[ "${1:-}" = --version ] && echo "%s %s"\n' "$2" "$3" >"$1"
	chmod 0755 "$1"
}

# publish VERSION [SAYS] adds that AutoCode release, its binary saying SAYS (VERSION when not given).
publish() {
	d="$R/download/autocode/$1"
	n="autocode-$1-$os-$arch"
	mkdir -p "$d"
	fake "$work/build/$1/$n" autocode "${2:-$1}"
	printf 'a picture' >"$work/build/$1/autocode.png"
	tar -czf "$d/$n.tar.gz" -C "$work/build/$1" "$n" autocode.png
	printf '%s  %s\n' "$(sum "$d/$n.tar.gz")" "$n.tar.gz" >"$d/$n.tar.gz.sha256"
}

# page FILE TAG... writes a page of the list of releases as GitHub's API does, in that order. TAG+pre is
# marked a prerelease, and TAG+draft a draft.
page() {
	to="$R/$1"
	shift
	{
		printf '['
		sep=""
		for t in "$@"; do
			pre=false draft=false
			case $t in *+pre) pre=true ;; *+draft) draft=true ;; esac
			printf '%s\n  {\n    "url": "https://api.github.com/x",\n    "author": {\n      "login": "x"\n    },\n    "tag_name": "%s",\n    "name": "x",\n    "draft": %s,\n    "prerelease": %s,\n    "body": "a note,\\n\\"tag_name\\": \\"autocode/v9.9.9\\", \\"prerelease\\": false, of text"\n  }' "$sep" "${t%%+*}" "$draft" "$pre"
			sep=,
		done
		printf '\n]\n'
	} >"$to"
}
releases() { page releases.json "$@"; }

publish v0.1.0
publish v0.2.0
publish v0.10.0
publish v0.11.0-rc.1
publish v0.12.0 v0.1.0
releases v0.3.20 autocode/v0.1.0 v0.3.19

# The commands that the installer may use, and no other: an autodoc of this machine's is not found.
mkdir -p "$work/tools"
for c in sh curl tar gzip awk sed grep sort head tail tr cut mktemp cp mv rm mkdir chmod cat uname sha256sum shasum update-desktop-database; do
	f=$(command -v "$c") && ln -s "$f" "$work/tools/$c"
done

# fresh NAME starts a cell: a new HOME with a current AutoDoc in it and a dotfile per shell.
fresh() {
	H="$work/home $1" # a space, as a home may have
	mkdir -p "$H"
	for rc in .profile .bashrc .zshrc; do printf '# %s\n' "$rc" >"$H/$rc"; done
	BIN="$H/.local/bin/autocode"
	ENTRY="$H/.local/share/applications/autocode.desktop"
	AD="$H/.local/bin/autodoc"
	fake "$AD" autodoc v9.0.0
}
# in_cell [NAME=VALUE]... COMMAND runs it with the cell's home and tools, and nothing else of the environment.
in_cell() { env -i HOME="$H" TMPDIR="$work/scratch" PATH="$work/tools" "$@"; }
inst() { in_cell sh "$script" --yes --base-url "file://$R" "$@" 2>&1; }
# no_terminal COMMAND runs it where /dev/tty can't be opened, as under CI or docker exec.
# BusyBox's setsid takes no -w, and needs none here: in $(...) it becomes the command.
no_terminal() {
	if setsid -w true 2>/dev/null; then setsid -w "$@"; elif command -v setsid >/dev/null 2>&1; then setsid "$@"; else "$@"; fi
}
says() { "$BIN" --version 2>/dev/null; }

# A fresh install, with nothing of AutoDoc's touched and no rc file.
fresh install
mkdir -p "$H/.local/state/autodoc" && echo kept >"$H/.local/state/autodoc/install.toml"
before=$(cksum "$AD" "$H"/.*rc "$H/.profile" "$H"/.local/state/autodoc/*)
out=$(inst); st=$?
[ $st -eq 0 ] && [ "$(says)" = "autocode v0.1.0" ] && ok "a fresh install" || bad "a fresh install" "status $st; $out"
case $out in *"export PATH=\"$H/.local/bin:\$PATH\""*) ok "the PATH line printed" ;; *) bad "the PATH line printed" "$out" ;; esac
case $out in *"AutoCode needs"* | *"isn't installed"*) bad "a current AutoDoc needs no word" "$out" ;; *) ok "a current AutoDoc needs no word" ;; esac
[ "$(cksum "$AD" "$H"/.*rc "$H/.profile" "$H"/.local/state/autodoc/*)" = "$before" ] && ok "AutoDoc and the rc files untouched" || bad "AutoDoc and the rc files untouched" "a file changed"
if [ "$os" = linux ]; then
	grep -qxF "Exec=\"$BIN\"" "$ENTRY" && ok "the desktop entry runs it" || bad "the desktop entry runs it" "$(cat "$ENTRY" 2>&1)"
	grep -qx "Icon=autocode" "$ENTRY" && [ "$(cat "$H/.local/share/icons/hicolor/512x512/apps/autocode.png")" = "a picture" ] && ok "with AutoCode's icon" || bad "with AutoCode's icon" "$(cat "$ENTRY" 2>&1)"
else
	[ ! -e "$ENTRY" ] && ok "no desktop entry on a Mac" || bad "no desktop entry on a Mac" "$ENTRY"
fi

# Again: nothing changes. With newer releases: the highest version, whatever the list's order, and neither
# AutoDoc's, nor a release candidate, nor what a note quotes.
b=$(cksum "$BIN" "$ENTRY" 2>/dev/null)
out=$(inst); st=$?
case $out in *"installed already"*) again=1 ;; *) again=0 ;; esac
[ $st -eq 0 ] && [ $again -eq 1 ] && [ "$(cksum "$BIN" "$ENTRY" 2>/dev/null)" = "$b" ] && ok "a rerun changes nothing" || bad "a rerun changes nothing" "status $st; $out"
releases autocode/v0.11.0-rc.1 autocode/v0.12.0+pre autocode/v0.15.0+draft v0.3.20 autocode/v0.2.0 autocode/v0.10.0 autocode/v0.1.0
out=$(inst); st=$?
[ $st -eq 0 ] && [ "$(says)" = "autocode v0.10.0" ] && ok "an update, to the highest version" || bad "an update, to the highest version" "status $st; $(says); $out"
tr -d '\n' <"$R/releases.json" >"$work/one-line" && cp "$work/one-line" "$R/releases.json"
fresh one-line
out=$(inst); st=$?
[ "$(says)" = "autocode v0.10.0" ] && ok "a list in one line is read too" || bad "a list in one line is read too" "status $st; $out"
# the fields in any order, text that looks like an end, and a nested object with fields of the same names
fresh order
cat >"$R/releases.json" <<'EOF'
[{"prerelease": false, "draft": true, "tag_name": "autocode/v0.15.0"},
 {"body": "} ] { \"draft\": false \\", "prerelease": true, "tag_name": "autocode/v0.12.0", "draft": false},
 {"assets": [{"tag_name": "autocode/v0.14.0", "draft": false, "prerelease": false}], "prerelease": false,
  "author": {"draft": true}, "draft": false, "tag_name": "autocode/v0.10.0", "x": null, "y": [1, "]", -2.5e+3, [], {}, true]},
 {"tag_name": "autocode/v0.2.0", "draft": false, "prerelease": false}]
EOF
out=$(inst); st=$?
[ "$(says)" = "autocode v0.10.0" ] && ok "a release's fields in any order" || bad "a release's fields in any order" "status $st; $out"

# lines that end anywhere; and a list that isn't whole, or isn't one, is no list
fresh lines
printf '[\n{"tag_name"\n:\n"autocode/v0.10.0","draft":\r\n\tfalse,"prerelease"\n: false\n}\n,{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false}]' >"$R/releases.json"
out=$(inst); st=$?
[ "$(says)" = "autocode v0.10.0" ] && ok "a list whose lines end anywhere" || bad "a list whose lines end anywhere" "status $st; $out"
n=0
for cut in '[{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false}, {"tag_name": "autocode/v0.10' \
	'[{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false},' \
	'[{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false}' \
	'[{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false},]' \
	'[{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false,}]' \
	'[{"tag_name": "autocode/v0.1.0", "draft": false "prerelease": false}]' \
	'[{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false} {}]' \
	'[{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false}}' \
	'[{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false}] []' \
	'[{"tag_name": "autocode/v0.1.0", "draft": false, "prerelease": false, "id": x}]' \
	'{"message": "Not Found"}' '<html>[]</html>' ''; do
	printf '%s' "$cut" >"$R/releases.json"
	out=$(inst); st=$?
	case "$st $out" in "4 "*"couldn't read the list"*) n=$((n + 1)) ;; *) echo "$cut: status $st; $out" ;; esac
done
[ $n -eq 13 ] && [ "$(says)" = "autocode v0.10.0" ] && ok "a list cut short, no JSON, or none: exit 4, not an older version" || bad "a list cut short, no JSON, or none: exit 4, not an older version" "$n of 13 refused, it says $(says)"

fresh pages
hundred=$(i=0; while [ $i -lt 99 ]; do printf 'v0.0.%s ' $i; i=$((i + 1)); done)
# shellcheck disable=SC2086 # a word each
page releases.json autocode/v0.2.0 $hundred
page releases-2.json v0.0.100 autocode/v0.10.0
out=$(inst); st=$?
[ "$(says)" = "autocode v0.10.0" ] && ok "a higher version on a later page is found" || bad "a higher version on a later page is found" "status $st; $out"
rm "$R/releases-2.json"
out=$(inst); st=$?
[ $st -eq 4 ] && [ "$(says)" = "autocode v0.10.0" ] && ok "a page out of reach: exit 4, not an older version" || bad "a page out of reach: exit 4, not an older version" "status $st; $out"
releases autocode/v0.1.0
out=$(inst --version autocode/v0.11.0-rc.1); st=$?
[ $st -eq 0 ] && [ "$(says)" = "autocode v0.11.0-rc.1" ] && ok "a version that is named, by its tag too" || bad "a version that is named, by its tag too" "status $st; $out"

# What is refused leaves the old install as it was.
fresh refused
inst --version 0.1.0 >/dev/null
b=$(cksum "$BIN")
refused() { # NAME ARGS...
	what=$1
	shift
	out=$(inst "$@"); st=$?
	[ $st -eq 4 ] && [ "$(cksum "$BIN")" = "$b" ] && ok "$what: exit 4, the old one untouched" || bad "$what" "status $st; $(says); $out"
}
t="$R/download/autocode/v0.2.0/autocode-v0.2.0-$os-$arch.tar.gz"
cp "$t.sha256" "$work/sha.keep"
printf '%064d  x\n' 0 >"$t.sha256"
refused "a checksum that doesn't match" --version v0.2.0
: >"$t.sha256"
refused "an empty checksum" --version v0.2.0
cp "$work/sha.keep" "$t.sha256"
cp "$t" "$work/tgz.keep"
head -c 60 "$work/tgz.keep" >"$t"
refused "a download cut short" --version v0.2.0
cp "$work/tgz.keep" "$t"
refused "a release that isn't there" --version v0.5.0
refused "a binary that says another version" --version v0.12.0
refused "releases out of reach" --base-url "file://$work/nowhere"
releases v0.3.20 v0.3.19
refused "no AutoCode released yet" --base-url "file://$R"
case $out in *"no AutoCode release"*) ok "and it says so" ;; *) bad "and it says so" "$out" ;; esac
releases autocode/v0.1.0

# AutoDoc missing, too old, newer, and named by the variable that autocode itself reads.
fresh missing
rm "$AD"
out=$(inst); st=$?
case $out in *"AutoDoc isn't installed"*"install-autodoc.sh | sh"*) said=1 ;; *) said=0 ;; esac
[ $st -eq 0 ] && [ $said -eq 1 ] && [ "$(says)" = "autocode v0.1.0" ] && [ ! -e "$AD" ] && ok "AutoDoc missing: AutoCode installed, and the line that installs AutoDoc" || bad "AutoDoc missing" "status $st; $out"
least=$(sed -n 's/^AUTODOC_LEAST=\(v[0-9.]*\).*/\1/p' "$script")
# and with someone at the terminal it offers to install AutoDoc, by AutoDoc's own installer: here one that
# puts a fake AutoDoc there, or fails. util-linux's script gives a command a terminal, and it our answer.
if [ "$os" = linux ] && script -qec true /dev/null >/dev/null 2>&1 </dev/null; then
	mkdir -p "$R/latest/download"
	theirs="$R/latest/download/install-autodoc.sh"
	# answered ANSWER runs the installer in the cell, and gives that answer to what it asks.
	answered() {
		printf '%s\n' "$1" | script -qec "env -i HOME='$H' TMPDIR='$work/scratch' PATH='$work/tools' sh '$script' --no-launcher --base-url 'file://$R'" /dev/null 2>&1
	}
	{
		echo 'mkdir -p "$HOME/.local/bin"'
		echo 'printf "#!/bin/sh\necho autodoc v9.0.0\n" >"$HOME/.local/bin/autodoc"'
		echo 'chmod 0755 "$HOME/.local/bin/autodoc"'
		echo 'echo "the installer of AutoDoc ran"'
	} >"$theirs"
	out=$(answered y)
	case $out in *"Install AutoDoc now"*"the installer of AutoDoc ran"*"Done."*) end=1 ;; *) end=0 ;; esac
	case $out in *"install-autodoc.sh | sh"*) end=0 ;; esac
	[ $end -eq 1 ] && [ "$("$AD" --version)" = "autodoc v9.0.0" ] && ok "AutoDoc missing, and yes: AutoDoc's installer runs" || bad "AutoDoc missing, and yes: AutoDoc's installer runs" "$out"
	rm -f "$AD"
	out=$(inst); st=$?
	case $out in *"install-autodoc.sh | sh"*) end=1 ;; *) end=0 ;; esac
	case $out in *"the installer of AutoDoc ran"*) end=0 ;; esac
	[ $st -eq 0 ] && [ $end -eq 1 ] && [ ! -e "$AD" ] && ok "AutoDoc missing, with --yes: nothing is asked or installed" || bad "AutoDoc missing, with --yes: nothing is asked or installed" "status $st; $out"
	out=$(answered n)
	case $out in *"Install AutoDoc now"*"install-autodoc.sh | sh"*"Done."*) end=1 ;; *) end=0 ;; esac
	[ $end -eq 1 ] && [ ! -e "$AD" ] && ok "AutoDoc missing, and no: the line that installs it" || bad "AutoDoc missing, and no: the line that installs it" "$out"
	# this installer piped into a shell, as the README has it, and an installer of AutoDoc that reads its
	# stdin. By bash where there is one, as macOS' sh is: it reads a script as it goes, so that what is left of
	# it could be taken from it; dash has read on already.
	shell=$(command -v bash || command -v sh)
	echo 'cat >/dev/null; mkdir -p "$HOME/.local/bin"; printf "#!/bin/sh\necho autodoc v0.1.0\n" >"$HOME/.local/bin/autodoc"; chmod 0755 "$HOME/.local/bin/autodoc"; echo "asked for $*"' >"$theirs"
	out=$(printf 'y\n' | script -qec "env -i HOME='$H' TMPDIR='$work/scratch' PATH='$work/tools' '$shell' -s -- --no-launcher --base-url 'file://$R' <'$script'" /dev/null 2>&1)
	case $out in *"asked for --base-url file://$R"*"needs AutoDoc $least"*"Done."*) end=1 ;; *) end=0 ;; esac
	[ $end -eq 1 ] && ok "piped into a shell, from a mirror, and an AutoDoc that is too old all the same" || bad "piped into a shell, from a mirror, and an AutoDoc that is too old all the same" "$out"
	rm -f "$AD"
	echo 'exit 4' >"$theirs"
	out=$(answered y)
	case $out in *"ended with an error"*"won't start before"*"install-autodoc.sh | sh"*"Done."*) end=1 ;; *) end=0 ;; esac
	[ $end -eq 1 ] && ok "AutoDoc's installer fails: it says so, and the line" || bad "AutoDoc's installer fails: it says so, and the line" "$out"
	rm -f "$theirs"
	out=$(answered y)
	case $out in *"didn't download"*"won't start before"*"install-autodoc.sh | sh"*"Done."*) end=1 ;; *) end=0 ;; esac
	[ $end -eq 1 ] && ok "AutoDoc's installer out of reach: it says so, and the line" || bad "AutoDoc's installer out of reach: it says so, and the line" "$out"
else
	echo "SKIP  the offer to install AutoDoc: no script(1) here to answer it with"
fi
for v in v0.3.9 v0.2.99 "$least" "$least-rc.1" v0.10.0 v1.0.0; do
	case $v in v0.3.9 | v0.2.99) want=1 ;; *) want=0 ;; esac
	fake "$AD" autodoc "$v"
	out=$(inst)
	case $out in *"needs AutoDoc $least or newer, and $AD is $v."*) said=1 ;; *) said=0 ;; esac
	[ $said -eq $want ] && [ "$("$AD" --version)" = "autodoc $v" ] && ok "AutoDoc $v, with $least needed" || bad "AutoDoc $v, with $least needed" "$out"
done
fake "$H/else/autodoc" autodoc v0.1.0
out=$(in_cell AUTOCODE_AUTODOC="$H/else/autodoc" sh "$script" --yes --base-url "file://$R" 2>&1)
case $out in *"$H/else/autodoc is v0.1.0"*) ok "the AutoDoc that AUTOCODE_AUTODOC names is the one asked" ;; *) bad "the AutoDoc that AUTOCODE_AUTODOC names is the one asked" "$out" ;; esac
fake "$AD" autodoc v9.0.0
out=$(in_cell AUTOCODE_AUTODOC="$H/nowhere/autodoc" sh "$script" --yes --base-url "file://$R" 2>&1); st=$?
case $out in *"names an AutoDoc that can't be run, $H/nowhere/autodoc"*) said=1 ;; *) said=0 ;; esac
[ $st -eq 0 ] && [ $said -eq 1 ] && ok "one that it names and isn't there is said, though another is installed" || bad "one that it names and isn't there is said, though another is installed" "status $st; $out"
mkdir -p "$H/.local/state/autodoc"
rm "$AD"
printf 'method = "script"\nbin          = "%s"\n' "$H/else/autodoc" >"$H/.local/state/autodoc/install.toml"
out=$(inst)
case $out in *"$H/else/autodoc is v0.1.0"*) ok "the AutoDoc of its install record is found, off the PATH" ;; *) bad "the AutoDoc of its install record is found, off the PATH" "$out" ;; esac
needs=$(sed -n 's/.*needsAutodoc *= *"\(v[0-9.]*\)".*/\1/p' "$here/../cmd/autocode/main.go")
[ "$least" = "$needs" ] && ok "the least AutoDoc is the one that autocode needs" || bad "the least AutoDoc is the one that autocode needs" "the script says $least, cmd/autocode ${needs:-nothing}"
psleast=$(sed -n 's/^\$AutodocLeast = "\(v[0-9.]*\)".*/\1/p' "$here/../install-autocode.ps1" | tr -d '\r')
[ "$psleast" = "$least" ] && ok "install-autocode.ps1 needs the same" || bad "install-autocode.ps1 needs the same" "it says ${psleast:-nothing}"

# The launcher: one that runs another autocode is kept, whether that one is there or not, and --no-launcher
# adds none.
if [ "$os" = linux ]; then
	fresh other-launcher
	mkdir -p "$(dirname "$ENTRY")"
	printf '[Desktop Entry]\nExec=/opt/other/autocode\n' >"$ENTRY"
	b=$(cksum "$ENTRY")
	out=$(inst); st=$?
	[ $st -eq 0 ] && [ "$(cksum "$ENTRY")" = "$b" ] && ok "a launcher that runs another autocode is kept" || bad "a launcher that runs another autocode is kept" "status $st; $out"

	# without --yes, and no terminal to ask on: the answer is no, and the installer goes on to its end
	rm "$BIN"
	out=$(no_terminal env -i HOME="$H" TMPDIR="$work/scratch" PATH="$work/tools" sh "$script" --base-url "file://$R" 2>&1); st=$?
	case $out in *"Kept it as it is"*"Done."*) end=1 ;; *) end=0 ;; esac
	[ $st -eq 0 ] && [ $end -eq 1 ] && [ -x "$BIN" ] && [ "$(cksum "$ENTRY")" = "$b" ] && ok "no terminal to ask on: kept, and on to the end" || bad "no terminal to ask on: kept, and on to the end" "status $st; $out"

	# deleted, it is made anew with the version there already: the archive is downloaded for its icon alone
	ICON="$H/.local/share/icons/hicolor/512x512/apps/autocode.png"
	rm "$ENTRY"
	out=$(inst); st=$?
	[ $st -eq 0 ] && grep -qxF "Exec=\"$BIN\"" "$ENTRY" && grep -qx "Icon=autocode" "$ENTRY" && [ -f "$ICON" ] && ok "a launcher made on a rerun has its icon" || bad "a launcher made on a rerun has its icon" "status $st; $out; $(cat "$ENTRY")"
	rm "$ENTRY" "$ICON" && mv "$R/download" "$R/away"
	out=$(inst --version "$(says | cut -d' ' -f2)"); st=$?
	mv "$R/away" "$R/download"
	[ $st -eq 0 ] && grep -qxF "Exec=\"$BIN\"" "$ENTRY" && ok "an icon out of reach: a launcher without it" || bad "an icon out of reach: a launcher without it" "status $st; $out"
fi
fresh no-launcher
if [ "$os" = linux ]; then # a menu takes a space in TryExec for the program's end, so a path like this home's has none
	inst --prefix "$work/plain" >/dev/null
	grep -qxF "TryExec=$work/plain/bin/autocode" "$ENTRY" && plain=1 || plain=0
	rm "$ENTRY"
	inst >/dev/null
	[ $plain -eq 1 ] && grep -qxF "Exec=\"$BIN\"" "$ENTRY" && ! grep -q "^TryExec" "$ENTRY" && ok "the desktop entry hides with its program, on a plain path" || bad "the desktop entry hides with its program, on a plain path" "$plain; $(cat "$ENTRY" 2>&1)"
	rm "$ENTRY" "$BIN"
fi
out=$(inst --no-launcher --prefix="$H/own"); st=$?
[ $st -eq 0 ] && [ -x "$H/own/bin/autocode" ] && [ ! -e "$ENTRY" ] && [ ! -e "$BIN" ] && ok "--no-launcher adds none, and --prefix is where it goes" || bad "--no-launcher, --prefix" "status $st; $out"

# Systems with no build, and arguments it does not take.
mkdir -p "$work/uname"
system() { # NAME MACHINE WORDS
	printf '#!/bin/sh\ncase "$1" in -s) echo %s ;; -m) echo %s ;; esac\n' "$1" "$2" >"$work/uname/uname"
	chmod 0755 "$work/uname/uname"
	fresh "on $1 $2"
	out=$(in_cell PATH="$work/uname:$work/tools" sh "$script" --yes --base-url "file://$R" 2>&1); st=$?
	case $out in *"$3"*) said=1 ;; *) said=0 ;; esac
	[ $st -eq 2 ] && [ $said -eq 1 ] && [ ! -e "$BIN" ] && ok "$1 $2: exit 2, nothing installed" || bad "$1 $2" "status $st; $out"
}
system MINGW64_NT-10.0 x86_64 install-autocode.ps1
system FreeBSD amd64 FreeBSD
system Linux riscv64 riscv64
fresh usage
for a in "--nope" "--version"; do
	out=$(in_cell sh "$script" "$a" 2>&1); st=$?
	[ $st -eq 1 ] && [ ! -e "$BIN" ] && ok "$a: exit 1" || bad "$a: exit 1" "status $st; $out"
done

# notices.sh, on a go that lists one module: its licences, those of an embedded file's folder too; and a
# list that go could not finish is no list.
M="$work/module"
mkdir -p "$M/pkg/font" "$M/else" "$work/go" "$work/goroot"
echo "the module's" >"$M/LICENSE"
echo "the font's" >"$M/pkg/font/OFL.txt"
echo "of no part" >"$M/else/LICENSE"
echo "go's" >"$work/goroot/LICENSE"
cat >"$work/go/go" <<EOF
#!/bin/sh
case "\$*" in
"list -deps "*) printf '%s\t%s\t%s\t%s\n' "$M/pkg/." example.com/m v1.2.3 "$M" "$M/pkg/font/a.ttf" example.com/m v1.2.3 "$M"; exit "\${LIST_EXIT:-0}" ;;
"list "*) echo example.com/autocode ;;
"env GOROOT") echo "$work/goroot" ;;
"env GOVERSION") echo go0 ;;
esac
EOF
chmod 0755 "$work/go/go"
out=$(PATH="$work/go:$PATH" sh "$here/../notices.sh" -tags gui 2>&1); st=$?
case $out in *"go's"*"example.com/m v1.2.3 (LICENSE)"*"the module's"*"(pkg/font/OFL.txt)"*"the font's"*) all=1 ;; *) all=0 ;; esac
case $out in *"of no part"*) all=0 ;; esac
[ $st -eq 0 ] && [ $all -eq 1 ] && ok "notices.sh: a module's licence, and an embedded font's" || bad "notices.sh: a module's licence, and an embedded font's" "status $st; $out"
LIST_EXIT=1 PATH="$work/go:$PATH" sh "$here/../notices.sh" >/dev/null 2>&1; st=$?
[ $st -ne 0 ] && ok "notices.sh: a list cut short stops it" || bad "notices.sh: a list cut short stops it" "status $st"

# release-autocode.yml: run by hand it is a rehearsal. Only the publish job may write, it runs for a pushed
# tag alone, and nothing before it names a release.
flow="$here/../../.github/workflows/release-autocode.yml"
before=$(sed '/^  publish:$/,$d' "$flow")
publish=$(sed -n '/^  publish:$/,$p' "$flow")
case $before in *"contents: write"* | *"gh release"* | *GH_TOKEN*) held=0 ;; *"contents: read"*) held=1 ;; *) held=0 ;; esac
printf '%s\n' "$publish" | sed -n 2p | grep -qxF "    if: github.event_name == 'push' && startsWith(github.ref, 'refs/tags/autocode/v')" || held=0
[ "$(printf '%s\n' "$publish" | grep -c '^  [a-z]')" -eq 1 ] || held=0 # and no job after it
printf '%s\n' "$before" | grep -qF '"push refs/tags/autocode/v"*) VERSION="${GITHUB_REF_NAME#autocode/}" ;;' || held=0 # nor has one the tag's version
printf '%s\n' "$publish" | grep -A2 '^    concurrency:' | tr -d '\n' | grep -qF 'group: publish-${{ github.ref }}      cancel-in-progress: false' &&
	ok "one publish at a time for a tag" || bad "one publish at a time for a tag" "$publish"
[ $held -eq 1 ] && ok "no tag, no publish" || bad "no tag, no publish" "release-autocode.yml could publish without one"

# publish.sh, on a gh that keeps a release in a folder (its state in draft, latest and pre), and fails at the
# upload of the file that UPLOAD_FAILS names. What it was asked is in log.
P="$work/publish"
mkdir -p "$P/gh" "$P/dist"
for f in autocode-v0.3.0-linux-amd64.tar.gz autocode-v0.3.0-windows-amd64.zip install-autocode.sh; do
	echo "new $f" >"$P/dist/$f"
	echo sum >"$P/dist/$f.sha256"
done
cat >"$P/gh/gh" <<'EOF'
#!/bin/sh
echo "$*" >>"$STORE/log"
what="$1 $2"
case $what in "release "*) tag=$3; shift 3 ;; esac
r="$STORE/release"
case $what in
"release view")
	# as gh does, which says so when it couldn't look, too
	{ [ -d "$r" ] && [ -z "${LIST_FAILS:-}" ]; } || { echo "release not found" >&2; exit 1; }
	case $* in *isDraft*) cat "$r/draft" ;; *) ls "$r/files" ;; esac
	;;
"release create")
	[ ! -d "$r" ] || exit 1
	mkdir -p "$r/files"
	case " $* " in *" --draft "*) echo true ;; *) echo false ;; esac >"$r/draft"
	case " $* " in *" --latest=false "*) ;; *) echo "$tag" >"$STORE/latest" ;; esac
	case " $* " in *" --prerelease "*) touch "$r/pre" ;; esac
	;;
"release upload")
	over=0
	for f in "$@"; do
		case $f in --clobber) over=1; continue ;; --) continue ;; esac
		[ "$f" != "${UPLOAD_FAILS:-}" ] || exit 1
		[ "${UPLOAD_DROPS:-}" != "$f" ] || continue
		[ $over -eq 1 ] || [ ! -e "$r/files/$f" ] || exit 1
		cp "$f" "$r/files/$f"
	done
	;;
"release edit") case " $* " in *" --draft=false "*"--latest=false "*) echo false >"$r/draft" ;; *) exit 1 ;; esac ;;
"api repos/x/y/releases/latest") cat "$STORE/latest" ;;
"api --paginate") # the list of releases
	[ "$3 $4" = "repos/x/y/releases?per_page=100 --jq" ] || exit 1
	[ -z "${LIST_FAILS:-}" ] || { echo "gh: HTTP 502" >&2; exit 1; }
	[ ! -d "$r" ] || cat "$r/draft"
	;;
*) exit 1 ;;
esac
EOF
chmod 0755 "$P/gh/gh"
store() { STORE="$P/$1"; export STORE; mkdir -p "$STORE"; echo v0.3.21 >"$STORE/latest"; }
publish_sh() { PATH="$P/gh:$PATH" GH_REPO=x/y sh "$here/../publish.sh" "$@" 2>&1; }
all=$(ls "$P/dist")

store whole
out=$(publish_sh autocode/v0.3.0 "$P/dist"); st=$?
order=$(sed -nE 's/^release (create|upload|edit) .*/\1/p' "$STORE/log" | tr '\n' ' ')
[ $st -eq 0 ] && [ "$order" = "create upload edit " ] && grep -q '^release create .*--draft ' "$STORE/log" && [ "$(ls "$STORE/release/files")" = "$all" ] && [ "$(cat "$STORE/release/draft")" = false ] && [ ! -e "$STORE/release/pre" ] &&
	ok "a release is a draft until it is whole" || bad "a release is a draft until it is whole" "status $st; $order; $out"

store broken
out=$(UPLOAD_FAILS=autocode-v0.3.0-windows-amd64.zip publish_sh autocode/v0.3.0 "$P/dist"); st=$?
[ $st -ne 0 ] && [ "$(cat "$STORE/release/draft")" = true ] && ok "an upload that fails leaves a draft" || bad "an upload that fails leaves a draft" "status $st; $out"
echo "of an earlier build" >"$STORE/release/files/autocode-v0.3.0-linux-amd64.tar.gz"
out=$(publish_sh autocode/v0.3.0 "$P/dist"); st=$?
[ $st -eq 0 ] && [ "$(cat "$STORE/release/draft")" = false ] && [ "$(ls "$STORE/release/files")" = "$all" ] && [ "$(cat "$STORE/release/files/autocode-v0.3.0-linux-amd64.tar.gz")" = "new autocode-v0.3.0-linux-amd64.tar.gz" ] &&
	ok "run again, it goes on with the draft, all files of one build" || bad "run again, it goes on with the draft, all files of one build" "status $st; $out"

store dropped
out=$(UPLOAD_DROPS=install-autocode.sh publish_sh autocode/v0.3.0 "$P/dist"); st=$?
[ $st -ne 0 ] && [ "$(cat "$STORE/release/draft")" = true ] && ok "a file that isn't there though its upload said so: a draft" || bad "a file that isn't there though its upload said so: a draft" "status $st; $out"

store public
mkdir -p "$STORE/release/files" && echo false >"$STORE/release/draft"
echo "in use" >"$STORE/release/files/autocode-v0.3.0-linux-amd64.tar.gz"
out=$(publish_sh autocode/v0.3.0 "$P/dist"); st=$?
[ $st -ne 0 ] && [ "$(ls "$STORE/release/files")" = autocode-v0.3.0-linux-amd64.tar.gz ] && ! grep -qE '^release (create|upload|edit)' "$STORE/log" &&
	ok "a public release that lacks a file: an error, and nothing is added" || bad "a public release that lacks a file: an error, and nothing is added" "status $st; $out"
for f in $all; do echo "in use" >"$STORE/release/files/$f"; done
out=$(publish_sh autocode/v0.3.0 "$P/dist"); st=$?
[ $st -eq 0 ] && [ "$(sort -u "$STORE"/release/files/*)" = "in use" ] && ! grep -qE '^release (create|upload|edit)' "$STORE/log" &&
	ok "a public release that is whole: nothing is changed" || bad "a public release that is whole: nothing is changed" "status $st; $out"

store unseen
out=$(LIST_FAILS=1 publish_sh autocode/v0.3.0 "$P/dist"); st=$?
[ $st -ne 0 ] && ! grep -qE '^release (create|upload|edit)' "$STORE/log" && ok "releases that can't be listed: nothing is begun" || bad "releases that can't be listed: nothing is begun" "status $st; $out"
store twice
mkdir -p "$STORE/release/files" && printf 'true\ntrue\n' >"$STORE/release/draft"
out=$(publish_sh autocode/v0.3.0 "$P/dist"); st=$?
[ $st -ne 0 ] && ! grep -qE '^release (create|upload|edit)' "$STORE/log" && ok "two drafts of a tag: an error, and neither is changed" || bad "two drafts of a tag: an error, and neither is changed" "status $st; $out"

store candidate
out=$(publish_sh autocode/v0.3.0-rc.1 "$P/dist"); st=$?
[ $st -eq 0 ] && [ -e "$STORE/release/pre" ] && ok "a release candidate is marked a prerelease" || bad "a release candidate is marked a prerelease" "status $st; $out"
store latest
echo autocode/v0.2.0 >"$STORE/latest"
out=$(publish_sh autocode/v0.3.0 "$P/dist"); st=$?
[ $st -ne 0 ] && ok "AutoCode marked the latest release is an error" || bad "AutoCode marked the latest release is an error" "status $st; $out"
store refused
mkdir -p "$P/none" "$P/unsummed" && echo x >"$P/unsummed/a.zip"
n=0
for c in "v0.3.0 dist" "autocode/main dist" 'autocode/v0.3.0" dist' "autocode/v0.3.0 none" "autocode/v0.3.0 unsummed"; do
	publish_sh "${c% *}" "$P/${c#* }" >/dev/null || n=$((n + 1))
done
[ $n -eq 5 ] && [ ! -e "$STORE/log" ] && ok "another tag, no files, or one without a checksum: nothing is begun" || bad "another tag, no files, or one without a checksum: nothing is begun" "$n of 5 refused; $(cat "$STORE/log" 2>/dev/null)"

# The last cell: see watched. The installers' temporary folders are to be gone too.
left=$(find "$watched" "$work/scratch" -mindepth 1)
[ -z "$left" ] && ok "nothing is left in the tester's home and XDG folders, nor in the temporary one" || bad "nothing is left in the tester's home and XDG folders, nor in the temporary one" "$left"

echo "AutoCode installer cells: PASS=$pass FAIL=$fail"
exit "$fail"
