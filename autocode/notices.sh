#!/bin/sh
# autocode/notices.sh [go build flags]: the licences of everything that the autocode of this GOOS, GOARCH,
# CGO_ENABLED and these flags is built from, on standard output. The release puts it into each archive
# (.github/workflows/release-autocode.yml), beside AutoCode's own LICENSE and NOTICE.
#
# For each package that goes into the program, and each folder that it embeds files of: the licence, copying
# and notice files there and in the folders above, up to its module's root, so code that a module took from
# elsewhere is named too. A module without any stops it, and so does a list that go can't make whole. What a
# module has in folders that no part of the program comes from is not looked at. Run in autocode/.
set -eu

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tab=$(printf '\t')

# a file in a folder of a module, the module, its version (- for none: read takes two tabs for one), and its
# folder: for every package that isn't the standard library's, and every file it embeds. Written to a file,
# so that go's failure stops this, as in a pipe it would not
go list -deps "$@" -f '{{with .Module}}{{$m := .}}{{$.Dir}}/.{{"\t"}}{{$m.Path}}{{"\t"}}{{or $m.Version "-"}}{{"\t"}}{{$m.Dir}}{{range $.EmbedFiles}}
{{$.Dir}}/{{.}}{{"\t"}}{{$m.Path}}{{"\t"}}{{or $m.Version "-"}}{{"\t"}}{{$m.Dir}}{{end}}{{end}}' ./cmd/autocode >"$tmp/list"
sed -n "s/^\([^$tab]*\)\/[^/$tab]*$tab\(.*\)\$/\2$tab\1/p" "$tmp/list" | LC_ALL=C sort -u >"$tmp/packages"
[ -s "$tmp/packages" ] || { echo "notices.sh: go list named no package" >&2; exit 1; }

# files of each module, once each
: >"$tmp/files"
while IFS=$tab read -r mod ver root dir; do
	while :; do
		for f in "$dir"/LICEN[CS]E* "$dir"/COPYING* "$dir"/NOTICE* "$dir"/PATENTS* "$dir"/OFL*; do
			case $f in *.go) continue ;; esac
			[ ! -f "$f" ] || printf '%s\t%s\t%s\t%s\n' "$mod" "$ver" "${f#"$root"/}" "$f" >>"$tmp/files"
		done
		case $dir in "$root" | / | .) break ;; esac
		dir=$(dirname "$dir")
	done
done <"$tmp/packages"
LC_ALL=C sort -u "$tmp/files" >"$tmp/sorted"

# AutoCode's own module has its licence at the repository's root, in the archive as LICENSE
own=$(go list -f '{{.Module.Path}}' ./cmd/autocode)
missing=$(cut -f1 "$tmp/packages" | LC_ALL=C sort -u | while read -r mod; do
	[ "$mod" = "$own" ] || cut -f1 "$tmp/sorted" | grep -qxF "$mod" || echo "$mod"
done)
[ -z "$missing" ] || { echo "notices.sh: no licence found in: $missing" >&2; exit 1; }

line='================================================================================'
echo "AutoCode is built with the software named here. Each part keeps its own licence, which follows its name."
printf '\n%s\nThe Go standard library and runtime, %s\n%s\n\n' "$line" "$(go env GOVERSION)" "$line"
cat "$(go env GOROOT)/LICENSE"
while IFS=$tab read -r mod ver name file; do
	[ "$ver" = - ] || mod="$mod $ver"
	printf '\n%s\n%s (%s)\n%s\n\n' "$line" "$mod" "$name" "$line"
	cat "$file"
done <"$tmp/sorted"
