# Restate is the registry of live versions. Every plan asks it which of this module's deployments are still the latest
# for a service or still have invocations pinned to them, and keeps exactly those versions plus the current one.
# Terraform state alone cannot do this: a version must outlive the apply that superseded it until it drains.

locals {
  environment_slug = trimprefix(var.restate_cloud.environment_id, "env_")
  admin_url = trimsuffix(coalesce(
    var.restate_admin_url,
    "https://${local.environment_slug}.env.${var.restate_cloud.region}.restate.cloud:9070",
  ), "/")
  proxy_base_url = trimsuffix(coalesce(var.proxy_base_url, "https://tunnel.${var.restate_cloud.region}.restate.cloud"), "/")
  proxy_url = (
    can(regex("^https?://[^/]+:[0-9]+$", local.proxy_base_url))
    ? local.proxy_base_url
    : "${local.proxy_base_url}:9080"
  )
  admin_headers = {
    "Content-Type" = "application/json"
    Accept         = "application/json"
    Authorization  = "Bearer ${var.restate_admin_token}"
  }

  # Without a service_version, the version key is a hash of what the tasks run and where they connect, so any change to
  # those cuts a new version and nothing else does. The parsed container definitions are hashed, so reformatting the
  # JSON changes nothing.
  container_definitions = jsondecode(var.container_definitions)
  derived_version = substr(sha256(jsonencode({
    container_definitions = local.container_definitions
    container_name        = var.container_name
    cpu                   = var.cpu
    memory                = var.memory
    cpu_architecture      = var.cpu_architecture
    execution_role_arn    = var.execution_role_arn
    task_role_arn         = var.task_role_arn
    restate_cloud         = var.restate_cloud
    proxy_url             = local.proxy_url
  })), 0, 12)
  current_version = coalesce(var.service_version, local.derived_version)

  # What the in-process tunnel clients serve after the tunnel name.
  deployment_path = "http/in-process/9080/"

  # Every deployment this module registers carries this metadata, and a plan finds its versions by it. Deployments of
  # other modules or clusters, and deployments registered by hand, lack it or carry other values.
  metadata_keys = {
    service = "restate.dev/fargate-service"
    version = "restate.dev/fargate-version"
    cluster = "restate.dev/fargate-cluster"
  }
}

data "http" "deployments" {
  url             = "${local.admin_url}/deployments"
  request_headers = local.admin_headers

  lifecycle {
    postcondition {
      condition     = self.status_code == 200
      error_message = "Listing Restate deployments failed (${self.status_code}): ${self.response_body}"
    }
  }
}

# For every deployment: whether it is the latest for some service, and how many unfinished invocations are pinned to it.
data "http" "usage" {
  url             = "${local.admin_url}/query"
  method          = "POST"
  request_headers = local.admin_headers
  request_body = jsonencode({
    query = join(" ", [
      "WITH latest AS (SELECT DISTINCT deployment_id AS id FROM sys_service WHERE deployment_id IS NOT NULL),",
      "pinned AS (SELECT pinned_deployment_id AS id, COUNT(*) AS n FROM sys_invocation_status",
      "WHERE pinned_deployment_id IS NOT NULL AND status != 'completed' GROUP BY pinned_deployment_id)",
      "SELECT d.id AS deployment_id, l.id IS NOT NULL AS latest, COALESCE(p.n, 0) AS pinned",
      "FROM sys_deployment d LEFT JOIN latest l ON d.id = l.id LEFT JOIN pinned p ON d.id = p.id",
    ])
  })

  lifecycle {
    postcondition {
      condition     = self.status_code == 200
      error_message = "Restate admin query failed (${self.status_code}): ${self.response_body}"
    }
  }
}

