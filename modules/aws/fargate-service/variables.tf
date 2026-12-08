variable "name" {
  description = "Name shared by every version: the ECS service and task definition family prefix, and the tunnel name prefix."
  type        = string

  validation {
    condition     = can(regex("^[a-z0-9]+(-[a-z0-9]+)*$", var.name))
    error_message = "name must be lowercase letters, digits and single hyphens, so tunnel names stay DNS friendly and parse unambiguously."
  }
}

variable "service_version" {
  description = <<-EOT
    The version key. Changing it cuts a new version: a new ECS service under a new tunnel name, registered with Restate
    as a new deployment, while older versions keep serving the invocations pinned to them. Changing anything else
    (the image, say) under the same key rolls the current version's ECS service in place.

    Leave it unset to derive the key from what the tasks run: a 12-character hash of the container definitions, the
    task size and roles, and the Restate environment and URLs. Every new image digest then cuts a new version. Set it
    when one image carries more than the Restate handlers, for example to a hash of the handler sources, so only
    handler changes cut a version.

    Setting it back to a version that is still registered rolls back to it: Restate promotes that deployment to latest
    again, keeping its deployment ID and the invocations pinned to it.
  EOT
  type        = string
  default     = null

  validation {
    condition     = var.service_version == null || can(regex("^[a-z0-9]+(-[a-z0-9]+)*$", var.service_version))
    error_message = "service_version must be lowercase letters, digits and single hyphens."
  }
}

variable "cluster_arn" {
  description = "ECS cluster that runs every version."
  type        = string
}

variable "subnet_ids" {
  description = "Subnets for the tasks. They need outbound access to the Restate tunnel servers."
  type        = list(string)
}

variable "security_group_ids" {
  description = "Security groups for the tasks. The tunnel only needs outbound access."
  type        = list(string)
}

variable "assign_public_ip" {
  type    = bool
  default = false
}

variable "container_definitions" {
  description = "Container definitions as JSON, as for aws_ecs_task_definition. The module adds the tunnel client settings to the container named by container_name."
  type        = string
}

variable "container_name" {
  description = "Container that runs the Restate SDK tunnel client."
  type        = string
}

variable "cpu" {
  type = number
}

variable "memory" {
  type = number
}

variable "execution_role_arn" {
  type = string
}

variable "task_role_arn" {
  type    = string
  default = null
}

variable "cpu_architecture" {
  type    = string
  default = "X86_64"
}

variable "desired_count" {
  description = "Tasks for the current version, and for any older version that is still the latest deployment of one of its services."
  type        = number
  default     = 1
}

variable "superseded_desired_count" {
  description = "Tasks for a version that is no longer the latest for any service but still has invocations pinned to it. Keep at least 1, so suspended invocations can resume."
  type        = number
  default     = 1

  validation {
    condition     = var.superseded_desired_count >= 1
    error_message = "superseded_desired_count must be at least 1, or suspended invocations on draining versions never resume."
  }
}

variable "capacity_provider_strategy" {
  description = "Capacity providers, for example FARGATE_SPOT. Empty means launch type FARGATE."
  type = list(object({
    capacity_provider = string
    weight            = optional(number, 1)
    base              = optional(number, 0)
  }))
  default = []
}

variable "enable_execute_command" {
  type    = bool
  default = false
}

variable "restate_cloud" {
  description = <<-EOT
    The Restate Cloud or BYOC environment: its ID (env_...), its region label, and its request signing public key. The
    region label is the one in the tunnel server's host name (DescribeEnvironment's tunnelSrv, tunnel.<region>.restate.cloud),
    which is not always the cloud provider's region ID. The module derives the admin and tunnel URLs from it, and passes
    all three to the tunnel client with the tunnel name (as RESTATE_INPROC_* variables). The tunnel API key stays with
    you: put it in an ECS secret and pass it to the tunnel client yourself.
  EOT
  type = object({
    environment_id     = string
    region             = string
    signing_public_key = string
  })

  validation {
    condition     = startswith(var.restate_cloud.environment_id, "env_")
    error_message = "restate_cloud.environment_id must be the full ID, starting with env_."
  }
  validation {
    condition     = can(regex("^[a-z0-9-]+(\\.[a-z0-9-]+)*$", var.restate_cloud.region))
    error_message = "restate_cloud.region must be the label in the tunnel server's host name, such as eu or us, not a URL."
  }
  validation {
    condition     = startswith(var.restate_cloud.signing_public_key, "publickeyv1_")
    error_message = "restate_cloud.signing_public_key must start with publickeyv1_."
  }
}

variable "restate_admin_token" {
  description = "API key with admin access to the environment. It ends up in Terraform state, like any credential a module uses."
  type        = string
  sensitive   = true
}

variable "restate_admin_url" {
  description = "Override for the admin API URL. @default https://<environment id without env_>.env.<region>.restate.cloud:9070"
  type        = string
  default     = null
}

variable "proxy_base_url" {
  description = <<-EOT
    Where Restate reaches tunnels: scheme, host and optional port, without the environment. Leave it unset for Restate
    Cloud. BYOC regions reach tunnels through their own proxy: pass the environment's proxyBaseUrl from
    DescribeEnvironment (restate_cloud_environment.proxy_base_url). The port defaults to 9080.
    @default https://tunnel.<region>.restate.cloud:9080
  EOT
  type        = string
  default     = null

  validation {
    condition     = var.proxy_base_url == null || can(regex("^https?://[^/?#]+/?$", var.proxy_base_url))
    error_message = "proxy_base_url must be a scheme, host and optional port, such as https://proxy.example.com:9080, with no path."
  }
}

variable "deployment_path" {
  description = "What follows the tunnel name in the deployment URL. The default matches the in-process tunnel clients."
  type        = string
  default     = "http/in-process/9080/"

  validation {
    condition     = length(trim(var.deployment_path, "/")) > 0
    error_message = "deployment_path must not be empty."
  }
}

variable "breaking" {
  description = "Allow a registration that breaks the services' existing schemas, such as removing a handler."
  type        = bool
  default     = false
}

variable "rediscover_in_place" {
  description = <<-EOT
    Re-discover the current version's deployment whenever its task definition changes under the same version key, so
    handlers added in place become callable. Re-discovery overwrites the deployment's schema and skips Restate's
    compatibility checks, so a handler removed in place breaks the invocations that call it. Off by default: an in-place
    roll then leaves the registration alone, and new handlers or SDK protocol upgrades need a new service_version.
    Turning it on re-discovers the current version once, on that apply.
  EOT
  type        = bool
  default     = false
}

variable "registration_timeout_seconds" {
  description = "How long registration keeps retrying while the new tasks connect their tunnels."
  type        = number
  default     = 300
}

variable "force_destroy" {
  description = <<-EOT
    Let a destroy remove versions that are still the latest for a service or have pinned invocations, which breaks those
    invocations. Pruning never needs it. Apply it as true before `terraform destroy` of the whole module: a destroy reads
    the value the last apply stored.
  EOT
  type        = bool
  default     = false
}

variable "tags" {
  type    = map(string)
  default = {}
}
