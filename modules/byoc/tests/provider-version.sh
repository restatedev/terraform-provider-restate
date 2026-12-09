#!/usr/bin/env bash
# Prints the version of restatedev/restate that the modules and examples in this repository require.
# It fails when two files name different versions, when one names none, or when the version is not the
# newest one in CHANGELOG.md, so that a release cannot leave a module asking for the previous one.
#
# Test harnesses and the examples of a module are left out: they inherit the version from the module they call.
#
# Terraform and OpenTofu select a prerelease only when a constraint names it exactly, so every
# requirement here is an exact version.
set -euo pipefail

root=$(cd "$(dirname "$0")/../../.." && pwd)
cd "$root"

versions=""
while IFS= read -r file; do
  found=$(awk '
    /source[[:space:]]*=[[:space:]]*"restatedev\/restate"/ { inblock = 1; seen = 0 }
    inblock && match($0, /version[[:space:]]*=[[:space:]]*"[^"]*"/) {
      v = substr($0, RSTART, RLENGTH); sub(/^[^"]*"/, "", v); sub(/"$/, "", v); print v; seen = 1
    }
    inblock && /\}/ { if (!seen) print "MISSING"; inblock = 0 }
  ' "$file")
  for v in $found; do
    if [ "$v" = MISSING ]; then
      echo "$file requires restatedev/restate without a version" >&2
      exit 1
    fi
    versions="$versions$v"$'\n'
  done
done < <(grep -rl 'source[[:space:]]*=[[:space:]]*"restatedev/restate"' modules examples templates --include='*.tf' --include='*.md' | grep -v -e /tests/ -e '^modules/.*/examples/')

unique=$(printf '%s' "$versions" | sort -u)
if [ "$(printf '%s\n' "$unique" | grep -c .)" -ne 1 ]; then
  echo "restatedev/restate is required at more than one version, or at none:" >&2
  printf '%s\n' "$unique" >&2
  exit 1
fi

latest=$(sed -n 's/^## \([0-9][^ ]*\).*/\1/p' CHANGELOG.md | head -1)
if [ "$unique" != "$latest" ]; then
  echo "modules require restatedev/restate $unique, but CHANGELOG.md's newest release is $latest" >&2
  exit 1
fi

echo "$unique"
