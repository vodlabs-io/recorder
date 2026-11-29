#!/usr/bin/env bash
# Writes the .p12 that goreleaser signs the darwin vod and vlrecd binaries
# with: the Developer ID Application identity from MACOS_SIGN_P12, its chain
# completed up to Apple Root CA, under the same password.
#
# quill, which signs them on the Linux runner, writes each signature's
# designated requirement from the chain in the .p12. It names the Developer ID
# Certification Authority by its place in that chain, so it only gets it right
# when the chain runs all the way to Apple Root CA. Handed the identity and
# the intermediate alone, it puts Apple's Developer ID marker on the anchor
# instead, a requirement no Developer ID signature satisfies: codesign reports
# "does not satisfy its designated Requirement", and macOS kills the daemon the
# desktop app downloaded as it starts (issue #140).
#
# scripts/apple-root-ca.pem is Apple Root CA, as published at
# https://www.apple.com/certificateauthority/ (SHA-256 fingerprint
# B0:B1:73:0E:CB:C7:FF:45:05:14:2C:49:F1:29:5E:6E:DA:6B:CA:ED:7E:2C:68:C5:BE:91:B5:A1:10:01:F0:24).
#
# Needs:
#   MACOS_SIGN_P12        the Developer ID Application .p12, base64-encoded,
#                         holding the identity and the intermediate it's issued by
#   MACOS_SIGN_PASSWORD   its password
# MACOS_SIGN_ROOT_CA names another root certificate, for the tests.
#
# Usage: macos-signing-chain.sh OUT.p12
set -euo pipefail

out="${1:?usage: macos-signing-chain.sh OUT.p12}"
: "${MACOS_SIGN_P12:?}" "${MACOS_SIGN_PASSWORD:?}"
root="${MACOS_SIGN_ROOT_CA:-$(dirname "$0")/apple-root-ca.pem}"

umask 077
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

printf '%s' "$MACOS_SIGN_P12" | base64 --decode > "$work/in.p12"

# read_p12 extracts from the input .p12. One exported from Keychain Access is
# RC2-encrypted, which OpenSSL 3 only reads through its legacy provider.
read_p12() {
	openssl pkcs12 -in "$work/in.p12" -passin env:MACOS_SIGN_PASSWORD "$@" 2>/dev/null ||
		openssl pkcs12 -legacy -in "$work/in.p12" -passin env:MACOS_SIGN_PASSWORD "$@"
}

read_p12 -nocerts -nodes -out "$work/key.pem"
read_p12 -clcerts -nokeys -out "$work/leaf.pem"
read_p12 -cacerts -nokeys -out "$work/cas.pem"

if [ "$(grep -c 'BEGIN CERTIFICATE' "$work/leaf.pem")" -ne 1 ]; then
	echo "macos-signing-chain: MACOS_SIGN_P12 must hold exactly one identity certificate" >&2
	exit 1
fi
if [ "$(openssl x509 -in "$work/leaf.pem" -noout -pubkey)" != "$(openssl pkey -in "$work/key.pem" -pubout)" ]; then
	echo "macos-signing-chain: the certificate in MACOS_SIGN_P12 is not for its private key" >&2
	exit 1
fi

fingerprint() { openssl x509 -in "$1" -noout -fingerprint -sha256; }

# The intermediates the .p12 carries, less any copy of the root, so a .p12
# that already holds the full chain comes out the same.
root_fp="$(fingerprint "$root")"
: > "$work/intermediates.pem"
awk -v dir="$work" '/BEGIN CERTIFICATE/ { n++ } n { print > (dir "/ca-" n ".pem") }' "$work/cas.pem"
for ca in "$work"/ca-*.pem; do
	[ -e "$ca" ] || continue
	[ "$(fingerprint "$ca")" = "$root_fp" ] || cat "$ca" >> "$work/intermediates.pem"
done

# Apple's own extensions on the identity are critical, and unknown to OpenSSL.
verify=(openssl verify -ignore_critical -purpose any -CAfile "$root")
[ -s "$work/intermediates.pem" ] && verify+=(-untrusted "$work/intermediates.pem")
if ! "${verify[@]}" "$work/leaf.pem" > /dev/null; then
	echo "macos-signing-chain: the identity in MACOS_SIGN_P12 doesn't chain to $(basename "$root") through the certificates it holds" >&2
	exit 1
fi

cat "$work/intermediates.pem" "$root" > "$work/chain.pem"
openssl pkcs12 -export -inkey "$work/key.pem" -in "$work/leaf.pem" -certfile "$work/chain.pem" \
	-passout env:MACOS_SIGN_PASSWORD -out "$out"

echo "macos-signing-chain: wrote $out, signing as" >&2
openssl x509 -in "$work/leaf.pem" -noout -subject >&2
