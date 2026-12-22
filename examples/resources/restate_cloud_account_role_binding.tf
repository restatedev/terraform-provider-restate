# Account-scoped Restate Cloud RBAC role bindings. Managing them needs an organization API key with
# role rst:role::OrganizationManagementAccess; an account-scoped ManagementApiAccess key cannot read
# the organization directory or change role bindings.

# Grant one user an account role on one account.
resource "restate_cloud_account_role_binding" "user" {
  account_id = "acc_1a2b3c"
  user_id    = "usr_1a2b3c"
  roles      = ["restate/AccountAdmin"]
}

# Grant a directory group read-only access to the same account. Changing user_id, group_id,
# account_id, or organization_members replaces the binding; changing roles updates it in place.
resource "restate_cloud_account_role_binding" "group" {
  account_id = "acc_1a2b3c"
  group_id   = "grp_1a2b3c"
  roles      = ["restate/AccountReadOnly"]
}
