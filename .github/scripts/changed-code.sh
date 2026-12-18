#!/usr/bin/env bash
# Prints two lines about the files changed between two commits:
#   code=false when every file is documentation, and code=true otherwise.
#   explorer=true when a file under explorer/ other than Markdown changed, or
#   anything under .github/, which defines the checks themselves.
# When in doubt both say true, so CI runs in full.
set -uo pipefail

base="${1:-}"
head="${2:-HEAD}"

unknown() {
  echo "code=true"
  echo "explorer=true"
  exit 0
}

if [[ -z "$base" || "$base" =~ ^0+$ ]]; then
  unknown
fi
if ! files="$(git diff --name-only "$base" "$head" 2>/dev/null)" || [[ -z "$files" ]]; then
  unknown
fi

code=false
explorer=false
while IFS= read -r file; do
  case "$file" in
    docs/* | *.md | LICENSE | NOTICE) ;;
    *) code=true ;;
  esac
  case "$file" in
    explorer/*.md) ;; # a case pattern's * also matches /
    explorer/* | .github/*) explorer=true ;;
  esac
done <<<"$files"
echo "code=$code"
echo "explorer=$explorer"
