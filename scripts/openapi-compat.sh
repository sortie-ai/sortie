#!/bin/sh
# Compare docs/openapi.json with its copy at the latest release tag and fail on
# an incompatible difference or a stale acknowledgement line.
# Usage: openapi-compat.sh

set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
# shellcheck source=scripts/lib/common.sh
. "${SCRIPT_DIR}/lib/common.sh"
# shellcheck source=scripts/lib/oasdiff.sh
. "${SCRIPT_DIR}/lib/oasdiff.sh"

readonly ACK_FILE=accepted-breaking-changes.txt

cd "$(git rev-parse --show-toplevel)"

TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/sortie-openapi-compat.XXXXXX")
trap 'rm -rf "$TMP_DIR"' EXIT
trap 'exit 1' HUP INT TERM

tag=$(git tag --list 'v*' --sort=-version:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -n 1 || true)
if [ -z "$tag" ]; then
	log "this clone holds no release tag; git fetch --tags fetches them"
	exit 1
fi
if ! git cat-file -e "${tag}:docs/openapi.json" 2>/dev/null; then
	log "${tag} holds no docs/openapi.json; nothing to compare"
	exit 0
fi
log "comparing docs/openapi.json with its copy at ${tag}"

OASDIFF=$(oasdiff_ensure) || exit 1

# Prints the findings to the file $1 and returns oasdiff's status; any status
# other than 0 or 1 ends the script.
compare() {
	_c_out=$1
	shift
	_c_status=0
	# oasdiff's default levels disagree with the compatibility promise for the
	# checks the severity file lists, so the file realigns them.
	"$OASDIFF" breaking "${tag}:docs/openapi.json" docs/openapi.json \
		--fail-on ERR \
		--format singleline \
		--color never \
		--filter-extension x-stability-level \
		--severity-levels oasdiff-levels.txt \
		"$@" >"$_c_out" </dev/null || _c_status=$?
	case "$_c_status" in
	0 | 1) return "$_c_status" ;;
	esac
	log "oasdiff exited with status ${_c_status}"
	exit "$_c_status"
}

status=0
compare "${TMP_DIR}/findings" --err-ignore "$ACK_FILE" || status=$?
cat "${TMP_DIR}/findings"

compare "${TMP_DIR}/baseline" || true
sort "${TMP_DIR}/baseline" >"${TMP_DIR}/baseline.sorted"

n=0
while IFS= read -r line || [ -n "$line" ]; do
	n=$((n + 1))
	if [ "$n" -eq 1 ]; then
		continue
	fi
	printf '%s\n' "$line" >"${TMP_DIR}/line"
	compare "${TMP_DIR}/with-line" --err-ignore "${TMP_DIR}/line" || true
	sort "${TMP_DIR}/with-line" >"${TMP_DIR}/with-line.sorted"
	if cmp -s "${TMP_DIR}/baseline.sorted" "${TMP_DIR}/with-line.sorted"; then
		log "${ACK_FILE} line ${n} is stale: ${line}"
		log "it matches no difference from ${tag} because a release has already shipped the difference it names; delete the line"
		if [ "$status" -eq 0 ]; then
			status=1
		fi
	fi
done <"$ACK_FILE"

exit "$status"
