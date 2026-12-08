output "current_tunnel_name" {
  value = local.tunnel_names[var.service_version]
}

output "current_deployment_uri" {
  value = local.deployment_uris[var.service_version]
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
