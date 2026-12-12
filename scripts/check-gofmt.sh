#!/usr/bin/env bash
set -euo pipefail

# Match the commit hook: consolidation is a separate module of archived sources.
unformatted=$(git ls-files -z -- '*.go' ':(exclude)consolidation/' | xargs -0 -r gofmt -l)
if [[ -n $unformatted ]]; then
  printf 'These files are not gofmt-clean:\n%s\n' "$unformatted" >&2
  exit 1
fi
