# A Restate service on an existing ECS cluster, reached by Restate Cloud through the in-process tunnel. The service's
# entry point passes the tunnel API key itself and leaves the rest to the RESTATE_INPROC_* variables the module sets:
#
#   connectTunnel({ services: [checkout], authToken: process.env.RESTATE_TUNNEL_API_KEY! });

terraform {
  required_providers {
    aws = { source = "hashicorp/aws" }
  }
}

variable "image" {
  description = "Image to run, pinned by digest. A new digest under the same version key rolls the current version in place."
  type        = string
}

variable "cluster_arn" { type = string }
variable "subnet_ids" { type = list(string) }
variable "security_group_ids" { type = list(string) }
variable "execution_role_arn" { type = string }
variable "task_role_arn" { type = string }

variable "aws_region" { type = string }

variable "restate_environment_id" { type = string }
variable "restate_region" {
  description = "The label in the environment's tunnel server host name: DescribeEnvironment's tunnelSrv is tunnel.<label>.restate.cloud."
  type        = string
}
variable "restate_signing_public_key" { type = string }

variable "restate_proxy_base_url" {
  description = "BYOC only: DescribeEnvironment's proxyBaseUrl. Restate Cloud environments leave it unset."
  type        = string
  default     = null
}

variable "restate_admin_api_key" {
  type      = string
  sensitive = true
}

variable "tunnel_api_key_secret_arn" {
  description = "Secrets Manager secret holding the tunnel's Restate API key. The execution role must be able to read it."
  type        = string
}

module "checkout" {
  source = "../.."

  name = "checkout"

  # service_version is unset, so the module derives the version key from the task settings: every new image digest
  # cuts a new version, and setting the image back to an earlier, still-registered digest rolls back to it.
  #
  # When the image also carries much besides the Restate handlers, key versions on the handler sources instead, so
  # only handler changes cut one and every other image change rolls the current version in place:
  #
  #   service_version = substr(sha256(join("", [
  #     for f in sort(fileset("${path.module}/src/restate", "**")) : filesha256("${path.module}/src/restate/${f}")
  #   ])), 0, 12)

  cluster_arn        = var.cluster_arn
  subnet_ids         = var.subnet_ids
  security_group_ids = var.security_group_ids

  container_name = "app"
  container_definitions = jsonencode([{
    name      = "app"
    image     = var.image
    essential = true
    secrets   = [{ name = "RESTATE_TUNNEL_API_KEY", valueFrom = var.tunnel_api_key_secret_arn }]
    # Leaves the tunnel client time to drain in-flight requests when ECS stops a task.
    stopTimeout = 120
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        awslogs-group         = "/ecs/checkout"
        awslogs-region        = var.aws_region
        awslogs-stream-prefix = "checkout"
        awslogs-create-group  = "true"
      }
    }
  }])
  cpu                = 512
  memory             = 1024
  execution_role_arn = var.execution_role_arn
  task_role_arn      = var.task_role_arn

  desired_count            = 2
  superseded_desired_count = 1

  restate_cloud = {
    environment_id     = var.restate_environment_id
    region             = var.restate_region
    signing_public_key = var.restate_signing_public_key
  }
  proxy_base_url      = var.restate_proxy_base_url
  restate_admin_token = var.restate_admin_api_key
}

output "versions" {
  value = module.checkout.versions
}
