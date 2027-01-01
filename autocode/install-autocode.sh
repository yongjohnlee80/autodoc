#!/bin/sh
# install-autocode.sh: installs AutoCode for this user, with no sudo (docs/decisions/autocode.md#installing-it).
#
#   curl -fsSL https://raw.githubusercontent.com/yongjohnlee80/autodoc/main/autocode/install-autocode.sh | sh
#   sh install-autocode.sh [--version vX.Y.Z] [--yes] [--no-launcher] [--prefix DIR] [--base-url URL]
#
# It finds AutoCode's newest release (or the one --version names), downloads the build for this system,
# checks it against the release's sha256, and installs it as PREFIX/bin/autocode (PREFIX defaults to
# ~/.local), with a desktop entry on Linux. Run again, it updates. AutoCode runs on AutoDoc, which has an
# installer of its own: when AutoDoc is missing this one offers to run it, and when it is too old says what
# to run. It changes nothing of an AutoDoc that is there.
#
# AutoCode's releases are in AutoDoc's repository, under autocode/v* tags. GitHub's "latest" release there
# is always AutoDoc's, so the newest AutoCode is looked up in the list of releases.
#
# Exit codes: 0 installed or current; 1 usage; 2 no build for this system; 4 a download, a checksum or the
# install failed (what was installed before is untouched).
set -eu

AUTODOC_LEAST=v0.3.20 # cmd/autocode's needsAutodoc; install-test/run.sh holds the two together
REPO=yongjohnlee80/autodoc
RELEASES=https://github.com/$REPO/releases
base=${AUTOCODE_RELEASES:-$RELEASES}
version=""
assume_yes=0
launcher=1
prefix="$HOME/.local"

say() { printf '%s\n' "$*"; }
warn() { printf 'install-autocode: %s\n' "$*" >&2; }
die() {
	code=$1
	shift
	warn "$*"
	exit "$code"
}

usage() {
	cat <<'EOF'
install-autocode.sh: install or update AutoCode for this user (no sudo)

  --version vX.Y.Z   install that release (default: the newest)
  --yes              ask nothing: a launcher that runs another autocode is kept, and a missing
                     AutoDoc is named, not installed
  --no-launcher      don't add a desktop entry
  --prefix DIR       install under DIR (default ~/.local): DIR/bin/autocode
  --base-url URL     where the releases are (default the GitHub releases)
EOF
}

# ask prints a question and answers yes only for y or yes; with --yes, or no terminal, the answer is no.
ask() {
	[ "$assume_yes" -eq 0 ] || return 1
	(: </dev/tty) 2>/dev/null || return 1 # in a subshell: dash ends the shell that fails to open it
	printf '%s [y/N] ' "$1" >/dev/tty
	read -r answer </dev/tty || return 1
	case $answer in y | Y | yes | YES | Yes) return 0 ;; esac
	return 1
}

have() { command -v "$1" >/dev/null 2>&1; }

# fetch URL FILE downloads URL into FILE (a file:// URL works too, as the tests use).
fetch() { curl -fsSL --retry 2 -o "$2" "$1"; }

# versions FILE prints the X.Y.Z of each autocode/v* release in FILE, a list as GitHub's API gives it, but
# for a draft, one marked a prerelease, and one whose version has a suffix (v1.0.0-rc.1): those are for who
# names them. Its last line is "of N", the number of releases in the list. It fails on what is no list, or
# not the whole of one, or is no JSON: a page like that says nothing of which version is the newest.
#
# It reads the JSON as one line, where a line ends says nothing, and by its quotes: with the escaped ones
# gone, every second piece is a string, and what is between them has the braces. A release is an object in the outer array (depth 2), and is judged
# when it ends, in whatever order its fields are.
#
# The same pieces show whether it is JSON: with each string a lone quote and each other value a 0, every
# innermost object or array that is well formed becomes a 0 in its turn, and a single 0 is left.
versions() {
	tr '\t\r\n' '   ' <"$1" | awk '
		{
			gsub(/\\\\/, ""); gsub(/\\"/, "")
			n = split($0, piece, "\"")
			for (i = 1; i <= n; i++) {
				if (i % 2 == 0) {
					shape = shape "\""
					if (depth == 2 && value) { field[key] = piece[i]; value = 0 } else if (depth == 2) key = piece[i]
					continue
				}
				s = piece[i]
				shape = shape s
				if (i == 1) list = (s ~ /^ *\[/)
				if (depth == 2 && s ~ /^ *:/) {
					sub(/^ *: */, "", s)
					if (match(s, /^[a-z]+/)) field[key] = substr(s, 1, RLENGTH)
					value = (s == "")
				}
				for (k = 1; k <= length(s); k++) {
					c = substr(s, k, 1)
					if (c == "{" || c == "[") {
						depth++
						if (depth == 2) { split("", field); value = 0 }
					} else if (c == "}" || c == "]") {
						if (depth == 2) {
							count++
							if (field["draft"] == "false" && field["prerelease"] == "false" && field["tag_name"] ~ /^autocode\/v[0-9]+\.[0-9]+\.[0-9]+$/) print substr(field["tag_name"], 11)
						}
						depth--
					}
				}
			}
			if (n % 2 == 0) list = 0 # a string without its end
		}
		END {
			gsub(/-?(0|[1-9][0-9]*)([.][0-9]+)?([eE][-+]?[0-9]+)?|true|false|null/, "0", shape)
			gsub(/ /, "", shape)
			while (gsub(/[{](":["0](,":["0])*)?[}]|[[](["0](,["0])*)?[]]/, "0", shape)) { }
			if (!list || shape != "0") exit 1
			print "of " (count + 0)
		}'
}

