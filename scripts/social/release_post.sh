#!/usr/bin/env bash
# PROD-MKT-3 (dry-run): format a short post for X / Boosty from README. No API calls.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

version="$(sed -n 's/^\*\*Event Horizon \(v[^*]*\)\*\*.*/\1/p' README.md | head -n1)"
if [[ -z "${version}" ]]; then
  version="$(grep -oE 'Release-v[0-9.]+' README.md | head -n1 | sed 's/Release-//')"
fi
[[ -z "${version}" ]] && version="v?.?.?"

summary="$(sed -n '/^### Что нового в /,$p' README.md | sed -n '2,4p' | sed 's/^[*-] //' | sed 's/\*\*//g' | tr '\n' ' ' | sed 's/  */ /g' | cut -c1-180)"

post="Event Horizon ${version} — платформа мини-игр и витрина авторов. ${summary} http://localhost:8079 #indiedev #gamedev"
if ((${#post} > 280)); then
  post="${post:0:277}..."
fi

echo "--- X / Boosty (dry-run, ${#post} chars) ---"
echo "${post}"
echo "---"
echo "Set TWITTER_API_* only when you wire a real bot; this script never posts."