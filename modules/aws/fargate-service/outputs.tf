output "current_tunnel_name" {
  value = local.tunnel_names[local.current_version]
}

output "current_deployment_uri" {
  value = local.deployment_uris[local.current_version]
}

output "current_task_definition_arn" {
  value = aws_ecs_task_definition.current.arn
}

output "versions" {
  description = "Every version this apply keeps, with its role: current, serving (still the latest for a service) or draining."
  value = {
    for version, role in local.roles : version => {
      role        = role
      ecs_service = aws_ecs_service.version[version].name
      tunnel_name = local.tunnel_names[version]
    }
  }
}

output "current_version" {
  description = "The version key of this apply: service_version, or the hash derived from the task settings when it is unset."
  value       = local.current_version
}

output "promoted" {
  description = "Whether this apply rolls back to a version that was still registered, promoting it to latest again."
  value       = local.promote
}