locals {
  deployments = [
    for deployment in jsondecode(data.http.deployments.response_body).deployments : {
      id       = deployment.id
      uri      = trimsuffix(try(deployment.uri, ""), "/")
      metadata = try(deployment.metadata, null) == null ? {} : deployment.metadata
    }
  ]
  deployment_ids_by_version = {
    for deployment in local.deployments :
    deployment.metadata[local.metadata_keys.version] => deployment.id...
    if(
      lookup(deployment.metadata, local.metadata_keys.service, null) == var.name
      && lookup(deployment.metadata, local.metadata_keys.cluster, null) == var.cluster_arn
      && lookup(deployment.metadata, local.metadata_keys.version, null) != null
    )
  }
  usage_by_deployment = { for row in jsondecode(data.http.usage.response_body).rows : row.deployment_id => row }

  registered_versions = {
    for version, ids in local.deployment_ids_by_version : version => {
      latest = anytrue([for id in ids : tobool(try(local.usage_by_deployment[id].latest, false))])
      pinned = sum(concat([0], [for id in ids : tonumber(try(local.usage_by_deployment[id].pinned, 0))]))
    }
  }

  # A current version that is registered but no longer the latest is a rollback (A, B, then A again) when another of
  # this module's versions holds latest: registration promotes it back. When none does, something outside this module
  # took the services over, and the precondition on the task definition refuses rather than fight it.
  current_registration = lookup(local.registered_versions, local.current_version, null)
  another_version_is_latest = anytrue([
    for version, state in local.registered_versions : state.latest if version != local.current_version
  ])
  promote = local.current_registration != null && !try(local.current_registration.latest, true) && local.another_version_is_latest

  # current: this apply's version. serving: an older version that is still the latest deployment of some service, which
  # includes the previous version during the apply that registers its successor. draining: no longer latest anywhere,
  # but invocations are pinned to it. A version that is none of these is removed.
  roles = merge(
    {
      for version, state in local.registered_versions :
      version => state.latest ? "serving" : "draining"
      if state.latest || state.pinned > 0
    },
    { (local.current_version) = "current" },
  )
  superseded = { for version, role in local.roles : version => role if role != "current" }

  tunnel_names = { for version in keys(local.roles) : version => "${var.name}-${version}" }
  deployment_uris = {
    for version, tunnel in local.tunnel_names :
    version => "${local.proxy_url}/${local.environment_slug}/${tunnel}/${local.deployment_path}"
  }
  current_metadata = {
    (local.metadata_keys.service) = var.name
    (local.metadata_keys.version) = local.current_version
    (local.metadata_keys.cluster) = var.cluster_arn
  }

  # name "checkout" with version "rc-1" and name "checkout-rc" with version "1" share the tunnel name checkout-rc-1. A
  # deployment at the current version's URL that is not this version's is such a collision, or one registered by hand.
  foreign_deployments_at_current_uri = [
    for deployment in local.deployments : deployment.id
    if deployment.uri == trimsuffix(local.deployment_uris[local.current_version], "/") && !alltrue([
      for key, value in local.current_metadata : lookup(deployment.metadata, key, null) == value
    ])
  ]

  # The tunnel client settings the module owns. Callers may still set the client's other variables, such as
  # RESTATE_INPROC_AUTH_TOKEN_FILE.
  tunnel_client_environment = [
    { name = "RESTATE_INPROC_TUNNEL_NAME", value = local.tunnel_names[local.current_version] },
    { name = "RESTATE_INPROC_ENVIRONMENT_ID", value = var.restate_cloud.environment_id },
    { name = "RESTATE_INPROC_CLOUD_REGION", value = var.restate_cloud.region },
    { name = "RESTATE_INPROC_SIGNING_PUBLIC_KEY", value = var.restate_cloud.signing_public_key },
  ]
  caller_set_tunnel_client_variables = setintersection(
    toset(flatten([
      for container in local.container_definitions : [
        for variable in concat(
          try(container.environment, null) == null ? [] : container.environment,
          try(container.secrets, null) == null ? [] : container.secrets,
        ) : variable.name
      ] if container.name == var.container_name
    ])),
    toset([for variable in local.tunnel_client_environment : variable.name]),
  )
  current_container_definitions = [
    for container in local.container_definitions : merge(container, {
      for key, value in {
        environment = concat(try(container.environment, null) == null ? [] : container.environment, local.tunnel_client_environment)
      } : key => value if container.name == var.container_name
    })
  ]

  common_tags = merge(var.tags, { "restate:service" = var.name })
}

