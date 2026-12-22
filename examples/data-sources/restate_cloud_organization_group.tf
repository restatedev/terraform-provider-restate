# Look up one directory group by exact name. Only ACTIVE groups match by default; archived groups are
# surfaced in the error when a name only exists as ARCHIVED. Needs an organization API key with role
# rst:role::OrganizationManagementAccess.

data "restate_cloud_organization_group" "platform" {
  name             = "platform"
  include_archived = false
}

output "platform_group_id" {
  value = data.restate_cloud_organization_group.platform.id
}

# Bind a role to the looked-up group. Referencing the data source creates a natural dependency.
resource "restate_cloud_role_binding" "platform" {
  group_id = data.restate_cloud_organization_group.platform.id
  roles    = ["restate/AccountReadOnly"]
}
