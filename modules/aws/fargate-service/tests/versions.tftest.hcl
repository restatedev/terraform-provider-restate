mock_provider "aws" {}
mock_provider "http" {}

variables {
  name               = "checkout"
  service_version    = "v3"
  cluster_arn        = "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"
  subnet_ids         = ["subnet-1"]
  security_group_ids = ["sg-1"]
  container_name     = "app"
  container_definitions = jsonencode([
    { name = "app", image = "example/app:1", essential = true, environment = [{ name = "LOG", value = "info" }] },
    { name = "sidecar", image = "example/sidecar:1", essential = false },
  ])
  cpu                      = 512
  memory                   = 1024
  execution_role_arn       = "arn:aws:iam::111111111111:role/exec"
  desired_count            = 3
  superseded_desired_count = 1
  restate_admin_token      = "key_test"
  restate_cloud = {
    environment_id     = "env_201abc"
    region             = "eu"
    signing_public_key = "publickeyv1_test"
  }
}

override_data {
  target = data.http.deployments
  values = { status_code = 200, response_body = "{\"deployments\":[]}" }
}

override_data {
  target = data.http.usage
  values = { status_code = 200, response_body = "{\"rows\":[]}" }
}

run "first_version" {
  command = plan

  assert {
    condition     = keys(aws_ecs_service.version) == ["v3"]
    error_message = "Only the current version should exist."
  }
  assert {
    condition     = aws_ecs_service.version["v3"].name == "checkout-v3" && aws_ecs_service.version["v3"].desired_count == 3
    error_message = "The current version should run desired_count tasks under its tunnel name."
  }
  assert {
    condition     = output.current_deployment_uri == "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v3/http/in-process/9080/"
    error_message = "Unexpected deployment URI: ${output.current_deployment_uri}"
  }
  assert {
    condition     = aws_ecs_task_definition.current.family == "checkout-v3"
    error_message = "Each version should get its own task definition family."
  }
  assert {
    condition = (
      { for e in jsondecode(aws_ecs_task_definition.current.container_definitions)[0].environment : e.name => e.value }
      == {
        LOG                               = "info"
        RESTATE_INPROC_TUNNEL_NAME        = "checkout-v3"
        RESTATE_INPROC_ENVIRONMENT_ID     = "env_201abc"
        RESTATE_INPROC_CLOUD_REGION       = "eu"
        RESTATE_INPROC_SIGNING_PUBLIC_KEY = "publickeyv1_test"
      }
    )
    error_message = "The tunnel client settings should be added to the app container, keeping its own variables."
  }
  assert {
    condition     = !can(jsondecode(aws_ecs_task_definition.current.container_definitions)[1].environment)
    error_message = "Other containers should be left alone."
  }
  assert {
    condition     = length(terraform_data.registration.triggers_replace) == 2
    error_message = "An in-place roll must not re-register the deployment."
  }
  assert {
    condition = (
      terraform_data.deployment["v3"].input.service_name == "checkout"
      && terraform_data.deployment["v3"].input.service_version == "v3"
      && terraform_data.deployment["v3"].input.cluster_arn == var.cluster_arn
    )
    error_message = "Deregistration must find the version by the metadata it was registered with."
  }
}

run "byoc_proxy_and_null_environment" {
  command = plan

  variables {
    proxy_base_url        = "https://proxy.acme.byoc.example/"
    container_definitions = <<-EOT
      [{"name": "app", "image": "example/app:1", "essential": true, "environment": null,
        "secrets": [{"name": "RESTATE_INPROC_AUTH_TOKEN_FILE", "valueFrom": "arn:aws:ssm:eu-central-1:111111111111:parameter/token-file"}]}]
    EOT
  }

  assert {
    condition     = output.current_deployment_uri == "https://proxy.acme.byoc.example:9080/201abc/checkout-v3/http/in-process/9080/"
    error_message = "A BYOC proxy URL should get the default port and the environment slug: ${output.current_deployment_uri}"
  }
  assert {
    condition     = length(jsondecode(aws_ecs_task_definition.current.container_definitions)[0].environment) == 4
    error_message = "A null environment should be treated as empty, and the caller may set the tunnel client's other variables."
  }
}

