# aws/fargate-service

Runs a Restate service on ECS Fargate as a rotating set of versions, reached by Restate Cloud or BYOC through the
in-process tunnel. It is the Terraform counterpart of the `RestateFargateService` CDK construct, without the load
balancer: each version connects outbound under its own tunnel name, so it needs no inbound ports, target groups or
certificates.

## How versions work

Each version is one ECS service, `<name>-<version>`, connected under the same tunnel name and registered as one
Restate deployment. The version key decides when a change cuts a new version and when it rolls the current one in
place. There are two ways to set it.

| Mode | When to use it | What cuts a new version |
| --- | --- | --- |
| Leave `service_version` unset (default) | The image holds the Restate service and little else, pinned by digest | Any change to what the tasks run: the container definitions (image included), task size, roles, CPU architecture, or the Restate environment and URLs. The key is a 12-character hash of these. Scaling, tags, networking and exec access do not count. |
| Set `service_version` to a hash of the Restate handler sources | One image ships the handlers with much else, as in a monorepo, and changes many times a day | Only a change to the handler sources. Every other image change rolls the current version in place. |

The second mode suits images that change often for reasons unrelated to Restate. Compute the key in CI or with
`fileset`, as the example shows, so that it follows the code and nobody has to decide when to bump it.

| On apply | What happens |
| --- | --- |
| New version key | A new ECS service starts under a new tunnel name and is registered as a new Restate deployment. New invocations go to it. Older versions keep running for the invocations pinned to them. |
| Same key, other changes | The current ECS service rolls in place. The Restate deployment stays as registered, so in-flight invocations continue on the new tasks: the change must keep journaled steps compatible. |
| A key that is still registered but superseded (A, then B, then A again) | A rollback. Restate promotes A's deployment to latest again, keeping its deployment ID and every invocation pinned to it, and B drains like any superseded version. |

Rolling back registers A again with Restate's `force` flag. It is the only way to make an existing deployment the
latest again, and it skips Restate's compatibility checks, which is what reversing a change needs. If a version
outside this module holds the latest deployment of the services instead, the plan fails rather than take them back.
The `restate-operator` handles rollbacks the same way, with the same limitation: a version counts as the latest if it
is the latest deployment of any one of its services. If `v1` exposed services A and B and `v2` dropped B, `v1` stays the
latest for B, so going back to `v1` finds it already latest and does not promote it for A.

With a fixed `service_version`, change the key when a change would break in-flight invocations, for example by
reordering `ctx.run`, sleeps, state access or awakeables, or by removing a handler. Change it too when you add a
handler or upgrade the SDK to a new service protocol version: an in-place roll does not tell Restate about either.
`breaking` only applies to new versions.

## Pruning

The module registers each deployment with this metadata, and finds its versions in Restate by it:

| Key | Value |
| --- | --- |
| `restate.dev/fargate-service` | `name` |
| `restate.dev/fargate-version` | the version key |
| `restate.dev/fargate-cluster` | `cluster_arn` |

Deployments without these keys, or with another name or cluster, are left alone. Every plan asks Restate which of
this module's deployments still matter, and keeps only those:

| Version state in Restate | ECS service |
| --- | --- |
| Current version | `desired_count` tasks |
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
  source = "git::https://github.com/restatedev/terraform-provider-restate.git//modules/aws/fargate-service?ref=<commit>"

  name = "checkout"
  # service_version unset: each change to the task settings cuts a version. See "How versions work".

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
  read back from ECS, so a circuit-breaker rollback is respected. Each version has its own family, `<name>-<version>`.
- To destroy the whole module, apply `force_destroy = true` first, then destroy. Without it the apply-time check
  refuses to deregister the current version, which is still the latest for its services. With it, every version's
  deployment is force-deleted, including any with invocations in flight.
  Deleting the `module` block instead skips deregistration (Terraform drops destroy provisioners with the
  configuration), so run `terraform destroy -target=module.<name>` first.
- Changing `name` or `cluster_arn` replaces every version's ECS service, superseded ones included, and so does adding
  or removing `capacity_provider_strategy` (it switches the services between a launch type and capacity providers).
  Treat these as fixed. To move to a new cluster, add a second module instance with a different `name` and let the
  first drain. Two instances in one environment must not share a `name`, even in different clusters, because their
  tunnel names would collide.
- Names and version keys join with a single hyphen, so `checkout` at version `rc-1` and `checkout-rc` at version `1`
  both get the tunnel name and ECS service `checkout-rc-1`. The plan fails if Restate already has a deployment at the
  current version's URL that another instance registered, or that was registered by hand. Avoid names that are a
  prefix of another instance's name followed by a hyphen.
- Every plan reads each kept version's ECS service. If one is deleted outside Terraform, plans fail until you
  deregister that version's deployment from Restate by hand.
- Deregistration uses the admin key stored by the last apply. To rotate it, apply the new key in a run that removes no
  version, and revoke the old key afterwards.
- `desired_count` is managed by Terraform. Application Auto Scaling on these services is not supported yet.

## Planned move to provider resources

The module calls the Admin API directly, through `data "http"` and the scripts, because the provider cannot yet do
two things it needs. Once it can, the module will use the provider and drop `curl`, `jq` and its own admin
credentials:

| The module needs | Provider gap |
| --- | --- |
| Which deployments are still the latest for a service, and how many invocations are pinned to each | A typed list data source over deployments with those two fields |
| Deleting a deployment only while it is drained | A `restate_deployment` option that refuses destroy while the deployment is the latest for a service or has pinned invocations |
