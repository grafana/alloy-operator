#!/usr/bin/env bash
# Apply or check the minimum Go module versions in operator/go-overrides.txt.
#
#   go-overrides.sh apply <overrides-file> <go.mod>   run in the module root
#       Raises each listed module to its pinned version, only when the go.mod has
#       a lower one (or does not list it), then runs `go mod tidy`.
#   go-overrides.sh check <overrides-file> <go.mod>
#       Exit 1 if any pin is already met by the go.mod (stale, delete it).
set -euo pipefail

mode="${1:?mode: apply|check}"
overrides="${2:?overrides file}"
gomod="${3:?go.mod}"

# "module version" for every requirement in the go.mod's require directives.
current_versions() {
  awk '
    /^require \(/ { inreq = 1; next }
    inreq && /^\)/ { inreq = 0; next }
    inreq { print $1, $2; next }
    /^require / { print $2, $3 }
  ' "${gomod}"
}

# True when version $1 >= version $2.
version_ge() {
  [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -n 1)" = "$1" ]
}

versions="$(current_versions)"
apply=()
stale=()

while read -r pin; do
  module="${pin%@*}"
  want="${pin#*@}"
  have="$(awk -v m="${module}" '$1 == m { print $2 }' <<<"${versions}")"
  if [ -n "${have}" ] && version_ge "${have}" "${want}"; then
    stale+=("${module}@${want} (upstream has ${have})")
  else
    apply+=("${pin}")
    echo "override: ${module} ${have:-<absent>} -> ${want}"
  fi
done < <(sed -e 's/#.*//' -e 's/[[:space:]]//g' -e '/^$/d' "${overrides}")

for s in ${stale[@]+"${stale[@]}"}; do
  echo "STALE override, upstream already meets it: ${s}" >&2
done

case "${mode}" in
  check)
    [ "${#stale[@]}" -eq 0 ] || { echo "Remove the stale lines from ${overrides}." >&2; exit 1; }
    ;;
  apply)
    if [ "${#apply[@]}" -gt 0 ]; then
      go get "${apply[@]}"
    fi
    go mod tidy
    ;;
  *) echo "unknown mode ${mode}" >&2; exit 2 ;;
esac