run "rejects_preset_tunnel_variables" {
  command = plan

  variables {
    container_definitions = <<-EOT
      [{"name": "app", "image": "example/app:1", "secrets": [{"name": "RESTATE_INPROC_TUNNEL_NAME", "valueFrom": "arn:aws:ssm:eu-central-1:111111111111:parameter/x"}]}]
    EOT
  }

  expect_failures = [aws_ecs_task_definition.current]
}

run "rejects_region_urls_and_bad_keys" {
  command = plan

  variables {
    restate_cloud = {
      environment_id     = "env_201abc"
      region             = "https://eu.restate.cloud"
      signing_public_key = "key_123"
    }
    proxy_base_url = "https://proxy.example.com:9080/201abc"
  }

  expect_failures = [var.restate_cloud, var.proxy_base_url]
}

run "previous_version_serving_older_draining_oldest_drained" {
  command = plan

  override_data {
    target = data.http.deployments
    values = {
      status_code = 200
      # Only dp_v0 to dp_v2 are this instance's versions. dp_rc is version 1 of checkout-rc, whose tunnel name starts
      # with ours. dp_cluster is this name in another cluster, dp_manual and dp_null were registered by hand, and
      # dp_lambda has no URI at all.
      response_body = <<-EOT
        {"deployments": [
          {"id": "dp_v0", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v0/http/in-process/9080/", "metadata": {"restate.dev/fargate-service": "checkout", "restate.dev/fargate-version": "v0", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"}},
          {"id": "dp_v1", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v1/http/in-process/9080/", "metadata": {"restate.dev/fargate-service": "checkout", "restate.dev/fargate-version": "v1", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"}},
          {"id": "dp_v2", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v2/http/in-process/9080", "metadata": {"restate.dev/fargate-service": "checkout", "restate.dev/fargate-version": "v2", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"}},
          {"id": "dp_rc", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-rc-1/http/in-process/9080/", "metadata": {"restate.dev/fargate-service": "checkout-rc", "restate.dev/fargate-version": "1", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"}},
          {"id": "dp_cluster", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v4/http/in-process/9080/", "metadata": {"restate.dev/fargate-service": "checkout", "restate.dev/fargate-version": "v4", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/other"}},
          {"id": "dp_manual", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v5/http/in-process/9080/"},
          {"id": "dp_null", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v6/http/in-process/9080/", "metadata": null},
          {"id": "dp_lambda", "arn": "arn:aws:lambda:eu-central-1:111111111111:function:checkout:1"}
        ]}
      EOT
    }
  }
  override_data {
    target = data.http.usage
    values = {
      status_code   = 200
      response_body = <<-EOT
        {"rows": [
          {"deployment_id": "dp_v0", "latest": false, "pinned": 0},
          {"deployment_id": "dp_v1", "latest": false, "pinned": 4},
          {"deployment_id": "dp_v2", "latest": true, "pinned": 0},
          {"deployment_id": "dp_rc", "latest": true, "pinned": 9},
          {"deployment_id": "dp_cluster", "latest": true, "pinned": 2},
          {"deployment_id": "dp_manual", "latest": true, "pinned": 1}
        ]}
      EOT
    }
  }
  # ECS rolled v1 back to revision 1 after a failed revision 2, which is still the family's newest.
  override_data {
    target = data.aws_ecs_service.superseded["v1"]
    values = { task_definition = "arn:aws:ecs:eu-central-1:111111111111:task-definition/checkout-v1:1" }
  }

  assert {
    condition     = output.versions["v2"].role == "serving" && aws_ecs_service.version["v2"].desired_count == 3
    error_message = "The previous version stays at full capacity until its successor is registered."
  }
  assert {
    condition     = output.versions["v1"].role == "draining" && aws_ecs_service.version["v1"].desired_count == 1
    error_message = "A superseded version with pinned invocations scales down but stays."
  }
  assert {
    condition     = keys(aws_ecs_service.version) == ["v1", "v2", "v3"]
    error_message = "The drained v0 should be removed, and deployments of other names, clusters or hand registrations ignored."
  }
  assert {
    condition     = aws_ecs_service.version["v1"].task_definition == "arn:aws:ecs:eu-central-1:111111111111:task-definition/checkout-v1:1"
    error_message = "A superseded version keeps the revision its ECS service runs, not the family's newest."
  }
  assert {
    condition     = !aws_ecs_service.version["v1"].wait_for_steady_state && aws_ecs_service.version["v3"].wait_for_steady_state
    error_message = "Only the current version should block the apply until steady."
  }
}

