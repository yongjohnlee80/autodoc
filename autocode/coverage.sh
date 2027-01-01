#!/bin/sh
# The coverage policy for AutoCode: autocode/ is a module of its own, so no profile of the root's holds it
# and ci.yml leaves it out of that check. The limits are the same.
#
#   autocode/coverage.sh BASE_TREE BASE_COMMIT HEAD_COMMIT     in the repository's root, at HEAD_COMMIT
#
# BASE_TREE is a checkout of BASE_COMMIT; one without autocode/ has an empty profile. The report goes to
# standard output; the status is 0 when the limits are met, and only then.
set -eu
[ $# -eq 3 ] || { sed -n '2,8s/^# \{0,1\}//p' "$0" >&2; exit 2; }
base=$1
tmp=$(mktemp -d)
made=
trap 'rm -rf "$tmp"; [ -z "$made" ] || rm -f go.work go.work.sum' EXIT

# cover TREE PROFILE: what the module's tests cover of it, on that tree's AutoDoc
cover() (
	cd "$1"
	if [ ! -f autocode/go.mod ]; then
		echo 'mode: atomic' >"$2"
		exit
	fi
	[ -f go.work ] || go work init . ./autocode
	cd autocode
	go test -count=1 -timeout 20m -covermode=atomic -coverpkg=./... -coverprofile="$2" ./... >&2
)

[ -f go.work ] || made=1
cover "$base" "$tmp/base.out" || exit 2
cover . "$tmp/head.out" || exit 2
git diff --unified=0 --no-color --no-ext-diff --find-renames "$2" "$3" -- autocode >"$tmp/diff"
# the module's path is the root's with /autocode, so covercheck reads its files as the repository's
go run github.com/yongjohnlee80/golib/cmd/covercheck \
	--base-profile "$tmp/base.out" \
	--head-profile "$tmp/head.out" \
	--diff "$tmp/diff" \
	--minimum-changed 70 \
	--maximum-total-regression 1 \
	--maximum-file-regression 1 \
	--require-changed-files \
	--format markdown
