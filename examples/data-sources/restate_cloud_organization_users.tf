# List every user in the organization, sorted by email then ID so indexing is deterministic.

data "restate_cloud_organization_users" "all" {}

output "user_emails" {
  value = [for user in data.restate_cloud_organization_users.all.users : user.email]
}

output "user_ids_by_email" {
  value = { for user in data.restate_cloud_organization_users.all.users : user.email => user.id }
}
