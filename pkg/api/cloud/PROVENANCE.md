# Cloud Management API contract provenance

| Field | Value |
| --- | --- |
| File | `openapi.yaml` |
| Source | `generated/schema/openapi.yaml` in the `restatedev/restate-cloud` repository |
| Upstream revision | `ca8d9174b`, on the `pavel/org-management-access` branch of `restatedev/restate-cloud` |
| Retrieved | 2026-12-22 |
| Advertised `info.version` | `v1` |
| OpenAPI version | 3.1.0 |
| SHA-256 | `e525d74b952394d4bb80614450356c52c34e7cd69de3214231e2569d41ca0630` |
| License | Proprietary; vendored with permission as the contract this provider is built against. |

The snapshot is committed pristine and is never edited.

Compared with the previous snapshot (`acc4fdcb04fd9a9f18ac41456466d9d42cc9e99f`, on `main`, including
restatedev/restate-cloud#2939 and #3122), this snapshot adds `rst:role::OrganizationManagementAccess`
to `OrganizationApiKeyRoleId`. That role lets the provider authenticate with an organization-scoped
management key, including without an `account_id`, for organization-wide RBAC role bindings and
directory lookups. The snapshot also adds `DescribeRegionRelease` and refines several region-access
error descriptions. `CreateByokRegistrationKey` continues to accept `aws`, `azure` and `gcp` (#3122),
the `PutRoleBinding`, `DeleteRoleBinding`, `ListRoleBindings`, `UpdateApiKey` and
`UpdateOrganizationApiKey` operations remain present, and the older role-binding operations remain
deprecated. The provider uses `ListOrganizationGroups`, `ListOrganizationUsers`, `ListAccounts`,
`ListRoleBindings`, `PutRoleBinding` and `DeleteRoleBinding` for RBAC and directory support; it does
not use the deprecated role-binding operations, the key-update operations, or `DescribeRegionRelease`.

## Generator

| Field | Value |
| --- | --- |
| Generator | `github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen` |
| Version | pinned as a Go tool dependency in `go.mod` |
| Config | `oapi-codegen.yaml` |
| Output | `internal/generated/cloud.gen.go` |

Regenerate with `go generate ./pkg/api/...`. The output is committed; CI fails on a diff.

## Compatibility and upgrade policy

The Cloud Management API has no version endpoint and no published deprecation policy, so the
pinned `v1` snapshot recorded above **is** the provider's compatibility boundary. The provider
therefore:

- Sends only the operations this snapshot defines, and never probes for newer ones.
- Ignores unknown response fields rather than failing, so an additive server change cannot break
  an existing configuration.
- Fails with an actionable diagnostic — not a partial apply — when a response omits a field the
  snapshot marks required.
- Validates credentials with the read-only `DescribeAccount` operation, since there is nothing
  else to negotiate against.

A refreshed snapshot that changes or removes a field the provider reads is a breaking change for
the provider and requires a minor or major release, a `CHANGELOG.md` entry, and upgrade notes —
even when the API itself considers the change compatible.

## Refreshing this snapshot

1. Copy the reviewed upstream `generated/schema/openapi.yaml` over `openapi.yaml`.
2. Update the upstream revision, retrieval date, advertised version, and SHA-256 above.
3. Run `go generate ./pkg/api/...` and `go test ./...`.
4. Record schema-affecting changes in `CHANGELOG.md`, and update the survey date and unresolved
   decisions in `AGENTS.md`.
