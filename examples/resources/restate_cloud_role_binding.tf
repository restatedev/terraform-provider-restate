# Restate Cloud RBAC role bindings. Managing them needs an organization API key with role
# rst:role::OrganizationManagementAccess; an account-scoped ManagementApiAccess key cannot read the
# organization directory or change role bindings.
provider "restate" {
  management_api_key = var.restate_cloud_organization_management_api_key
  # account_id may be omitted for an organization key. When omitted, account_id must be set on
  # account-scoped role bindings; account-scoped resources still need a provider with account_id.
}

variable "restate_cloud_organization_management_api_key" {
  type        = string
  sensitive   = true
  description = "Organization API key with role rst:role::OrganizationManagementAccess."
}

variable "account_id" {
  type        = string
  description = "Restate Cloud account ID the bindings apply to."
}

variable "organization_id" {
  type        = string
  description = "Restate Cloud organization ID."
}

# Grant one user an account role on one account.
resource "restate_cloud_role_binding" "user" {
  account_id = var.account_id
  user_id    = "usr_1a2b3c"
  roles      = ["restate/AccountAdmin"]
}

# Grant a directory group read-only access to the same account. Changing user_id, group_id, scope,
# or organization_members replaces the binding; changing roles updates it in place.
resource "restate_cloud_role_binding" "group" {
  account_id = var.account_id
  group_id   = "grp_1a2b3c"
  roles      = ["restate/AccountReadOnly"]
}

# Default account roles for every member of the organization on one account.
resource "restate_cloud_role_binding" "organization_members" {
  account_id           = var.account_id
  organization_members = true
  roles                = ["restate/AccountOperator"]
}

# Organization-wide account role: applies to every account of the organization. Account roles are
# valid at ORGANIZATION scope too; organization roles (restate/OrganizationOwner,
# restate/OrganizationViewer) are valid only here.
resource "restate_cloud_role_binding" "organization_wide" {
  organization_id = var.organization_id
  group_id        = "grp_1a2b3c"
  roles           = ["restate/AccountReadOnly"]
}

# Organization roles are bound at ORGANIZATION scope only.
resource "restate_cloud_role_binding" "organization_owner" {
  organization_id = var.organization_id
  user_id         = "usr_1a2b3c"
  roles           = ["restate/OrganizationOwner"]
}
