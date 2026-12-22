# Account-scoped Restate Cloud RBAC role bindings. Managing them needs an organization API key with
# role rst:role::OrganizationManagementAccess; an account-scoped ManagementApiAccess key cannot read
# the organization directory or change role bindings.
provider "restate" {
  management_api_key = var.restate_cloud_organization_management_api_key
  # account_id may be omitted for an organization key when account_id is set on each binding.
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

# Grant one user an account role on one account.
resource "restate_cloud_account_role_binding" "user" {
  account_id = var.account_id
  user_id    = "usr_1a2b3c"
  roles      = ["restate/AccountAdmin"]
}

# Grant a directory group read-only access to the same account. Changing user_id, group_id,
# account_id, or organization_members replaces the binding; changing roles updates it in place.
resource "restate_cloud_account_role_binding" "group" {
  account_id = var.account_id
  group_id   = "grp_1a2b3c"
  roles      = ["restate/AccountReadOnly"]
}

# Default account roles for every member of the organization on one account.
resource "restate_cloud_account_role_binding" "organization_members" {
  account_id           = var.account_id
  organization_members = true
  roles                = ["restate/AccountOperator"]
}
