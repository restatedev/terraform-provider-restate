# Organization-scoped Restate Cloud RBAC role bindings. Managing them needs an organization API key
# with role rst:role::OrganizationManagementAccess; an account-scoped ManagementApiAccess key cannot
# read the organization directory or change role bindings.
provider "restate" {
  management_api_key = var.restate_cloud_organization_management_api_key
}

variable "restate_cloud_organization_management_api_key" {
  type        = string
  sensitive   = true
  description = "Organization API key with role rst:role::OrganizationManagementAccess."
}

variable "organization_id" {
  type        = string
  description = "Restate Cloud organization ID."
}

# Grant a directory group both an organization role and default account access across every current
# and future account in the organization.
resource "restate_cloud_organization_role_binding" "engineering" {
  organization_id       = var.organization_id
  group_id              = "grp_1a2b3c"
  organization_roles    = ["restate/OrganizationViewer"]
  default_account_roles = ["restate/AccountOperator"]
}

# Grant a user an organization role without granting default access to accounts.
resource "restate_cloud_organization_role_binding" "owner" {
  organization_id    = var.organization_id
  user_id            = "usr_1a2b3c"
  organization_roles = ["restate/OrganizationOwner"]
}
