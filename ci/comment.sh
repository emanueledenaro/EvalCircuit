#!/usr/bin/env bash
# Writes the result in the pull request, always in the same comment.
# A failed comment never changes the result: from a fork the token can only read.
set -uo pipefail

name="$(printf '%s' "$EC_CONFIG" | tr -c 'A-Za-z0-9._/-' '-')"
marker="<!-- evalcircuit:$name -->"
body="$(mktemp "${RUNNER_TEMP:-/tmp}/evalcircuit-comment.XXXXXX")"
{ echo "$marker"; cat "$EC_SUMMARY"; } > "$body"

comments="repos/$GITHUB_REPOSITORY/issues/$EC_PULL_REQUEST/comments"
export marker
id="$(gh api --paginate "$comments" --jq '.[] | select(.user.type == "Bot" and (.body | startswith(env.marker))) | .id' | head -n 1)"
if [ -n "$id" ]; then
  gh api --method PATCH "repos/$GITHUB_REPOSITORY/issues/comments/$id" -F "body=@$body" --silent
else
  gh api --method POST "$comments" -F "body=@$body" --silent
fi || echo "::warning::EvalCircuit could not write in the pull request. Give the job the permission pull-requests: write. The result is in the summary of this check."
exit 0
