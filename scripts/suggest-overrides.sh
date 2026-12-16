#!/usr/bin/env bash
# Read a `trivy image --format json` report on stdin and print go-overrides.txt
# lines for the Go module CVEs that have a fix.
# Where several fixed versions are listed (one per release line), it picks the
# lowest one on the installed module's major version.
set -euo pipefail

report="$(jq -r '
  .Results[]? | select(.Type == "gobinary") | .Vulnerabilities[]?
  | select((.FixedVersion // "") != "")
  | . as $v
  | ($v.FixedVersion | split(", ")) as $fixes
  | ($v.InstalledVersion | ltrimstr("v") | split(".")[0]) as $major
  | (($fixes | map(select((ltrimstr("v") | split(".")[0]) == $major)) | .[0]) // $fixes[0]) as $fix
  | [$v.PkgName, $fix, $v.VulnerabilityID] | @tsv
')"

if [ -z "${report}" ]; then
  echo "# No fixable Go module CVEs found."
  exit 0
fi

echo "# Add to operator/go-overrides.txt, then run 'make regen-go-overlay'."
echo "# If the build then fails to compile, a pin forces a dependency chain; see the"
echo "# 'Forced by' section of that file."
echo
# One line per module: the highest fix, and every CVE it resolves.
cut -f1 <<<"${report}" | sort -u | while read -r pkg; do
  ids="$(awk -F'\t' -v p="${pkg}" '$1 == p { print $3 }' <<<"${report}" | sort -u | paste -sd, - | sed 's/,/, /g')"
  if [ "${pkg}" = "stdlib" ]; then
    echo "# stdlib: bump the golang image in operator/Dockerfile  # ${ids}"
    continue
  fi
  fix="$(awk -F'\t' -v p="${pkg}" '$1 == p { print $2 }' <<<"${report}" | sed 's/^v*/v/' | sort -V | tail -n 1)"
  printf '%s@%s  # %s\n' "${pkg}" "${fix}" "${ids}"
done
