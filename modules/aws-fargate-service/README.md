# restate-fargate-service (Terraform)

Runs a Restate service on ECS Fargate as a rotating set of versions, reached by Restate Cloud or BYOC through the
in-process tunnel. It is the Terraform counterpart of the `RestateFargateService` CDK construct, without the load
balancer: each version connects outbound under its own tunnel name, so it needs no inbound ports, target groups or
certificates.

## How versions work

You choose the version key (`service_version`). Changing it cuts a new version; changing anything else does not.

| You change | What happens on apply |
| --- | --- |
| The image or task settings, same `service_version` | The current ECS service rolls in place. The Restate deployment stays as registered. In-flight invocations continue on the new tasks, so the change must keep journaled steps compatible. |
| `service_version` | A new ECS service `<name>--<version>` starts under tunnel `<name>--<version>` and is registered as a new Restate deployment. New invocations go to it. Older versions keep running for the invocations pinned to them. |

Bump `service_version` when a change would break in-flight invocations, for example reordering `ctx.run`, sleeps,
state access or awakeables, or removing a handler. Bump it too when you add a handler or upgrade the SDK to a new
service protocol version: an in-place roll does not tell Restate about either.

`rediscover_in_place = true` makes every in-place roll re-discover the deployment, so handlers added in place become
callable. Re-discovery overwrites the deployment's schema without Restate's compatibility checks, so a handler removed
in place then breaks the invocations that call it. `breaking` only applies to new versions.

Keys cannot be reused: the plan fails if `service_version` names a version a newer one has superseded. To roll back,
release the old code under a new key. The example shows two ways to derive the key: a version file next to the
handlers, or a hash of the handler sources.

## Pruning

Every plan asks Restate which of this module's deployments still matter, and keeps only those:

| Version state in Restate | ECS service |
| --- | --- |
| Current `service_version` | `desired_count` tasks |
| Still the latest deployment of some service (the previous version, until its successor is registered) | `desired_count` tasks |
| Superseded, with invocations still pinned to it | `superseded_desired_count` tasks (at least 1, so suspended invocations resume) |
| Superseded with nothing pinned, or never registered | Deregistered from Restate, then deleted |

Pruning and scale-down only happen during `terraform apply`. A version that drains between applies keeps running until
the next one. A version that still serves a service the newer versions dropped stays the latest for it, and is kept.

If Restate cannot be queried, the plan fails rather than guessing. At apply time, deregistration checks Restate again
and fails, keeping the ECS service, if the version became the latest for a service or gained pinned invocations since
the plan. That covers a saved plan gone stale, and a version registered in an environment the module no longer
points at.

## Usage

See [examples/tunnel](examples/tunnel/main.tf). In short:

```hcl
module "checkout" {
  source = "git::https://github.com/restatedev/terraform-provider-restate.git//modules/aws-fargate-service?ref=<commit>"

  name            = "checkout"
  service_version = "v1"

  cluster_arn        = aws_ecs_cluster.main.arn
  subnet_ids         = var.private_subnet_ids
  security_group_ids = [aws_security_group.egress_only.id]

  container_name        = "app"
  container_definitions = jsonencode([{ name = "app", image = var.image, essential = true, secrets = [...] }])
  cpu                   = 512
  memory                = 1024
  execution_role_arn    = aws_iam_role.execution.arn

  restate_cloud = {
    environment_id     = "env_..."
    region             = "eu"            # the label in tunnel.<region>.restate.cloud (DescribeEnvironment's tunnelSrv)
    signing_public_key = "publickeyv1_..."
  }
  restate_admin_token = var.restate_admin_api_key
}
```

The module adds `RESTATE_INPROC_TUNNEL_NAME`, `RESTATE_INPROC_ENVIRONMENT_ID`, `RESTATE_INPROC_CLOUD_REGION` and
`RESTATE_INPROC_SIGNING_PUBLIC_KEY` to the named container. Pass the tunnel API key to the tunnel client yourself,
from an ECS secret:

```typescript
connectTunnel({ services: [checkout], authToken: process.env.RESTATE_TUNNEL_API_KEY! });
```

The plan fails if the container sets one of those four itself, in `environment` or `secrets`. The tunnel client's
other variables, such as `RESTATE_INPROC_AUTH_TOKEN_FILE`, stay yours to set.

`restate_cloud.region` is the label in the tunnel server's host name, which can differ from the region ID the Cloud
API reports (a dev environment in `eu-central-1` connects to `tunnel.dev.restate.cloud`). Take it from
DescribeEnvironment's `tunnelSrv`.

A BYOC region reaches tunnels through its own proxy, not through `tunnel.<region>.restate.cloud`. Set
`proxy_base_url` to the environment's `proxyBaseUrl` from DescribeEnvironment
(`restate_cloud_environment.proxy_base_url` in the provider). The module adds port 9080 if the URL has none, and the
environment path.

## Requirements

- Terraform 1.7 or later, the AWS provider 5 or later, and `curl` and `jq` where Terraform runs: registration and
  deregistration run as local scripts.
- An API key with admin access to the environment for `restate_admin_token`. It is stored in Terraform state.
- Outbound access from the task subnets to the Restate tunnel servers.

## Things to know

- Every task definition revision is kept (`skip_destroy`). A superseded version keeps the revision its ECS service runs,
  read back from ECS, so a circuit-breaker rollback is respected. Each version has its own family, `<name>--<version>`.
- To destroy the whole module, apply `force_destroy = true` first, then destroy. Without it the apply-time check
  refuses to deregister the current version, which is still the latest for its services. With it, every version's
  deployment is force-deleted, including any with invocations in flight.
  Deleting the `module` block instead skips deregistration (Terraform drops destroy provisioners with the
  configuration), so run `terraform destroy -target=module.<name>` first.
- Changing `name` or `cluster_arn` replaces every version's ECS service, superseded ones included, and so does adding
  or removing `capacity_provider_strategy` (it switches the services between a launch type and capacity providers).
  Treat these as fixed. To move to a new cluster, add a second module instance with a different `name` and let the
  first drain: the instances find their versions by name, so two instances must not share one.
- Every plan reads each kept version's ECS service. If one is deleted outside Terraform, plans fail until you
  deregister that version's deployment from Restate by hand.
- Deregistration uses the admin key stored by the last apply. To rotate it, apply the new key in a run that removes no
  version, and revoke the old key afterwards.
- `desired_count` is managed by Terraform. Application Auto Scaling on these services is not supported yet.

## Planned move to provider resources

The module calls the Admin API directly, through `data "http"` and the scripts, because the provider cannot yet do
three things it needs. Once it can, the module will use the provider and drop `curl`, `jq` and its own admin
credentials:

| The module needs | Provider gap |
| --- | --- |
| Which deployments are still the latest for a service, and how many invocations are pinned to each | A typed list data source over deployments with those two fields |
| Re-discovering the current version after an in-place roll | `restate_deployment` re-discovers only when its configuration changes, and changing `metadata` replaces (force-deletes) it |
| Deleting a deployment only while it is drained | A `restate_deployment` option that refuses destroy while the deployment is the latest for a service or has pinned invocations |
