mock_provider "azurerm" {
  mock_resource "azurerm_user_assigned_identity" {
    defaults = {
      id           = "/subscriptions/abcdef01-0000-0000-0000-000000000000/resourceGroups/rgr-x5z2y4qjmt-grant/providers/Microsoft.ManagedIdentity/userAssignedIdentities/rgr-x5z2y4qjmt-aso"
      client_id    = "66666666-6666-6666-6666-666666666666"
      principal_id = "77777777-7777-7777-7777-777777777777"
    }
  }
}

mock_provider "azuread" {
  override_data {
    target = data.azuread_client_config.current
    values = { tenant_id = "11111111-1111-1111-1111-111111111111", object_id = "22222222-2222-2222-2222-222222222222" }
  }
  mock_resource "azuread_application" {
    defaults = {
      id        = "/applications/33333333-3333-3333-3333-333333333333"
      client_id = "44444444-4444-4444-4444-444444444444"
    }
  }
  mock_resource "azuread_service_principal" {
    defaults = { object_id = "55555555-5555-5555-5555-555555555555" }
  }
}

mock_provider "restapi" {}

# What Restate Cloud answers for a new grant, as the restate provider exports it.
mock_provider "restate" {
  mock_resource "restate_cloud_region_grant" {
    defaults = {
      id              = "rgr_x5z2y4qjmt"
      owner_id        = "acc_1a2b3c4d5e"
      status          = "PENDING"
      restate_issuer  = "https://oidc.dev.restate.cloud"
      grant_subject   = "grant:rgr_x5z2y4qjmt"
      token_audience  = "api://AzureADTokenExchange"
      resource_prefix = "rgr-x5z2y4qjmt"
    }
  }
  mock_resource "restate_cloud_region_grant_confirmation" {
    defaults = { id = "rgr_x5z2y4qjmt", status = "READY" }
  }
  mock_resource "restate_cloud_byoc_region" {
    defaults = { id = "rgn_a1b2c3d4e5", status = "ACTIVE" }
  }
}

variables {
  subscription_id = "ABCDEF01-0000-0000-0000-000000000000"
  # terraform test fails an apply run whose ephemeral variable is unset, so the key is set here
  # even for the runs that do not use it.
  restate_api_key = "key_unused"
}

