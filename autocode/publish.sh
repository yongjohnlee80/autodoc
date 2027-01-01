#!/bin/sh
# autocode/publish.sh TAG FOLDER: makes TAG's GitHub release of the files in FOLDER. Called by
# release-autocode.yml for a pushed autocode/v* tag, with GH_TOKEN and GH_REPO set.
#
# The release is a draft until every file is there, and public in one step: from the moment the installers
# can see it they can install it, and they skip drafts. Run again after a failure it goes on with the draft.
# A release that is public keeps every file it has, since somebody may be downloading it: only what is
# missing is added.
set -eu

tag=$1
cd "$2"
case $tag in autocode/v[0-9]*) ;; *) echo "publish.sh: $tag is no AutoCode version" >&2; exit 1 ;; esac
[ -n "$(ls)" ] || { echo "publish.sh: $2 has no files" >&2; exit 1; }
for f in *; do
	case $f in *.sha256) continue ;; esac
	[ -f "$f.sha256" ] || { echo "publish.sh: $f has no checksum beside it" >&2; exit 1; }
done

is_draft=$(gh release view "$tag" --json isDraft --jq .isDraft 2>/dev/null) || is_draft=none
if [ "$is_draft" = none ]; then
	# a version with a suffix is marked for what it is; the installers leave those to who names them
	case $tag in *-*) pre=--prerelease ;; *) pre= ;; esac
	gh release create "$tag" --verify-tag --draft --latest=false $pre --title "AutoCode ${tag#autocode/}" --generate-notes
	is_draft=true
fi

there() { gh release view "$tag" --json assets --jq '.assets[] | select(.state == "uploaded") | .name'; }
missing() {
	there >"$names"
	for f in *; do grep -qxF "$f" "$names" || echo "$f"; done
}
names=$(mktemp)
trap 'rm -f "$names"' EXIT
if [ "$is_draft" = true ]; then
	gh release upload "$tag" --clobber -- * # what an earlier run left may be of another build
else
	echo "$tag is public already: its files are kept"
	for f in $(missing); do gh release upload "$tag" -- "$f"; done
fi
left=$(missing)
[ -z "$left" ] || { echo "::error::$tag lacks these files; a draft stays one: $left"; exit 1; }
[ "$is_draft" != true ] || gh release edit "$tag" --draft=false --latest=false

# AutoDoc's installers, and its own look for an update, ask GitHub for the latest release
latest=$(gh api "repos/$GH_REPO/releases/latest" --jq .tag_name)
echo "the latest release is $latest"
case $latest in
autocode/*)
	echo "::error::$latest is marked the latest release, which must be AutoDoc's"
	exit 1
	;;
esac
