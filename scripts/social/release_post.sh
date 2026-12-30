#!/usr/bin/env bash
# PROD-MKT-3: format a short post from README; optional live X API when env is set.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

version="$(sed -n 's/^\*\*Event Horizon \(v[^*]*\)\*\*.*/\1/p' README.md | head -n1)"
if [[ -z "${version}" ]]; then
  version="$(grep -oE 'Release-v[0-9.]+' README.md | head -n1 | sed 's/Release-//')"
fi
[[ -z "${version}" ]] && version="v?.?.?"

summary="$(sed -n '/^### Что нового в /,$p' README.md | sed -n '2,4p' | sed 's/^[*-] //' | sed 's/\*\*//g' | tr '\n' ' ' | sed 's/  */ /g' | cut -c1-180)"

site_url="${SITE_URL:-http://localhost:8079}"
post="Event Horizon ${version} — платформа мини-игр и витрина авторов. ${summary} ${site_url} #indiedev #gamedev"
if ((${#post} > 280)); then
  post="${post:0:277}..."
fi

echo "--- X / Boosty (${#post} chars) ---"
echo "${post}"
echo "---"

post_live="${X_POST_LIVE:-}"
if [[ "${post_live}" != "1" && "${post_live}" != "true" ]]; then
  echo "Dry-run. Set X_POST_LIVE=1 and X_API_BEARER_TOKEN (OAuth2 user token) to post."
  exit 0
fi

token="${X_API_BEARER_TOKEN:-}"
if [[ -z "${token}" ]]; then
  echo "X_POST_LIVE set but X_API_BEARER_TOKEN missing; not posting." >&2
  exit 1
fi

payload="$(python3 -c 'import json,sys; print(json.dumps({"text": sys.argv[1]}))' "${post}")"
http_code="$(curl -sS -o /tmp/eh-x-post.json -w '%{http_code}' \
  -X POST "https://api.x.com/2/tweets" \
  -H "Authorization: Bearer ${token}" \
  -H "Content-Type: application/json" \
  -d "${payload}")"

if [[ "${http_code}" != "201" ]]; then
  echo "X API HTTP ${http_code}: $(cat /tmp/eh-x-post.json)" >&2
  exit 1
fi
echo "Posted: $(cat /tmp/eh-x-post.json)"