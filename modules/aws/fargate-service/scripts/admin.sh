# Sourced by register.sh and deregister.sh. Calls the Restate admin API at RESTATE_ADMIN_URL.
#
# admin METHOD PATH [BODY] prints the HTTP status (000 when unreachable) and leaves the body in $response. The
# token goes to curl on stdin, so it never appears in a process listing.
# query SQL prints the result rows as a JSON array, and fails on anything but a 200 with a row array.
# deployments prints every deployment as a JSON array, and fails on anything but a 200 with a deployment array.

: "${RESTATE_ADMIN_URL:?}"

response="$(mktemp "${TMPDIR:-/tmp}/restate-admin.XXXXXX")"
trap 'rm -f "$response"' EXIT

admin() {
  local method="$1" path="$2" body="${3:-}"
  local args=(-sS --max-time 30 -K - -o "$response" -w '%{http_code}' -X "$method"
    -H 'Content-Type: application/json' -H 'Accept: application/json' "${RESTATE_ADMIN_URL}${path}")
  [[ -n "$body" ]] && args+=(--data-binary "$body")
  : >"$response"
  if [[ -n "${RESTATE_ADMIN_TOKEN:-}" ]]; then
    printf 'header = "Authorization: Bearer %s"\n' "$RESTATE_ADMIN_TOKEN"
  fi | curl "${args[@]}" || true
}

query() {
  local status
  status="$(admin POST /query "$(jq -cn --arg q "$1" '{query: $q}')")"
  if [[ "$status" != 200 ]]; then
    echo "Restate admin query failed ($status): $(cat "$response")" >&2
    return 1
  fi
  jq -ec '.rows | arrays' "$response" || { echo "Unexpected query response: $(cat "$response")" >&2; return 1; }
}

deployments() {
  local status
  status="$(admin GET /deployments)"
  if [[ "$status" != 200 ]]; then
    echo "Listing Restate deployments failed ($status): $(cat "$response")" >&2
    return 1
  fi
  jq -ec '.deployments | arrays' "$response" || { echo "Unexpected deployments response: $(cat "$response")" >&2; return 1; }
}