run "account_grant" {
  variables {
    location = "swedencentral"
    region_grant = {
      regions = {
        prod-eu = {}
        prod-us = { cloud_region = "eastus2", machine_type = "Standard_D4ps_v6", deletion_protection = false }
      }
    }
  }

  assert {
    condition = (
      restate_cloud_region_grant.this[0].owner == "ACCOUNT" &&
      restate_cloud_region_grant.this[0].cloud == "azure" && restate_cloud_region_grant.this[0].cloud_account_id == "abcdef01-0000-0000-0000-000000000000"
    )
    error_message = "The grant must name the owner, the cloud and the lower-case subscription."
  }

  assert {
    condition     = length(azurerm_resource_group.region) == 0
    error_message = "A region grant creates no resource group."
  }

  assert {
    condition     = length(azuread_application_federated_identity_credential.provider) == 0 && length(azuread_application_federated_identity_credential.region) == 0 && length(azuread_application_federated_identity_credential.grant) == 1
    error_message = "A region grant needs one federated credential and none for a region or the composition cluster."
  }

  assert {
    condition = (azuread_application_federated_identity_credential.grant[0].subject == "grant:rgr_x5z2y4qjmt"
      && azuread_application_federated_identity_credential.grant[0].issuer == "https://oidc.dev.restate.cloud"
    && azuread_application_federated_identity_credential.grant[0].audiences == tolist(["api://AzureADTokenExchange"]))
    error_message = "The credential must accept only the grant's subject from Restate's issuer with the grant's audience."
  }

  assert {
    condition     = azurerm_role_assignment.grant.role_definition_name == "Contributor" && azurerm_role_assignment.grant.scope == "/subscriptions/ABCDEF01-0000-0000-0000-000000000000"
    error_message = "The grant must be Contributor on the subscription."
  }

  # The environment identity, named after the grant's prefix
  assert {
    condition = (
      azurerm_resource_group.grant[0].name == "rgr-x5z2y4qjmt-grant" && azurerm_resource_group.grant[0].location == "swedencentral" &&
      azurerm_user_assigned_identity.aso[0].name == "rgr-x5z2y4qjmt-aso" && azurerm_user_assigned_identity.aso[0].resource_group_name == "rgr-x5z2y4qjmt-grant"
    )
    error_message = "The environment identity must live in <prefix>-grant and be named <prefix>-aso."
  }

  # uuidv5("url", "restate-cloud:rgr_x5z2y4qjmt:environment-blob"), which the composition computes the same way.
  assert {
    condition = (
      azurerm_role_definition.environment_blob[0].role_definition_id == "1c9d95ae-1bad-5497-8df7-c442d33c3586" &&
      output.environment_blob_role_definition_id == "1c9d95ae-1bad-5497-8df7-c442d33c3586" &&
      azurerm_role_definition.environment_blob[0].name == "rgr-x5z2y4qjmt-environment-blob" &&
      azurerm_role_definition.environment_blob[0].scope == "/subscriptions/ABCDEF01-0000-0000-0000-000000000000" &&
      toset(azurerm_role_definition.environment_blob[0].assignable_scopes) == toset(["/subscriptions/ABCDEF01-0000-0000-0000-000000000000"])
    )
    error_message = "The custom role must have the deterministic id and name, and be assignable in the subscription only."
  }

  assert {
    condition = (
      length(azurerm_role_definition.environment_blob[0].permissions) == 1 &&
      length(one(azurerm_role_definition.environment_blob[0].permissions).actions) == 0 &&
      toset(one(azurerm_role_definition.environment_blob[0].permissions).data_actions) == toset([
        "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read",
        "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/write",
        "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/add/action",
        "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/delete",
      ])
    )
    error_message = "The custom role must hold the four blob data actions and no management action."
  }

  assert {
    condition = (
      azurerm_role_assignment.aso_managed_identity_contributor[0].role_definition_name == "Managed Identity Contributor" &&
      azurerm_role_assignment.aso_managed_identity_contributor[0].scope == "/subscriptions/ABCDEF01-0000-0000-0000-000000000000" &&
      azurerm_role_assignment.aso_managed_identity_contributor[0].principal_id == "77777777-7777-7777-7777-777777777777" &&
      azurerm_role_assignment.aso_role_assignment_administrator[0].role_definition_name == "Role Based Access Control Administrator" &&
      azurerm_role_assignment.aso_role_assignment_administrator[0].principal_id == "77777777-7777-7777-7777-777777777777" &&
      azurerm_role_assignment.aso_role_assignment_administrator[0].condition_version == "2.0"
    )
    error_message = "The environment identity must be Managed Identity Contributor and a conditioned Role Based Access Control Administrator on the subscription."
  }

  assert {
    condition = (
      length(regexall("GuidEquals \\{1c9d95ae-1bad-5497-8df7-c442d33c3586\\}", azurerm_role_assignment.aso_role_assignment_administrator[0].condition)) == 2 &&
      length(regexall("StringEqualsIgnoreCase \\{'ServicePrincipal'\\}", azurerm_role_assignment.aso_role_assignment_administrator[0].condition)) == 2 &&
      length(regexall("@Request\\[Microsoft.Authorization/roleAssignments:RoleDefinitionId\\]", azurerm_role_assignment.aso_role_assignment_administrator[0].condition)) == 1 &&
      length(regexall("@Resource\\[Microsoft.Authorization/roleAssignments:PrincipalType\\]", azurerm_role_assignment.aso_role_assignment_administrator[0].condition)) == 1 &&
      !strcontains(azurerm_role_assignment.aso_role_assignment_administrator[0].condition, ",")
    )
    error_message = "The condition must allow writing and deleting role assignments for the custom role and service principals only."
  }

  assert {
    condition = (
      output.grant_resource_group == "rgr-x5z2y4qjmt-grant" &&
      output.aso_identity_client_id == "66666666-6666-6666-6666-666666666666" &&
      output.aso_identity_principal_id == "77777777-7777-7777-7777-777777777777" &&
      endswith(output.aso_identity_id, "/userAssignedIdentities/rgr-x5z2y4qjmt-aso")
    )
    error_message = "The module must output the environment identity and its resource group."
  }

  # Confirmation and regions
  assert {
    condition = (restate_cloud_region_grant_confirmation.this[0].grant_id == "rgr_x5z2y4qjmt" && restate_cloud_region_grant_confirmation.this[0].grant == tomap({
      tenantId = "11111111-1111-1111-1111-111111111111"
      clientId = "44444444-4444-4444-4444-444444444444"
    }))
    error_message = "The confirmation must carry the tenant and the client id, and no resource group."
  }

  assert {
    condition     = restate_cloud_region_grant_confirmation.this[0].timeouts.create == "15m"
    error_message = "The confirmation must keep trying for as long as Entra ID and role assignments can take to spread."
  }

  assert {
    condition = (
      restate_cloud_byoc_region.this["prod-eu"].cloud_region == "swedencentral" && restate_cloud_byoc_region.this["prod-us"].cloud_region == "eastus2" &&
      restate_cloud_byoc_region.this["prod-eu"].grant_id == "rgr_x5z2y4qjmt" &&
      restate_cloud_byoc_region.this["prod-us"].machine_type == "Standard_D4ps_v6" &&
      restate_cloud_byoc_region.this["prod-eu"].deletion_protection && !restate_cloud_byoc_region.this["prod-us"].deletion_protection
    )
    error_message = "Each region must be built with the confirmed grant, in the module's location unless it names another."
  }

  assert {
    condition     = length(restapi_object.api_key) == 0 && length(restapi_object.reservation) == 0
    error_message = "In grant mode the module must make no restapi call."
  }

  assert {
    condition = (output.grant_id == "rgr_x5z2y4qjmt" && output.resource_prefix == "rgr-x5z2y4qjmt" && output.status == "READY"
      && output.region_ids == { prod-eu = "rgn_a1b2c3d4e5", prod-us = "rgn_a1b2c3d4e5" }
      && output.grant == { tenantId = "11111111-1111-1111-1111-111111111111", clientId = "44444444-4444-4444-4444-444444444444" }
    && output.region_id == null)
    error_message = "A region grant must output its id, prefix, status, regions and the grant without a resource group."
  }
}

