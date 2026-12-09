#!/bin/sh
# Install muninn from GitHub Releases: checksum-verified, cosign-verified if available.
set -eu

die() { echo "install.sh: $*" >&2; exit 1; }

# Whole body in a function so a truncated `curl | sh` never runs a partial script.
main() {
  repo=pflege-de-labs/muninn
  base=${MUNINN_BASE_URL:-https://github.com/$repo/releases/download}
  dir=${MUNINN_INSTALL_DIR:-$HOME/.local/bin}
  version=${MUNINN_VERSION:-}

  case $(uname -s) in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) die "unsupported OS: $(uname -s)" ;;
  esac
  case $(uname -m) in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) die "unsupported architecture: $(uname -m)" ;;
  esac

  if command -v sha256sum >/dev/null 2>&1; then
    sha() { sha256sum "$1" | awk '{ print $1 }'; }
  elif command -v shasum >/dev/null 2>&1; then
    sha() { shasum -a 256 "$1" | awk '{ print $1 }'; }
  else
    die "need sha256sum or shasum"
  fi

  if [ -z "$version" ]; then
    [ -z "${MUNINN_BASE_URL:-}" ] || die "MUNINN_VERSION is required with MUNINN_BASE_URL"
    url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest") ||
      die "cannot resolve latest release"
    version=${url##*/}
    case $version in v*) ;; *) die "no release found; set MUNINN_VERSION" ;; esac
  fi
  case $version in v*) ;; *) die "MUNINN_VERSION must look like v1.2.3" ;; esac

  archive=muninn_${version#v}_${os}_${arch}.tar.gz
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 1' INT TERM

  fetch() { curl -fsSL -o "$tmp/$1" "$base/$version/$1" || die "download failed: $1"; }
  fetch "$archive"
  fetch checksums.txt

  want=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
  [ -n "$want" ] || die "no checksum for $archive"
  [ "$(sha "$tmp/$archive")" = "$want" ] || die "checksum mismatch for $archive"

  if [ -n "${MUNINN_SKIP_COSIGN:-}" ] || ! command -v cosign >/dev/null 2>&1; then
    echo "signature verification skipped (cosign missing or MUNINN_SKIP_COSIGN set)"
  else
    fetch checksums.txt.sigstore.json
    cosign verify-blob --bundle "$tmp/checksums.txt.sigstore.json" \
      --certificate-identity "https://github.com/$repo/.github/workflows/release.yml@refs/tags/$version" \
      --certificate-oidc-issuer https://token.actions.githubusercontent.com \
      "$tmp/checksums.txt" ||
      die "signature verification failed (cosign 2.x may not read v3 bundles; set MUNINN_SKIP_COSIGN=1 to skip)"
  fi

  tar -xzf "$tmp/$archive" -C "$tmp" muninn
  mkdir -p "$dir"
  install -m 0755 "$tmp/muninn" "$dir/muninn"

  "$dir/muninn" --version
  case ":$PATH:" in *":$dir:"*) ;; *) echo "note: add $dir to your PATH" ;; esac
  echo "next: muninn init"
}

main "$@"
