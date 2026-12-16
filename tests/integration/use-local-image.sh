#!/usr/bin/env bash
# Rewrite an integration test plan so it runs against a locally built operator
# image instead of the published one.
#
#   use-local-image.sh <test-plan.yaml> <image>      e.g. ghcr.io/grafana/alloy-operator:ci-local
#
# It (1) adds a `dependencies[].image` entry so helm-test loads the image from the
# local Docker daemon into the cluster, and (2) points the chart's image values at
# it, for the install and for any upgrade. Edits the plan (and its upgrade values
# file) in place, so only run this on a disposable checkout.
set -euo pipefail

plan="${1:?path to test-plan.yaml}"
image="${2:?image reference, e.g. ghcr.io/grafana/alloy-operator:ci-local}"
dir="$(dirname "${plan}")"

export IMAGE="${image}"
export TAG="${image##*:}"

# The parent-chart test installs alloy-operator as a subchart.
if [[ "$(yq '.subject.path // ""' "${plan}")" == *sample-parent-chart* ]]; then
  prefix='.["alloy-operator"]'
else
  prefix=''
fi

set_image='.image.tag = strenv(TAG) | .image.pullPolicy = "Never"'

yq -i '.dependencies = [{"image": strenv(IMAGE)}] + (.dependencies // [])' "${plan}"
yq -i ".subject.values${prefix} |= (${set_image})" "${plan}"

# helm-test ignores inline upgrade values when upgrade.valuesFile is set, so patch
# the file itself.
upgrade_file="$(yq '.subject.upgrade.valuesFile // ""' "${plan}")"
if [ -n "${upgrade_file}" ]; then
  yq -i "${prefix:-.} |= (${set_image})" "${dir}/${upgrade_file}"
elif [ "$(yq '.subject.upgrade // ""' "${plan}")" != "" ]; then
  yq -i ".subject.upgrade.values${prefix} |= (${set_image})" "${plan}"
fi
