#!/bin/bash
# Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
# SPDX-License-Identifier: MIT

# Print the helm-charts branch an EKS test entry installs.
#
# Precedence: the workflow's helm_chart_branch input (HELM_CHART_BRANCH_INPUT),
# then the branch the test matrix entry pins (MATRIX_HELM_CHART_BRANCH), then
# the newest release-* branch of aws-observability/helm-charts, then main.
#
# Usage: resolve-helm-chart-branch.sh

set -euo pipefail

if [ -n "${HELM_CHART_BRANCH_INPUT:-}" ]; then
     echo "${HELM_CHART_BRANCH_INPUT}"
     exit 0
fi
if [ -n "${MATRIX_HELM_CHART_BRANCH:-}" ]; then
     echo "${MATRIX_HELM_CHART_BRANCH}"
     exit 0
fi

latest=$(curl -sL "https://api.github.com/repos/aws-observability/helm-charts/git/matching-refs/heads/release-" |
     jq -r '.[].ref | ltrimstr("refs/heads/")' 2>/dev/null |
     sort -V | tail -n 1) || latest=""
echo "${latest:-main}"
