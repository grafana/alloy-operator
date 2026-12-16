#!/usr/bin/env bash
# Rewrite an integration test plan so it runs against a locally built operator
# image instead of the published one.
#
#   use-local-image.sh <test-plan.yaml> <image>      e.g. alloy-operator:integration-test
#
# It adds the image as a `dependencies[].image` entry, which makes helm-test load
# it from the local Docker daemon into the cluster, and passes
# alloy-operator-image-values.yaml to helm for the install and any upgrade. The
# values file is the one next to the plan if there is one (for tests that install
# the operator through a parent chart), otherwise the shared one in
# tests/integration/. Edits the plan in place, so only run this on a disposable
# checkout.
set -euo pipefail

plan="$(realpath "${1:?path to test-plan.yaml}")"
export IMAGE="${2:?image reference, e.g. alloy-operator:integration-test}"

values="$(dirname "${plan}")/alloy-operator-image-values.yaml"
[ -f "${values}" ] || values="$(dirname "${plan}")/../alloy-operator-image-values.yaml"
VALUES_FILE="$(realpath "${values}")"
export VALUES_FILE

yq -i '
  .dependencies = [{"image": strenv(IMAGE)}] + (.dependencies // [])
  | .subject.extraArgs += ["-f", strenv(VALUES_FILE)]
  | (.subject.upgrade | select(. != null) | .extraArgs) += ["-f", strenv(VALUES_FILE)]
' "${plan}"
