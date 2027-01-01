#!/bin/sh
# autocode/icon/make-icon.sh [png|windows]: makes from autocode.svg, the one drawing, what each system wants.
# Run it when the drawing changes, and commit what it makes:
#
#   png      autocode.png, 512 pixels: the release puts it into the archives, and install-autocode.sh beside
#            the desktop entry (needs rsvg-convert, of librsvg)
#   windows  ../cmd/autocode/rsrc_windows_amd64.syso: go build links it into autocode.exe, whose window,
#            taskbar button and shortcut show it (needs rsvg-convert or the sizes it made, and go)
#
# With no argument, both. The sizes for Windows are kept in sizes/, which git ignores.
set -eu
cd "$(dirname "$0")"
what=${1:-both}

if command -v rsvg-convert >/dev/null 2>&1; then
	mkdir -p sizes
	for s in 16 20 24 32 40 48 64 256; do rsvg-convert -w "$s" -h "$s" autocode.svg -o "sizes/$s.png"; done
	[ "$what" = windows ] || rsvg-convert -w 512 -h 512 autocode.svg -o autocode.png
fi
[ -f sizes/256.png ] && [ -f autocode.png ] || { echo "make-icon.sh: rsvg-convert is needed (librsvg)" >&2; exit 1; }
[ "$what" != png ] || exit 0

# number 1: where Gio looks for a window's icon, and the first one, which Explorer shows
cat >sizes/winres.json <<JSON
{"RT_GROUP_ICON": {"#1": {"0000": ["16.png", "20.png", "24.png", "32.png", "40.png", "48.png", "64.png", "256.png"]}}}
JSON
go run github.com/tc-hib/go-winres@v0.3.3 make --in sizes/winres.json --arch amd64 --out ../cmd/autocode/rsrc
