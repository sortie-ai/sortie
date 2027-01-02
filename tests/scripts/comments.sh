#!/bin/sh

set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT_DIR=$(CDPATH='' cd -- "${SCRIPT_DIR}/../.." && pwd)
SCRIPT="${REPO_ROOT_DIR}/scripts/comments.sh"

tmp=$(mktemp -d "${TMPDIR:-/tmp}/sortie-comments-test.XXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

failed=0

fail() {
	printf '%s\n' "$1" >&2
	failed=1
}

rejects() {
	printf '%s\n' "$2" >"$tmp/$1"
	if out=$("$SCRIPT" "$tmp/$1" 2>/dev/null); then
		fail "accepted: $2"
		return
	fi
	case "$out" in
	*"[$3]"*) ;;
	*) fail "rejected for another reason: $2: $out" ;;
	esac
}

accepts() {
	printf '%s\n' "$2" >"$tmp/$1"
	out=$("$SCRIPT" "$tmp/$1" 2>/dev/null) || fail "rejected: $2: $out"
}

doc="internal doc/ADR reference"

for dir in architecture decisions configuration orchestration reactions trackers \
	agents observability server storage contributing; do
	rejects a.go "// The rule is in docs/${dir}/page.md." "$doc"
	rejects a_test.go "var s = \"see docs/${dir}/page.md\"" "spec reference outside a comment"
done

rejects a.go "// See docs/overview.md." "$doc"
rejects a.go "// See docs/domain-model.md." "$doc"
rejects a.go "// See /docs/overview.md." "$doc"
rejects a.sh "# See ../docs/README.md." "$doc"
rejects a.sql "-- See docs/storage." "$doc"
rejects a.ts "// https://github.com/sortie-ai/sortie/blob/main/docs/reactions/watch.md" "$doc"
rejects a.go "// docs/gitea-adapter-notes.md records the lab result." "$doc"

accepts a.go "// https://example.com/docs/agents/overview.md describes the field."
accepts a.go "// The docs/server-side split is not ours."
accepts a.sh "# Compare docs/openapi.json with the released copy."
accepts a_test.go 'var path = "docs/sample-notes.md"'

[ "$failed" -eq 0 ] || exit 1
printf 'comments: all cases passed\n'
