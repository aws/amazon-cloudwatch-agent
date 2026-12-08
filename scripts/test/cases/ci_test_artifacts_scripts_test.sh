#!/bin/sh

# Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
# SPDX-License-Identifier: MIT

# .github/scripts used by the Test Artifacts workflow: filter-test-matrix.sh
# (test_os_filter and test_dir_filter, including lists and prefixes) and
# resolve-helm-chart-branch.sh (input, then matrix entry, then latest release).

set -u
TEST_DIR="${TEST_DIR:-$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)}"
. "${TEST_DIR}/helpers.sh"

# run_ci <script under .github/scripts> <argument or ""> [KEY=value ...]:
# run_setup for the CI helpers, which live outside scripts/ and take an
# optional argument.
run_ci() {
     _script="${REPO_ROOT}/.github/scripts/$1"
     _arg="$2"
     shift 2
     STATUS=0
     if [ -n "${_arg}" ]; then
          env -i PATH="${BIN}:${TOOL_PATH:-${REAL_TOOL_PATH}}" CALLS="${CALLS}" SANDBOX="${SANDBOX}" "$@" \
               bash "${_script}" "${_arg}" >"${SANDBOX}/stdout" 2>"${SANDBOX}/stderr" || STATUS=$?
     else
          env -i PATH="${BIN}:${TOOL_PATH:-${REAL_TOOL_PATH}}" CALLS="${CALLS}" SANDBOX="${SANDBOX}" "$@" \
               bash "${_script}" >"${SANDBOX}/stdout" 2>"${SANDBOX}/stderr" || STATUS=$?
     fi
}

matrix() {
     cat >"${SANDBOX}/matrix.json" <<'EOF'
[
  {"testName": "a", "test_dir": "./test/otel/standard", "os": "al2023"},
  {"testName": "b", "test_dir": "./test/otel/otlp", "os": "al2023"},
  {"testName": "c", "test_dir": "./test/otel/otlp_disabled", "os": "ubuntu-22.04"},
  {"testName": "d", "test_dir": "./test/feature/windows", "os": "win-2022"},
  {"testName": "e", "test_dir": "./test/feature/windows/event_logs", "os": "win-2022"}
]
EOF
}

names() {
     jq -c '[.[].testName]' "${SANDBOX}/stdout"
}

assert_names() {
     _got=$(names 2>/dev/null)
     [ "${_got}" = "$1" ] || fail "kept ${_got}, want $1"
}

t_case "no filter keeps every row as compact JSON"
matrix
run_ci filter-test-matrix.sh "${SANDBOX}/matrix.json"
assert_status 0
assert_names '["a","b","c","d","e"]'
[ "$(wc -l <"${SANDBOX}/stdout")" -eq 1 ] || fail "output is not a single line"

t_case "a single directory matches only that directory"
matrix
run_ci filter-test-matrix.sh "${SANDBOX}/matrix.json" TEST_DIR_FILTER=./test/feature/windows
assert_status 0
assert_names '["d"]'

t_case "a single directory does not match a longer name"
matrix
run_ci filter-test-matrix.sh "${SANDBOX}/matrix.json" TEST_DIR_FILTER=./test/otel/otlp
assert_status 0
assert_names '["b"]'

t_case "a comma-separated list keeps each listed directory"
matrix
run_ci filter-test-matrix.sh "${SANDBOX}/matrix.json" "TEST_DIR_FILTER=./test/otel/standard, ./test/otel/otlp,,"
assert_status 0
assert_names '["a","b"]'

t_case "an entry ending in * is a prefix"
matrix
run_ci filter-test-matrix.sh "${SANDBOX}/matrix.json" "TEST_DIR_FILTER=./test/otel/*"
assert_status 0
assert_names '["a","b","c"]'

t_case "prefix and exact entries combine"
matrix
run_ci filter-test-matrix.sh "${SANDBOX}/matrix.json" "TEST_DIR_FILTER=./test/otel/otlp*,./test/feature/windows"
assert_status 0
assert_names '["b","c","d"]'

t_case "the OS filter applies together with the directory filter"
matrix
run_ci filter-test-matrix.sh "${SANDBOX}/matrix.json" TEST_OS_FILTER=al2023 "TEST_DIR_FILTER=./test/otel/*"
assert_status 0
assert_names '["a","b"]'

t_case "a filter that matches nothing gives an empty matrix"
matrix
run_ci filter-test-matrix.sh "${SANDBOX}/matrix.json" TEST_DIR_FILTER=./test/none
assert_status 0
assert_stdout_exact <<'EOF'
[]
EOF

releases_fake() {
     make_fake curl <<'EOF'
printf '%s' '[{"ref":"refs/heads/release-7.0.1"},{"ref":"refs/heads/release-8.0.10"},{"ref":"refs/heads/release-8.0.9"}]'
EOF
}

t_case "the workflow input wins over the entry and the latest release"
releases_fake
run_ci resolve-helm-chart-branch.sh "" HELM_CHART_BRANCH_INPUT=my-branch MATRIX_HELM_CHART_BRANCH=release-8.0.1
assert_status 0
assert_stdout_exact <<'EOF'
my-branch
EOF
assert_not_called curl

t_case "the entry's branch wins over the latest release"
releases_fake
run_ci resolve-helm-chart-branch.sh "" MATRIX_HELM_CHART_BRANCH=release-8.0.1
assert_status 0
assert_stdout_exact <<'EOF'
release-8.0.1
EOF
assert_not_called curl

t_case "with neither, the newest release branch by version order"
releases_fake
run_ci resolve-helm-chart-branch.sh ""
assert_status 0
assert_stdout_exact <<'EOF'
release-8.0.10
EOF

t_case "falls back to main when the release lookup fails"
make_fake curl <<'EOF'
exit 6
EOF
run_ci resolve-helm-chart-branch.sh ""
assert_status 0
assert_stdout_exact <<'EOF'
main
EOF

t_case "falls back to main when the lookup returns no JSON array"
make_fake curl <<'EOF'
printf '%s' '{"message":"API rate limit exceeded"}'
EOF
run_ci resolve-helm-chart-branch.sh ""
assert_status 0
assert_stdout_exact <<'EOF'
main
EOF

t_end
