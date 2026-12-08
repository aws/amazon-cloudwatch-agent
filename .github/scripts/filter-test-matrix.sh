#!/bin/bash
# Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
# SPDX-License-Identifier: MIT

# Filter a generated test matrix by the test_os_filter and test_dir_filter
# workflow inputs, and print it as compact JSON.
#
# TEST_OS_FILTER keeps the rows whose os equals it.
# TEST_DIR_FILTER is a comma-separated list of entries; a row is kept when its
# test_dir matches any entry. An entry ending in "*" matches every test_dir that
# starts with the text before the "*" (./test/otel/* matches every test under
# ./test/otel); any other entry must equal the test_dir. Spaces around entries
# and empty entries are ignored. An unset or empty filter keeps every row.
#
# Usage: filter-test-matrix.sh <matrix.json>

set -euo pipefail

MATRIX_FILE="${1:?usage: filter-test-matrix.sh <matrix.json>}"

jq -c \
     --arg os "${TEST_OS_FILTER:-}" \
     --arg dirs "${TEST_DIR_FILTER:-}" '
  ($dirs | split(",") | map(gsub("^\\s+|\\s+$"; "")) | map(select(. != ""))) as $entries
  | def dir_match($d):
      any($entries[] as $e
        | if ($e | endswith("*")) then ($d | startswith($e[0:-1])) else $d == $e end; .);
  [ .[]
    | select($os == "" or .os == $os)
    | select(($entries | length) == 0 or dir_match(.test_dir // ""))
  ]
' "$MATRIX_FILE"