# newest prints AutoCode's newest version, the highest in the whole list of releases, "" for none. The list
# comes a hundred at a time: from GitHub, or from a base URL that isn't GitHub's (a mirror, or the tests'
# fake release) as releases.json, releases-2.json and so on.
newest() {
	page=1
	: >"$tmp/versions"
	while :; do
		case $base in
		https://github.com/*) url="https://api.github.com/repos/${base#https://github.com/}?per_page=100&page=$page" ;;
		*) if [ "$page" -eq 1 ]; then url="$base/releases.json"; else url="$base/releases-$page.json"; fi ;;
		esac
		fetch "$url" "$tmp/releases" || return 1
		versions "$tmp/releases" >"$tmp/page" || return 1
		grep -v '^of ' "$tmp/page" >>"$tmp/versions" || true
		[ "$(sed -n 's/^of //p' "$tmp/page")" -ge 100 ] || break
		page=$((page + 1))
	done
	sort -t . -k 1,1n -k 2,2n -k 3,3n "$tmp/versions" | tail -n 1 | sed 's/^/v/'
}

# verified ASSET downloads the release's ASSET and ASSET.sha256 into $tmp and checks one against the
# other: 1 when a download fails, 2 when they don't match. Nothing outside $tmp is touched either way.
verified() {
	fetch "$base/download/autocode/$version/$1" "$tmp/$1" 2>/dev/null || return 1
	fetch "$base/download/autocode/$version/$1.sha256" "$tmp/$1.sha256" 2>/dev/null || return 1
	want=$(cut -d' ' -f1 <"$tmp/$1.sha256")
	got=$(sha256 "$tmp/$1")
	if [ -z "$want" ] || [ "$want" != "$got" ]; then
		warn "$1: its checksum doesn't match the release's ($got, want ${want:-none})"
		return 2
	fi
}

# unpacked downloads the version's archive, checked, and unpacks it into $tmp/unpack.
unpacked() {
	name="autocode-$version-$os-$arch"
	verified "$name.tar.gz" || die 4 "$name.tar.gz didn't download, or didn't match its checksum: nothing was installed"
	mkdir -p "$tmp/unpack"
	tar -xzf "$tmp/$name.tar.gz" -C "$tmp/unpack" || die 4 "couldn't unpack $name.tar.gz: nothing was installed"
}

# version_of BIN prints the vX.Y.Z that BIN's --version names, "" when it names none.
version_of() {
	"$1" --version 2>/dev/null | sed -n 's/.*\(v[0-9][0-9]*\.[0-9][0-9.]*[^[:space:]]*\).*/\1/p' | head -n 1 || true
}

# older A B reports whether version A is before B, by their three numbers.
older() {
	[ "${1%%-*}" != "${2%%-*}" ] && [ "$(printf '%s\n%s\n' "${1%%-*}" "${2%%-*}" | sed 's/^v//' | sort -t . -k 1,1n -k 2,2n -k 3,3n | head -n 1)" = "$(printf '%s' "${1%%-*}" | sed 's/^v//')" ]
}

