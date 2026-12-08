#!/usr/bin/env bash
# Deletes every Restate deployment reached through TUNNEL_NAME, once Restate confirms none is the latest for a service
# and none has invocations pinned to it. The plan checked this already; checking again at apply time catches a saved
# plan gone stale, or a plan that read a different environment than the one this version is registered in. Failing
# here keeps the version's ECS service, because Terraform deletes it only after this succeeds. FORCE_DESTROY=true skips
# the check, for destroying the whole module.
set -euo pipefail

: "${RESTATE_ADMIN_URL:?}" "${TUNNEL_NAME:?}"

auth=()
if [[ -n "${RESTATE_ADMIN_TOKEN:-}" ]]; then
  auth=(-H "Authorization: Bearer ${RESTATE_ADMIN_TOKEN}")
fi

response="$(mktemp "${TMPDIR:-/tmp}/restate-admin.XXXXXX")"
trap 'rm -f "$response"' EXIT

# Prints the rows of a query, and fails on anything but a 200 with a JSON row array.
query() {
  local status
  status="$(curl -sS --max-time 30 -o "$response" -w '%{http_code}' -X POST ${auth[@]+"${auth[@]}"} \
    -H 'Content-Type: application/json' -H 'Accept: application/json' \
    -d "$(jq -cn --arg q "$1" '{query: $q}')" "${RESTATE_ADMIN_URL}/query")" || status=000
  if [[ "$status" != 200 ]]; then
    echo "Restate admin query failed ($status): $(cat "$response")" >&2
    return 1
  fi
  jq -ec '.rows | arrays' "$response" || { echo "Unexpected query response: $(cat "$response")" >&2; return 1; }
}

rows="$(query "SELECT id FROM sys_deployment WHERE endpoint LIKE '%/${TUNNEL_NAME}/%'")"
ids="$(jq -r '.[].id' <<<"$rows")"
if [[ -z "$ids" ]]; then
  echo "No deployment uses tunnel ${TUNNEL_NAME}; nothing to deregister."
  exit 0
fi
id_list="$(jq -r 'map("'"'"'" + .id + "'"'"'") | join(", ")' <<<"$rows")"

latest="$(query "SELECT name FROM sys_service WHERE deployment_id IN (${id_list})")"
pinned="$(query "SELECT COUNT(*) AS n FROM sys_invocation_status WHERE status != 'completed' AND pinned_deployment_id IN (${id_list})")"
pinned_count="$(jq '[.[].n | tonumber] | add // 0' <<<"$pinned")"
if [[ "${FORCE_DESTROY:-false}" != true ]] && [[ "$(jq 'length' <<<"$latest")" != 0 || "$pinned_count" != 0 ]]; then
  echo "Refusing to remove ${TUNNEL_NAME}: latest for $(jq -c 'map(.name)' <<<"$latest"), ${pinned_count} pinned" \
    "invocation(s). Run a fresh plan, or apply force_destroy = true to destroy the whole module." >&2
  exit 1
fi

for deployment_id in $ids; do
  status="$(curl -sS --max-time 30 -o "$response" -w '%{http_code}' -X DELETE ${auth[@]+"${auth[@]}"} \
    "${RESTATE_ADMIN_URL}/deployments/${deployment_id}?force=true")" || status=000
  if [[ "$status" =~ ^2 || "$status" == 404 ]]; then
    echo "Deregistered ${deployment_id} (tunnel ${TUNNEL_NAME})."
  else
    echo "Deregistering ${deployment_id} failed ($status): $(cat "$response")" >&2
    exit 1
  fi
done
