#!/usr/bin/env bash
# Deletes the Restate deployments of version SERVICE_VERSION of SERVICE_NAME in CLUSTER_ARN, found by their metadata,
# once Restate confirms none is the latest for a service and none has invocations pinned to it. The plan checked this
# already; checking again at apply time catches a saved plan gone stale, or a plan that read a different environment
# than the one this version is registered in. Failing here keeps the version's ECS service, because Terraform deletes
# it only after this succeeds. FORCE_DESTROY=true skips the check, for destroying the whole module.
set -euo pipefail
source "$(dirname "$0")/admin.sh"

: "${SERVICE_NAME:?}" "${SERVICE_VERSION:?}" "${CLUSTER_ARN:?}"
version="${SERVICE_NAME} version ${SERVICE_VERSION}"

matches="$(deployments | jq -c --arg name "$SERVICE_NAME" --arg version "$SERVICE_VERSION" --arg cluster "$CLUSTER_ARN" '
  map(select((.metadata // {}) as $m
    | $m["restate.dev/fargate-service"] == $name
    and $m["restate.dev/fargate-version"] == $version
    and $m["restate.dev/fargate-cluster"] == $cluster) | .id)')"
if [[ "$(jq 'length' <<<"$matches")" == 0 ]]; then
  echo "No deployment of ${version}; nothing to deregister."
  exit 0
fi
ids="$(jq -r '.[]' <<<"$matches")"
id_list="$(jq -r --arg q "'" 'map($q + . + $q) | join(", ")' <<<"$matches")"

latest="$(query "SELECT name FROM sys_service WHERE deployment_id IN (${id_list})")"
pinned="$(query "SELECT COUNT(*) AS n FROM sys_invocation_status WHERE status != 'completed' AND pinned_deployment_id IN (${id_list})")"
pinned_count="$(jq '[.[].n | tonumber] | add // 0' <<<"$pinned")"
if [[ "${FORCE_DESTROY:-false}" != true ]] && [[ "$(jq 'length' <<<"$latest")" != 0 || "$pinned_count" != 0 ]]; then
  echo "Refusing to remove ${version}: latest for $(jq -c 'map(.name)' <<<"$latest"), ${pinned_count} pinned" \
    "invocation(s). Run a fresh plan, or apply force_destroy = true to destroy the whole module." >&2
  exit 1
fi

for deployment_id in $ids; do
  status="$(admin DELETE "/deployments/${deployment_id}?force=true")"
  if [[ "$status" =~ ^2 || "$status" == 404 ]]; then
    echo "Deregistered ${deployment_id} (${version})."
  else
    echo "Deregistering ${deployment_id} failed ($status): $(cat "$response")" >&2
    exit 1
  fi
done
