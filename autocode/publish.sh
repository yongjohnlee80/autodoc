#!/bin/sh
# autocode/publish.sh TAG FOLDER: makes TAG's GitHub release of the files in FOLDER. Called by
# release-autocode.yml for a pushed autocode/v* tag, with GH_TOKEN and GH_REPO set.
#
# The release is a draft until every file is there, and public in one step: from the moment the installers
# can see it they can install it, and they skip drafts. Run again after a failure it goes on with the draft.
# A release that is public is not touched: somebody may be downloading it, and a file of this build beside
# those of an earlier one wouldn't match its checksum there. One that lacks a file was changed by hand, and
# is an error for a person to look at.
#
# It looks at the release once, so no two may run for one tag at a time: the workflow sees to that.
set -eu

tag=$1
cd "$2"
case $tag in *[!a-zA-Z0-9./+-]*) v= ;; autocode/v[0-9]*) v=${tag#autocode/} ;; *) v= ;; esac
[ -n "$v" ] || { echo "publish.sh: $tag is no AutoCode version" >&2; exit 1; }
[ -n "$(ls)" ] || { echo "publish.sh: $2 has no files" >&2; exit 1; }
for f in *; do
	case $f in *.sha256) continue ;; esac
	[ -f "$f.sha256" ] || { echo "publish.sh: $f has no checksum beside it" >&2; exit 1; }
done

# That there is no release is read from the whole list, drafts too (the token may write, so it sees them),
# and a list that can't be read stops the run: GitHub would make a second draft of the same tag. gh release
# view doesn't do: it says "release not found" for some failures as well (github.com/cli/cli/issues/15383).
is_draft=$(gh api --paginate "repos/$GH_REPO/releases?per_page=100" --jq ".[] | select(.tag_name == \"$tag\") | .draft")
case $is_draft in
true | false) ;;
"")
	# a version with a suffix is marked for what it is; the installers leave those to who names them
	case $tag in *-*) pre=--prerelease ;; *) pre= ;; esac
	gh release create "$tag" --verify-tag --draft --latest=false $pre --title "AutoCode $v" --generate-notes
	is_draft=true
	;;
*) echo "publish.sh: $tag has more than one release, or none that can be read:" $is_draft >&2; exit 1 ;;
esac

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
	echo "$tag is public already: nothing of it is changed"
fi
left=$(missing)
[ -z "$left" ] || { echo "::error::$tag lacks these files (a draft stays one, a public release is not mended here): $left"; exit 1; }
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
