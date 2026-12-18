#!/usr/bin/env bash
# Rewrite an integration test plan so it runs against a locally built operator
# image instead of the published one.
#
#   use-local-image.sh <test-plan.yaml> <image>      e.g. alloy-operator:integration-test
#
# It adds the image as a `dependencies[].image` entry, which makes helm-test load
# it from the local Docker daemon into the cluster, and passes
# alloy-operator-image-values.yaml to helm for the install and any upgrade. The
# values file is the nearest one above the plan (a test that installs the operator
# through a parent chart has its own), falling back to the shared one in
# tests/integration/. Edits the plan in place, so only run this on a disposable
# checkout.
set -euo pipefail

plan="$(realpath "${1:?path to test-plan.yaml}")"
export IMAGE="${2:?image reference, e.g. alloy-operator:integration-test}"

# Nearest alloy-operator-image-values.yaml, looking from the plan's directory up
# to tests/integration/.
dir="$(dirname "${plan}")"
until [ -f "${dir}/alloy-operator-image-values.yaml" ]; do
  if [ "$(basename "${dir}")" = integration ] || [ "${dir}" = / ]; then
    echo "No alloy-operator-image-values.yaml found for ${plan}" >&2
    exit 1
  fi
  dir="$(dirname "${dir}")"
done
VALUES_FILE="${dir}/alloy-operator-image-values.yaml"
export VALUES_FILE

yq -i '
  .dependencies = [{"image": strenv(IMAGE)}] + (.dependencies // [])
  | .subject.extraArgs += ["-f", strenv(VALUES_FILE)]
  | (.subject.upgrade | select(. != null) | .extraArgs) += ["-f", strenv(VALUES_FILE)]
' "${plan}"
