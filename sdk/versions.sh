#!/usr/bin/env bash
# Fails unless every SDK declares the version in the VERSION file of the
# repository root (ADR-037: the SDKs are versioned with the product).
# The Go SDK has no declaration: a Go module is versioned by its tags.
# It also checks what a publish needs of the npm and Python packages.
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
check sdk/python/dastur/__init__.py "$(sed -n 's/^__version__ = "\(.*\)"$/\1/p' "$root/sdk/python/dastur/__init__.py" | head -1)"
# The project's own version: a line of two spaces, which no dependency has.
check sdk/java/pom.xml "$(sed -n 's/^  <version>\(.*\)<\/version>$/\1/p' "$root/sdk/java/pom.xml" | head -1)"
# npm refuses a publish with provenance when the package does not name the
# repository it is built in, letter for letter.
repo="$(sed -n 's/^module //p' "$root/go.mod" | tr -d '\r')"
grep -q "\"url\": \"git+https://$repo.git\"" "$root/sdk/typescript/package.json" || {
  echo "versions: sdk/typescript/package.json does not name the repository https://$repo" >&2
  bad=1
}
# The MIT license asks for its text in every copy, so each package has it.
for sdk in typescript python; do
  cmp -s "$root/LICENSE" "$root/sdk/$sdk/LICENSE" || {
    echo "versions: sdk/$sdk/LICENSE is not the LICENSE of the repository" >&2
    bad=1
  }
done
[ "$bad" = 0 ] || exit 1
echo "sdk versions: all equal $want"