# desktop_entry adds ~/.local/share/applications/autocode.desktop. One that runs this binary is kept as it
# is; one that runs another is replaced only when the user says so.
desktop_entry() {
	apps="${XDG_DATA_HOME:-$HOME/.local/share}/applications"
	entry="$apps/autocode.desktop"
	if [ -f "$entry" ]; then
		exec_line=$(sed -n 's/^Exec=//p' "$entry" | head -n 1)
		[ "$exec_line" != "\"$bin\"" ] || return 0
		say "A launcher exists already, $entry, running: $exec_line"
		ask "Replace it with one that runs $bin?" || {
			say "Kept it as it is. For a new one, delete that file and run this installer again."
			return 0
		}
	fi
	icons="${XDG_DATA_HOME:-$HOME/.local/share}/icons/hicolor/512x512/apps"
	# with the version there already nothing was downloaded; a launcher can do without its icon
	[ -f "$icons/autocode.png" ] || [ -d "$tmp/unpack" ] || (unpacked) 2>/dev/null || true
	if [ -f "$tmp/unpack/autocode.png" ]; then
		mkdir -p "$icons"
		cp "$tmp/unpack/autocode.png" "$icons/autocode.png"
	fi
	icon=autocode
	[ -f "$icons/autocode.png" ] || icon=applications-development # a release without its icon
	mkdir -p "$apps"
	cat >"$apps/.autocode.desktop.new.$$" <<EOF
[Desktop Entry]
Type=Application
Name=AutoCode
GenericName=Code editor
Comment=Work on a project's files, with its notes beside them
Exec="$bin"
Icon=$icon
Terminal=false
StartupWMClass=autocode
Categories=Development;TextEditor;
Keywords=code;project;notes;editor;
EOF
	# TryExec has the desktop leave it out of the menu once the program is gone. Some menus (Xfce's) read a
	# space in it as the program's end, and would never show the entry.
	case $bin in *[!a-zA-Z0-9/._+-]*) ;; *) printf 'TryExec=%s\n' "$bin" >>"$apps/.autocode.desktop.new.$$" ;; esac
	mv -f "$apps/.autocode.desktop.new.$$" "$entry"
	if have update-desktop-database; then update-desktop-database "$apps" >/dev/null 2>&1 || true; fi
	say "Added the launcher $entry."
}

# install_autodoc runs AutoDoc's own installer, its newest release's, from where this one's releases are, and
# reports whether AutoDoc is there after it. Its stdin is no part of this script, which a shell may still be
# reading from its own.
install_autodoc() {
	if ! fetch "$base/latest/download/install-autodoc.sh" "$tmp/install-autodoc.sh"; then
		warn "AutoDoc's installer didn't download"
		return 1
	fi
	say ""
	sh "$tmp/install-autodoc.sh" --base-url "$base" </dev/null || warn "AutoDoc's installer ended with an error"
	[ -x "$HOME/.local/bin/autodoc" ]
}

# check_autodoc looks for the AutoDoc that AutoCode would run on, where autocode does: on the PATH, in
# AutoDoc's install record, and where its installer puts it. It offers to install one that is missing. Of one
# that is too old it says what to do and changes nothing: it is the user's, installed in a way of theirs.
check_autodoc() {
	get="curl -fsSL $RELEASES/latest/download/install-autodoc.sh | sh"
	if [ -n "${AUTOCODE_AUTODOC:-}" ]; then
		autodoc=$(command -v "$AUTOCODE_AUTODOC" 2>/dev/null || true)
		if [ -z "$autodoc" ] || [ ! -x "$autodoc" ]; then # autocode looks nowhere else then
			say ""
			say "\$AUTOCODE_AUTODOC names an AutoDoc that can't be run, $AUTOCODE_AUTODOC: correct it, or unset it. AutoCode won't start before."
			return 0
		fi
	else
		autodoc=$(command -v autodoc 2>/dev/null || true)
	fi
	recorded=$(sed -n 's/^bin[[:space:]]*=[[:space:]]*"\(.*\)"[[:space:]]*$/\1/p' "${XDG_STATE_HOME:-$HOME/.local/state}/autodoc/install.toml" 2>/dev/null | head -n 1)
	for f in "$recorded" "$HOME/.local/bin/autodoc"; do
		if [ -z "$autodoc" ] && [ -n "$f" ] && [ -x "$f" ]; then autodoc=$f; fi
	done
	if [ -z "$autodoc" ]; then
		say ""
		say "AutoCode runs on AutoDoc, and AutoDoc isn't installed."
		if ask "Install AutoDoc now, with its own installer?"; then
			if install_autodoc; then
				autodoc="$HOME/.local/bin/autodoc"
			else
				say ""
				say "AutoDoc isn't installed yet, and AutoCode won't start before."
			fi
		fi
	fi
	if [ -z "$autodoc" ]; then
		say "Install it ($AUTODOC_LEAST or newer) with:"
		say "  $get"
		return 0
	fi
	has=$(version_of "$autodoc")
	if [ -n "$has" ] && older "$has" "$AUTODOC_LEAST"; then
		say ""
		say "AutoCode needs AutoDoc $AUTODOC_LEAST or newer, and $autodoc is $has. Update it as you installed it; with its installer:"
		say "  $get"
	fi
}

