# shellcheck shell=sh
# Pinned oasdiff download. Sourced, never executed; the caller sources
# common.sh first.

# A fixed release verified by digest keeps the validator and the comparison
# from changing under an unchanged document.
readonly OASDIFF_VERSION=1.37.0
readonly OASDIFF_SHA256_LINUX_AMD64=eac87307d31d08c36800c58a409c247f1c5db37fbb72e2544402f22a87cbca3c
readonly OASDIFF_SHA256_LINUX_ARM64=072a425ac647ecf2808721e91293fd644cee7935d2b32e650b3158539b2c7898
readonly OASDIFF_SHA256_DARWIN_ALL=eccf5b9f46e689f8adcd79b79d4fdbde26a28301b6a74a0b449ad6a49e187e45

_oasdiff_digest() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum -- "$1" | cut -d ' ' -f 1
	else
		shasum -a 256 -- "$1" | cut -d ' ' -f 1
	fi
}

# The binary reaches its final path only after the archive digest matched, so
# a failed or interrupted run leaves nothing a later run would trust.
_oasdiff_install() {
	_oi_tmp=$1
	_oi_archive="oasdiff_${OASDIFF_VERSION}_$2.tar.gz"
	_oi_want=$3
	_oi_dir=$4

	if ! curl --fail --silent --show-error --location --output "${_oi_tmp}/${_oi_archive}" \
		"https://github.com/oasdiff/oasdiff/releases/download/v${OASDIFF_VERSION}/${_oi_archive}"; then
		log "oasdiff download failed: ${_oi_archive}"
		return 1
	fi
	_oi_got=$(_oasdiff_digest "${_oi_tmp}/${_oi_archive}")
	if [ "$_oi_got" != "$_oi_want" ]; then
		log "oasdiff checksum mismatch for ${_oi_archive}: got ${_oi_got}, want ${_oi_want}"
		return 1
	fi
	if ! tar -xzf "${_oi_tmp}/${_oi_archive}" -C "$_oi_tmp" oasdiff; then
		log "oasdiff extraction failed: ${_oi_archive}"
		return 1
	fi
	mkdir -p "$_oi_dir"
	mv "${_oi_tmp}/oasdiff" "${_oi_dir}/oasdiff"
}

# Prints the absolute path of the pinned oasdiff, downloading it first when the
# cache holds none.
oasdiff_ensure() {
	_oe_dir="${XDG_CACHE_HOME:-$HOME/.cache}/sortie/oasdiff/${OASDIFF_VERSION}"
	if [ -x "${_oe_dir}/oasdiff" ]; then
		printf '%s\n' "${_oe_dir}/oasdiff"
		return 0
	fi
	require_tools curl tar cut || return 1

	_oe_host="$(uname -s) $(uname -m)"
	case "$_oe_host" in
	'Linux x86_64')
		_oe_asset=linux_amd64
		_oe_want=$OASDIFF_SHA256_LINUX_AMD64
		;;
	'Linux aarch64' | 'Linux arm64')
		_oe_asset=linux_arm64
		_oe_want=$OASDIFF_SHA256_LINUX_ARM64
		;;
	Darwin\ *)
		_oe_asset=darwin_all
		_oe_want=$OASDIFF_SHA256_DARWIN_ALL
		;;
	*)
		log "no oasdiff asset is pinned for ${_oe_host}"
		return 1
		;;
	esac

	mkdir -p "$(dirname -- "$_oe_dir")"
	_oe_tmp=$(mktemp -d "${_oe_dir}.XXXXXX") || return 1
	_oe_status=0
	_oasdiff_install "$_oe_tmp" "$_oe_asset" "$_oe_want" "$_oe_dir" || _oe_status=1
	rm -rf "$_oe_tmp"
	if [ "$_oe_status" -ne 0 ]; then
		return 1
	fi
	printf '%s\n' "${_oe_dir}/oasdiff"
}