run "version_still_latest_for_a_service_it_alone_has" {
  command = plan

  override_data {
    target = data.http.deployments
    values = {
      status_code   = 200
      response_body = <<-EOT
        {"deployments": [
          {"id": "dp_v1", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v1/http/in-process/9080/", "metadata": {"restate.dev/fargate-service": "checkout", "restate.dev/fargate-version": "v1", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"}}
        ]}
      EOT
    }
  }
  override_data {
    target = data.http.usage
    values = { status_code = 200, response_body = "{\"rows\": [{\"deployment_id\": \"dp_v1\", \"latest\": true, \"pinned\": 0}]}" }
  }

  assert {
    condition     = output.versions["v1"].role == "serving"
    error_message = "A version that is still the latest for some service must keep serving, pinned or not."
  }
}

run "restate_unreachable_fails_the_plan" {
  command = plan

  override_data {
    target = data.http.deployments
    values = { status_code = 401, response_body = "unauthorized" }
  }

  expect_failures = [data.http.deployments]
}

run "rollback_to_superseded_version_promotes" {
  command = plan

  variables {
    service_version = "v1"
  }

  override_data {
    target = data.http.deployments
    values = {
      status_code   = 200
      response_body = <<-EOT
        {"deployments": [
          {"id": "dp_v1", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v1/http/in-process/9080/", "metadata": {"restate.dev/fargate-service": "checkout", "restate.dev/fargate-version": "v1", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"}},
          {"id": "dp_v2", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v2/http/in-process/9080/", "metadata": {"restate.dev/fargate-service": "checkout", "restate.dev/fargate-version": "v2", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"}}
        ]}
      EOT
    }
  }
  override_data {
    target = data.http.usage
    values = {
      status_code   = 200
      response_body = <<-EOT
        {"rows": [
          {"deployment_id": "dp_v1", "latest": false, "pinned": 1},
          {"deployment_id": "dp_v2", "latest": true, "pinned": 0}
        ]}
      EOT
    }
  }

  assert {
    condition     = output.promoted && output.versions["v1"].role == "current" && output.versions["v2"].role == "serving"
    error_message = "Going back to v1 while v2 holds latest is a rollback: v1 is promoted, v2 keeps serving until the next apply."
  }
}

run "rejects_promoting_when_external_deployment_is_latest" {
  command = plan

  variables {
    service_version = "v1"
  }

  override_data {
    target = data.http.deployments
    values = {
      status_code   = 200
      response_body = <<-EOT
        {"deployments": [
          {"id": "dp_v1", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v1/http/in-process/9080/", "metadata": {"restate.dev/fargate-service": "checkout", "restate.dev/fargate-version": "v1", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"}}
        ]}
      EOT
    }
  }
  override_data {
    target = data.http.usage
    values = {
      status_code   = 200
      response_body = "{\"rows\": [{\"deployment_id\": \"dp_v1\", \"latest\": false, \"pinned\": 0}, {\"deployment_id\": \"dp_someone_else\", \"latest\": true, \"pinned\": 0}]}"
    }
  }

  expect_failures = [aws_ecs_task_definition.current]
}