while [ $# -gt 0 ]; do
	case $1 in
	--version | --prefix | --base-url)
		[ $# -ge 2 ] || die 1 "$1 needs a value"
		option=$1
		value=$2
		shift 2
		;;
	--version=* | --prefix=* | --base-url=*)
		option=${1%%=*}
		value=${1#*=}
		shift
		;;
	--yes | -y)
		assume_yes=1
		shift
		continue
		;;
	--no-launcher)
		launcher=0
		shift
		continue
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		usage >&2
		die 1 "unknown option: $1"
		;;
	esac
	case $option in
	--version) version=$value ;;
	--prefix) prefix=$value ;;
	--base-url) base=$value ;;
	esac
done
base=${base%/}
case $prefix in /*) ;; *) prefix="$PWD/$prefix" ;; esac # the launcher names it from anywhere
bindir="$prefix/bin"
bin="$bindir/autocode"

case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
MINGW* | MSYS* | CYGWIN* | Windows_NT)
	die 2 "On Windows, install AutoCode with install-autocode.ps1 instead, in PowerShell: irm https://raw.githubusercontent.com/$REPO/main/autocode/install-autocode.ps1 | iex (under WSL, this script works as on Linux)."
	;;
*) die 2 "AutoCode has no build for $(uname -s)." ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) die 2 "AutoCode has no build for $os/$(uname -m)." ;;
esac

have curl || die 4 "curl is needed to download AutoCode"
have tar || die 4 "tar is needed to unpack AutoCode"
have awk || die 4 "awk is needed to read the list of releases"
if have sha256sum; then
	sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif have shasum; then
	sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
	die 4 "sha256sum or shasum is needed to check the download"
fi

tmp=$(mktemp -d 2>/dev/null || mktemp -d -t autocode-install)
staged="$bindir/.autocode.new.$$"
trap 'rm -rf "$tmp" "$staged"' EXIT
trap 'exit 4' HUP INT TERM

if [ -z "$version" ]; then
	version=$(newest) || die 4 "couldn't read the list of releases at $base: try again later, or name one with --version"
	[ -n "$version" ] || die 4 "there is no AutoCode release at $base yet"
fi
version=${version#autocode/}
case $version in v*) ;; *) version="v$version" ;; esac

installed=""
[ ! -x "$bin" ] || installed=$(version_of "$bin")

if [ "$installed" = "$version" ]; then
	say "AutoCode $version is installed already ($bin)."
else
	unpacked
	new="$tmp/unpack/$name"
	[ -f "$new" ] || die 4 "$name.tar.gz holds no $name: nothing was installed"
	chmod 0755 "$new"
	got=$(version_of "$new")
	[ "$got" = "$version" ] || die 4 "the downloaded AutoCode says \"${got:-no version}\", not $version: nothing was installed"
	# One rename swaps the binary: an AutoCode that runs keeps the file it started from, and an
	# interrupted install leaves the old one whole.
	if ! { mkdir -p "$bindir" && cp "$new" "$staged" && chmod 0755 "$staged" && mv -f "$staged" "$bin"; }; then
		die 4 "couldn't install $bin"
	fi
	say "Installed AutoCode $version as $bin."
	[ -z "$installed" ] || say "An AutoCode that runs is still $installed: start it again to use $version."
fi

if [ "$launcher" -eq 1 ] && [ "$os" = linux ]; then desktop_entry; fi

case ":$PATH:" in
*":$bindir:"*) ;;
*)
	say ""
	say "$bindir isn't on your PATH. To run autocode from a terminal, add this line to your shell's rc file:"
	say "  export PATH=\"$bindir:\$PATH\""
	;;
esac
check_autodoc
say ""
say "Done. To update AutoCode, run this installer again."
