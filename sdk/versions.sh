#!/usr/bin/env bash
# Fails unless every SDK declares the version in the VERSION file of the
# repository root (ADR-037: the SDKs are versioned with the product).
# The Go SDK has no declaration: a Go module is versioned by its tags.
# Usage: versions.sh [repository root]   (default: the one this file is in)
set -eu
root="${1:-$(cd "$(dirname "$0")/.." && pwd)}"
want="$(tr -d '[:space:]' < "$root/VERSION")"
[ -n "$want" ] || { echo "versions: VERSION is empty" >&2; exit 1; }
bad=0
check() { # file, declared
  if [ "$2" != "$want" ]; then
    echo "versions: $1 declares ${2:-nothing}; VERSION says $want" >&2
    bad=1
  fi
}
check sdk/typescript/package.json "$(sed -n 's/^  "version": "\(.*\)",$/\1/p' "$root/sdk/typescript/package.json" | head -1)"
check sdk/python/pyproject.toml "$(sed -n 's/^version = "\(.*\)"$/\1/p' "$root/sdk/python/pyproject.toml" | head -1)"
check sdk/python/policy_manager/__init__.py "$(sed -n 's/^__version__ = "\(.*\)"$/\1/p' "$root/sdk/python/policy_manager/__init__.py" | head -1)"
# The project's own version: a line of two spaces, which no dependency has.
check sdk/java/pom.xml "$(sed -n 's/^  <version>\(.*\)<\/version>$/\1/p' "$root/sdk/java/pom.xml" | head -1)"
[ "$bad" = 0 ] || exit 1
echo "sdk versions: all equal $want"