run "organization_grant" {
  command = plan

  variables {
    grant_location = "northeurope"
    region_grant   = { owner = "ORGANIZATION", display_name = "Replit production" }
  }

  assert {
    condition     = restate_cloud_region_grant.this[0].owner == "ORGANIZATION" && restate_cloud_region_grant.this[0].display_name == "Replit production" && length(restate_cloud_byoc_region.this) == 0
    error_message = "An organization grant must name its owner and display name, and build no region unasked."
  }
}

run "exclusive_with_restate" {
  command = plan

  variables {
    location        = "swedencentral"
    region_grant    = {}
    restate         = { account_id = "acc_1a2b3c4d5e", name = "prod-eu" }
    restate_api_key = "key_test"
  }

  expect_failures = [var.region_grant]
}

run "exclusive_with_manual_inputs" {
  command = plan

  variables {
    region_grant       = {}
    region_tag         = "rgn_x5z2y4qjmt"
    composition_issuer = "https://oidc.eks.us-east-2.amazonaws.com/id/ABC"
  }

  expect_failures = [var.region_grant]
}

run "region_needs_a_location" {
  command = plan

  variables {
    grant_location = "northeurope"
    region_grant   = { regions = { prod-eu = {} } }
  }

  expect_failures = [restate_cloud_byoc_region.this]
}

run "environment_identity_needs_a_location" {
  command = plan

  variables {
    region_grant = { regions = { prod-eu = { cloud_region = "swedencentral" } } }
  }

  expect_failures = [azurerm_resource_group.grant]
}

run "grant_location_places_the_environment_identity" {
  command = plan

  variables {
    location       = "swedencentral"
    grant_location = "northeurope"
    region_grant   = {}
  }

  assert {
    condition     = azurerm_resource_group.grant[0].location == "northeurope"
    error_message = "grant_location must take precedence over location for the environment identity."
  }
}

run "grant_ignores_a_module_credential" {
  command = plan

  variables {
    grant_location       = "northeurope"
    region_grant         = {}
    restate_api_key      = null
    restate_access_token = "token_test"
  }

  expect_failures = [check.region_grant_credential]
}

run "both_credentials_are_refused" {
  command = plan

  variables {
    location             = "swedencentral"
    restate              = { account_id = "acc_1a2b3c4d5e", name = "prod-eu" }
    restate_api_key      = "key_test"
    restate_access_token = "token_test"
  }

  expect_failures = [var.restate_access_token]
}

run "restate_excludes_the_manual_inputs" {
  command = plan

  variables {
    location        = "swedencentral"
    restate         = { account_id = "acc_1a2b3c4d5e", name = "prod-eu" }
    restate_api_key = "key_test"
    region_tag      = "rgn_x5z2y4qjmt"
  }

  expect_failures = [var.restate]
}

run "restate_needs_a_credential" {
  command = plan

  variables {
    location        = "swedencentral"
    restate         = { account_id = "acc_1a2b3c4d5e", name = "prod-eu" }
    restate_api_key = null
  }

  expect_failures = [var.restate]
}

run "grant_owner_is_validated" {
  command = plan

  variables {
    region_grant = { owner = "TEAM" }
  }

  expect_failures = [var.region_grant]
}

run "location_is_required_without_a_grant" {
  command = plan

  variables {
    restate_issuer = "https://oidc.restate.cloud"
    region_subject = "region:rgn_x5z2y4qjmt"
  }

  expect_failures = [var.location]
}
