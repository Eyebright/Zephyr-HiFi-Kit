#!/bin/sh
# Zephyr HiFi Kit — workspace cleaner. Dry-run unless -y is given.
#   sh scripts/clean-workspace.sh        # list what would be removed
#   sh scripts/clean-workspace.sh -y     # actually remove
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

ASSUME_YES=0
case "${1:-}" in
  -y|--yes) ASSUME_YES=1 ;;
  "") ;;
  *) echo "usage: $0 [-y]" >&2; exit 2 ;;
esac

# Deleting these destroys source, the vendored build inputs, the marketing copy or
# the private license issuer, so they are refused even if listed as a target.
PROTECTED="third_party license-manager prototype docs internal cmd scripts packaging plugins android zat agent/internal agent/cmd .github .git"

is_protected() {
  [ "$1" = "." ] && return 0
  for p in $PROTECTED; do
    case "/$1/" in
      "/$p/"*) return 0 ;;
    esac
  done
  return 1
}

dir_size_kb() { du -sk "$1" 2>/dev/null | cut -f1; }
dir_files()   { find "$1" -type f 2>/dev/null | wc -l | tr -d ' '; }

# -printf is GNU find; BSD find yields no matches, which is the safe outcome.
TMP_DIRS=$(find . -maxdepth 1 -name '.tmp-*' -type d -printf '%P\n' 2>/dev/null | sort || true)

printf '%-28s %10s %8s  %s\n' "PATH" "SIZE(KB)" "FILES" "STATUS"
printf '%-28s %10s %8s  %s\n' "----------------------------" "--------" "-----" "------"

total_kb=0
removable=""
refused=0

for d in release bin data-smoke build build-trackrow agent/tmp $TMP_DIRS; do
  [ -e "$d" ] || continue
  kb=$(dir_size_kb "$d")
  files=$(dir_files "$d")
  if is_protected "$d"; then
    printf '%-28s %10s %8s  %s\n' "$d" "$kb" "$files" "REFUSED (protected)"
    refused=$((refused + 1))
    continue
  fi
  # A tracked file anywhere inside means git would lose history on deletion.
  if [ -n "$(git ls-files -c -- "$d" | head -1)" ]; then
    printf '%-28s %10s %8s  %s\n' "$d" "$kb" "$files" "REFUSED (tracked)"
    refused=$((refused + 1))
    continue
  fi
  total_kb=$((total_kb + kb))
  printf '%-28s %10s %8s  %s\n' "$d" "$kb" "$files" "removable"
  removable="$removable $d"
done

echo
if [ "$refused" -gt 0 ]; then
  echo "refused $refused path(s): protected or still tracked"
fi
if [ -z "${removable# }" ]; then
  echo "nothing to clean"
  exit 0
fi
if [ "$ASSUME_YES" -eq 0 ]; then
  echo "dry-run: about ${total_kb} KB reclaimable. Re-run with -y to delete."
  exit 0
fi

for d in $removable; do
  rm -rf -- "$d"
  echo "removed $d"
done
echo "freed about ${total_kb} KB"
