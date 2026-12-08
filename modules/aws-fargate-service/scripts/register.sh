#!/usr/bin/env bash
# Registers DEPLOYMENT_URI with Restate, or re-discovers it if it is already registered. Retries until the tunnel
# client in the new tasks has connected, or TIMEOUT_SECONDS pass.
set -euo pipefail

: "${RESTATE_ADMIN_URL:?}" "${DEPLOYMENT_URI:?}"
BREAKING="${BREAKING:-false}"
TIMEOUT_SECONDS="${TIMEOUT_SECONDS:-300}"

auth=()
if [[ -n "${RESTATE_ADMIN_TOKEN:-}" ]]; then
  auth=(-H "Authorization: Bearer ${RESTATE_ADMIN_TOKEN}")
fi

admin() {
  local method="$1" path="$2" body="${3:-}"
  local args=(-sS --max-time 30 -o "$response" -w '%{http_code}' -X "$method" ${auth[@]+"${auth[@]}"}
    -H 'Content-Type: application/json' -H 'Accept: application/json' "${RESTATE_ADMIN_URL}${path}")
  [[ -n "$body" ]] && args+=(-d "$body")
  curl "${args[@]}" || true
}

response="$(mktemp "${TMPDIR:-/tmp}/restate-admin.XXXXXX")"
trap 'rm -f "$response"' EXIT

existing_deployment_id() {
  local sql status
  sql="SELECT id FROM sys_deployment WHERE endpoint = '${DEPLOYMENT_URI}' OR endpoint = '${DEPLOYMENT_URI%/}'"
  status="$(admin POST /query "$(jq -cn --arg q "$sql" '{query: $q}')")"
  [[ "$status" == 200 ]] || { echo "Restate admin query failed ($status): $(cat "$response")" >&2; return 1; }
  jq -er '.rows | arrays | (.[0].id // "")' "$response" || { echo "Unexpected query response: $(cat "$response")" >&2; return 1; }
}

deadline=$((SECONDS + TIMEOUT_SECONDS))
attempt=0
while :; do
  attempt=$((attempt + 1))
  if deployment_id="$(existing_deployment_id)"; then
    if [[ -n "$deployment_id" ]]; then
      status="$(admin PATCH "/deployments/${deployment_id}" "$(jq -cn --arg uri "$DEPLOYMENT_URI" '{uri: $uri, overwrite: true}')")"
      action="Re-discovered ${deployment_id}"
    else
      status="$(admin POST /deployments "$(jq -cn --arg uri "$DEPLOYMENT_URI" --argjson breaking "$BREAKING" \
        '{uri: $uri, force: false, breaking: $breaking}')")"
      action="Registered"
    fi
    if [[ "$status" =~ ^2 ]] && summary="$(jq -ec '{id, services: [.services[]? | {name, revision}]}' "$response")"; then
      echo "${action} ${DEPLOYMENT_URI}: ${summary}"
      exit 0
    fi
    # A conflict is a schema Restate refuses, such as a breaking change; retrying cannot fix it.
    if [[ "$status" == 409 ]]; then
      echo "Restate refused ${DEPLOYMENT_URI} (409): $(cat "$response")" >&2
      exit 1
    fi
    echo "Attempt ${attempt}: registering ${DEPLOYMENT_URI} returned ${status}: $(cat "$response")" >&2
  fi
  if ((SECONDS >= deadline)); then
    echo "Gave up registering ${DEPLOYMENT_URI} after ${TIMEOUT_SECONDS}s." >&2
    exit 1
  fi
  sleep 5
done