# One family per version. Revisions are never deregistered, so a superseded version can keep running the revision its
# ECS service runs today, which is read back from the service itself (after a circuit-breaker rollback it is not the
# family's newest revision).
resource "aws_ecs_task_definition" "current" {
  family                   = local.tunnel_names[local.current_version]
  container_definitions    = jsonencode(local.current_container_definitions)
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = var.cpu
  memory                   = var.memory
  execution_role_arn       = var.execution_role_arn
  task_role_arn            = var.task_role_arn
  skip_destroy             = true

  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = var.cpu_architecture
  }

  tags = merge(local.common_tags, { "restate:version" = local.current_version })

  lifecycle {
    precondition {
      condition     = try(local.registered_versions[local.current_version].latest, true) || local.another_version_is_latest
      error_message = "Version ${local.current_version} is registered but superseded, and none of this module's versions is the latest deployment of its services, so another deployment outside this module serves them. Refusing to take them back."
    }
    precondition {
      condition     = length(local.foreign_deployments_at_current_uri) == 0
      error_message = "Restate already has ${join(", ", local.foreign_deployments_at_current_uri)} at ${local.deployment_uris[local.current_version]}, and it is not version ${local.current_version} of ${var.name} in this cluster. Another module whose name and version join to the same tunnel name, or a manual registration, owns it. Choose another name or service_version."
    }
    precondition {
      condition     = contains([for c in local.container_definitions : c.name], var.container_name)
      error_message = "container_definitions has no container named ${var.container_name}."
    }
    precondition {
      condition     = length(local.caller_set_tunnel_client_variables) == 0
      error_message = "Container ${var.container_name} sets ${join(", ", sort(local.caller_set_tunnel_client_variables))} itself. The module sets them; remove them from container_definitions."
    }
  }
}

data "aws_ecs_service" "superseded" {
  for_each     = local.superseded
  cluster_arn  = var.cluster_arn
  service_name = local.tunnel_names[each.key]
}

resource "aws_ecs_service" "version" {
  for_each = local.roles

  name    = local.tunnel_names[each.key]
  cluster = var.cluster_arn
  task_definition = (
    each.value == "current"
    ? aws_ecs_task_definition.current.arn
    : data.aws_ecs_service.superseded[each.key].task_definition
  )
  desired_count          = each.value == "draining" ? var.superseded_desired_count : var.desired_count
  launch_type            = length(var.capacity_provider_strategy) == 0 ? "FARGATE" : null
  enable_execute_command = var.enable_execute_command
  propagate_tags         = "SERVICE"
  wait_for_steady_state  = each.value == "current"

  dynamic "capacity_provider_strategy" {
    for_each = var.capacity_provider_strategy
    content {
      capacity_provider = capacity_provider_strategy.value.capacity_provider
      weight            = capacity_provider_strategy.value.weight
      base              = capacity_provider_strategy.value.base
    }
  }

  network_configuration {
    subnets          = var.subnet_ids
    security_groups  = var.security_group_ids
    assign_public_ip = var.assign_public_ip
  }

  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }

  tags = merge(local.common_tags, { "restate:version" = each.key })
}

# Removing a version deregisters its deployment before its ECS service goes. Only versions that Restate reports as
# drained, or never registered, leave the plan. deregister.sh checks again at apply time and fails, keeping the ECS
# service, if the version gained pinned invocations since the plan or the plan read a different environment.
resource "terraform_data" "deployment" {
  for_each = local.roles

  # Destroy-time provisioners may only read self, so everything deregistration needs is stored here.
  input = {
    admin_url       = local.admin_url
    admin_token     = var.restate_admin_token
    force_destroy   = var.force_destroy
    service_name    = var.name
    service_version = each.key
    cluster_arn     = var.cluster_arn
    ecs_service     = aws_ecs_service.version[each.key].id
  }

  # Terraform hides a provisioner's output when its environment holds a sensitive value, which would hide why a
  # deregistration failed. The scripts never print the token.
  provisioner "local-exec" {
    when    = destroy
    command = "${path.module}/scripts/deregister.sh"
    environment = {
      RESTATE_ADMIN_URL   = self.input.admin_url
      RESTATE_ADMIN_TOKEN = nonsensitive(self.input.admin_token)
      SERVICE_NAME        = self.input.service_name
      SERVICE_VERSION     = self.input.service_version
      CLUSTER_ARN         = self.input.cluster_arn
      FORCE_DESTROY       = tostring(self.input.force_destroy)
    }
  }
}

# Registers the current version once its tasks are up, or promotes it back to latest on a rollback. A task definition
# change under the same version key leaves the registration alone. Replacing this resource never deregisters anything.
resource "terraform_data" "registration" {
  triggers_replace = [local.deployment_uris[local.current_version], local.admin_url]

  provisioner "local-exec" {
    command = "${path.module}/scripts/register.sh"
    environment = {
      RESTATE_ADMIN_URL   = local.admin_url
      RESTATE_ADMIN_TOKEN = nonsensitive(var.restate_admin_token)
      DEPLOYMENT_URI      = local.deployment_uris[local.current_version]
      METADATA            = jsonencode(local.current_metadata)
      BREAKING            = tostring(var.breaking)
      PROMOTE             = tostring(local.promote)
      TIMEOUT_SECONDS     = tostring(var.registration_timeout_seconds)
    }
  }

  depends_on = [terraform_data.deployment, aws_ecs_service.version]
}
