# List every directory group in the organization. The order is deterministic: ACTIVE before
# ARCHIVED, then name, then ID. Archived groups are included by default; set include_archived = false
# to list ACTIVE groups only.

data "restate_cloud_organization_groups" "all" {
  include_archived = true
}

data "restate_cloud_organization_groups" "active" {
  include_archived = false
}

output "group_ids" {
  value = [for group in data.restate_cloud_organization_groups.all.groups : group.id]
}

output "active_group_names" {
  value = [for group in data.restate_cloud_organization_groups.active.groups : group.name]
}
