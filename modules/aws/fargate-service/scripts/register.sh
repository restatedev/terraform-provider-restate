#!/usr/bin/env bash
# Makes DEPLOYMENT_URI the deployment Restate routes new invocations to, tagged with METADATA (a JSON object) so later
# plans find it. Retries until the tunnel client in the new tasks has connected, or TIMEOUT_SECONDS pass.
#
#   not registered yet          register it (force false, so Restate checks compatibility unless BREAKING=true)
#   registered, PROMOTE=true    a rollback: register it again with force, which bumps its services past the current
#                               latest and keeps its deployment ID and pinned invocations. Force implies breaking.
#   registered otherwise        nothing to do
set -euo pipefail
source "$(dirname "$0")/admin.sh"

: "${DEPLOYMENT_URI:?}" "${METADATA:?}"
BREAKING="${BREAKING:-false}"
PROMOTE="${PROMOTE:-false}"
TIMEOUT_SECONDS="${TIMEOUT_SECONDS:-300}"

existing_deployment_id() {
  deployments | jq -r --arg uri "${DEPLOYMENT_URI%/}" 'map(select((.uri // "" | rtrimstr("/")) == $uri)) | .[0].id // ""'
}

deadline=$((SECONDS + TIMEOUT_SECONDS))
attempt=0
while :; do
  attempt=$((attempt + 1))
  if deployment_id="$(existing_deployment_id)"; then
    if [[ -n "$deployment_id" && "$PROMOTE" != true ]]; then
      echo "Already registered ${DEPLOYMENT_URI} as ${deployment_id}."
      exit 0
    elif [[ -n "$deployment_id" ]]; then
      status="$(admin POST /deployments "$(jq -cn --arg uri "$DEPLOYMENT_URI" --argjson metadata "$METADATA" \
        '{uri: $uri, force: true, metadata: $metadata}')")"
      action="Promoted ${deployment_id}"
    else
      status="$(admin POST /deployments "$(jq -cn --arg uri "$DEPLOYMENT_URI" --argjson breaking "$BREAKING" \
        --argjson metadata "$METADATA" '{uri: $uri, force: false, breaking: $breaking, metadata: $metadata}')")"
      action="Registered"
    fi
    if [[ "$status" =~ ^2 ]] && summary="$(jq -ec '{id, services: [.services[]? | {name, revision}]}' "$response")"; then
      echo "${action} ${DEPLOYMENT_URI}: ${summary}"
      exit 0
    fi
    # Restate answers 500 while it cannot reach the deployment, which is what a tunnel that has not connected yet looks
    # like. A 4xx is a refusal retrying cannot fix: a bad key, or a schema change Restate will not accept.
    if [[ "$status" =~ ^4 && "$status" != 408 && "$status" != 429 ]]; then
      echo "Restate refused ${DEPLOYMENT_URI} (${status}): $(cat "$response")" >&2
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
