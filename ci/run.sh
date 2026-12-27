#!/usr/bin/env bash
# Runs the test. The code of the program is saved, not returned: the comment comes first.
set -euo pipefail

summary="$(mktemp "${RUNNER_TEMP:-/tmp}/evalcircuit-summary.XXXXXX")"
args=(run --config "$EC_CONFIG" --split "$EC_SPLIT" --out "$EC_REPORT" --summary "$summary" --summary-lang "$EC_LANGUAGE")
[ -z "$EC_VARIANT" ] || args+=(--variant "$EC_VARIANT")
if [ -n "$EC_BASELINE" ]; then
  args+=(--baseline "$EC_BASELINE")
  [ "$EC_FAIL_ON_REGRESSION" != true ] || args+=(--fail-on-regression)
fi
# One option per line: nothing is split on spaces and nothing is run by the shell.
while IFS= read -r line; do
  line="${line%$'\r'}"
  [ -z "$line" ] || args+=("$line")
done <<< "$EC_ARGS"

code=0
"$EC_PROGRAM" "${args[@]}" || code=$?
case "$code" in
  0) result=passed ;;
  2) result=blocked ;;
  *) result=error ;;
esac
[ -s "$summary" ] || printf '### EvalCircuit: the test did not run\n\nSee the log of this check.\n' > "$summary"
cat "$summary" >> "$GITHUB_STEP_SUMMARY"
{
  echo "code=$code"
  echo "result=$result"
  echo "summary=$summary"
} >> "$GITHUB_OUTPUT"
