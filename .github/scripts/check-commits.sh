#!/usr/bin/env bash
set -euo pipefail

base=${1:?base commit required}
head=${2:?head commit required}
pattern='^(build|chore|ci|docs|feat|fix|perf|refactor|revert|style|test)(\([a-zA-Z0-9._/-]+\))?!?: [^[:space:]].*$'

range=$head
if [[ ! $base =~ ^0+$ ]]; then
    range=$base..$head
fi

failed=0
if [[ $# -eq 3 && ! $3 =~ $pattern ]]; then
    printf 'PR title must use Conventional Commits (type(scope): description).\n' >&2
    failed=1
fi

commits=$(git log --no-merges --format='%h%x09%s' "$range")
while IFS=$'\t' read -r commit subject; do
    if [[ -n $commit && ! $subject =~ $pattern ]]; then
        printf 'Commit %s must use Conventional Commits (type(scope): description).\n' "$commit" >&2
        failed=1
    fi
done <<< "$commits"
exit "$failed"
