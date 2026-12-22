# Look up one user in the organization by email address. Zero matches and ambiguous emails are errors
# that list candidate IDs. Needs an organization API key with role
# rst:role::OrganizationManagementAccess.

data "restate_cloud_organization_user" "alice" {
  email = "alice@example.com"
}

output "alice_user_id" {
  value = data.restate_cloud_organization_user.alice.id
}

resource "restate_cloud_role_binding" "alice" {
  user_id = data.restate_cloud_organization_user.alice.id
  roles   = ["restate/AccountAdmin"]
}