run "derived_version" {
  command = plan

  variables {
    service_version = null
  }

  assert {
    condition     = can(regex("^[0-9a-f]{12}$", output.current_version)) && output.current_tunnel_name == "checkout-${output.current_version}"
    error_message = "Without service_version, the key should be a 12-character hex hash: ${output.current_version}"
  }
  assert {
    condition     = !output.promoted
    error_message = "A first version is registered, not promoted."
  }
}

run "derived_version_ignores_scaling_tags_and_formatting" {
  command = plan

  variables {
    service_version          = null
    desired_count            = 5
    superseded_desired_count = 2
    tags                     = { team = "payments" }
    enable_execute_command   = true
    # The same definitions as the file's variables block, written as differently formatted JSON.
    container_definitions = <<-EOT
      [ {"essential": true, "name": "app", "image": "example/app:1",
         "environment": [{"value": "info", "name": "LOG"}]},
        {"image": "example/sidecar:1", "name": "sidecar", "essential": false} ]
    EOT
  }

  assert {
    condition     = output.current_version == run.derived_version.current_version
    error_message = "Scaling, tags, exec access and JSON formatting must not cut a new version."
  }
}

run "derived_version_changes_with_image" {
  command = plan

  variables {
    service_version = null
    container_definitions = jsonencode([
      { name = "app", image = "example/app:2", essential = true, environment = [{ name = "LOG", value = "info" }] },
      { name = "sidecar", image = "example/sidecar:1", essential = false },
    ])
  }

  assert {
    condition     = output.current_version != run.derived_version.current_version
    error_message = "A new image must cut a new version."
  }
}

run "derived_version_changes_with_task_size" {
  command = plan

  variables {
    service_version = null
    cpu             = 1024
  }

  assert {
    condition     = output.current_version != run.derived_version.current_version
    error_message = "A new task size must cut a new version."
  }
}

run "derived_version_changes_with_container_name" {
  command = plan

  variables {
    service_version = null
    container_name  = "sidecar"
  }

  assert {
    condition     = output.current_version != run.derived_version.current_version
    error_message = "Moving the tunnel client to another container must cut a new version."
  }
}

run "derived_version_changes_with_proxy" {
  command = plan

  variables {
    service_version = null
    proxy_base_url  = "https://proxy.acme.byoc.example:9080"
  }

  assert {
    condition     = output.current_version != run.derived_version.current_version
    error_message = "A new proxy URL changes the deployment URL, so it must cut a new version."
  }
}

run "rejects_invalid_version_keys" {
  command = plan

  variables {
    service_version = "v3--x"
  }

  expect_failures = [var.service_version]
}

run "rc_1_of_checkout_is_not_version_1_of_checkout_rc" {
  command = plan

  variables {
    service_version = "rc-1"
  }

  override_data {
    target = data.http.deployments
    values = {
      status_code   = 200
      response_body = <<-EOT
        {"deployments": [
          {"id": "dp_rc", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-rc-1/http/in-process/9080/", "metadata": {"restate.dev/fargate-service": "checkout-rc", "restate.dev/fargate-version": "1", "restate.dev/fargate-cluster": "arn:aws:ecs:eu-central-1:111111111111:cluster/restate"}}
        ]}
      EOT
    }
  }
  override_data {
    target = data.http.usage
    values = { status_code = 200, response_body = "{\"rows\": [{\"deployment_id\": \"dp_rc\", \"latest\": true, \"pinned\": 0}]}" }
  }

  expect_failures = [aws_ecs_task_definition.current]
}

run "deployment_registered_by_hand_at_the_current_url" {
  command = plan

  override_data {
    target = data.http.deployments
    values = {
      status_code   = 200
      response_body = <<-EOT
        {"deployments": [
          {"id": "dp_manual", "uri": "https://tunnel.eu.restate.cloud:9080/201abc/checkout-v3/http/in-process/9080/"}
        ]}
      EOT
    }
  }

  expect_failures = [aws_ecs_task_definition.current]
}
