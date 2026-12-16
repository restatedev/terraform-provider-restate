# Region grant mode only: the identity Azure Service Operator (ASO) uses in the regions of the grant
# to give each environment a workload identity of its own.
#
# A region creates no role assignments of its own, because the grant's Contributor role cannot write
# them. In a v2 region the restate-operator asks ASO for one managed identity per environment, and
# gives it a custom role that holds only blob data actions on the environment's prefix of the
# region's snapshot container. That is a role assignment, so ASO runs as an identity that may write
# role assignments for that one role and nothing else. Whoever applies the grant creates the
# identity once for the grant, so no region needs a step of its own.
#
# The names are derived from the grant, so Restate Cloud's composition finds the identity and the
# role without an API call. <prefix> is the grant's resource prefix, for example rgr-x5z2y4qjmt.
#
# - Resource group:      <prefix>-grant
# - Managed identity:    <prefix>-aso
# - Custom role:         <prefix>-environment-blob, with the role definition id
#                        uuidv5("url", "restate-cloud:<grant id>:environment-blob"), which is the
#                        UUID version 5 of the namespace 6ba7b811-9dad-11d1-80b4-00c04fd430c8 and
#                        the name restate-cloud:<grant id>:environment-blob
#
# The resources are replaced without removing the old ones first, as the grant's (main.tf), and the
# confirmation depends on them, so a destroy removes them after the regions and the grant.

locals {
  environment_blob_role_definition_id = local.grant_mode ? uuidv5("url", "restate-cloud:${local.region_grant_id}:environment-blob") : null
  grant_resource_group_name           = local.grant_mode ? "${local.region_grant_inputs.resourcePrefix}-grant" : null
  grant_scope                         = "/subscriptions/${var.subscription_id}"

  # "Constrain roles and principal types", for the role above and the principal type ServicePrincipal.
  # https://learn.microsoft.com/en-us/azure/role-based-access-control/delegate-role-assignments-examples#example-constrain-roles-and-principal-types
  # Creating a role assignment is checked on the request, and deleting one on the existing resource.
  aso_role_assignment_condition = local.grant_mode ? trimspace(<<-EOT
    (
     (
      !(ActionMatches{'Microsoft.Authorization/roleAssignments/write'})
     )
     OR
     (
      @Request[Microsoft.Authorization/roleAssignments:RoleDefinitionId] ForAnyOfAnyValues:GuidEquals {${local.environment_blob_role_definition_id}}
      AND
      @Request[Microsoft.Authorization/roleAssignments:PrincipalType] ForAnyOfAnyValues:StringEqualsIgnoreCase {'ServicePrincipal'}
     )
    )
    AND
    (
     (
      !(ActionMatches{'Microsoft.Authorization/roleAssignments/delete'})
     )
     OR
     (
      @Resource[Microsoft.Authorization/roleAssignments:RoleDefinitionId] ForAnyOfAnyValues:GuidEquals {${local.environment_blob_role_definition_id}}
      AND
      @Resource[Microsoft.Authorization/roleAssignments:PrincipalType] ForAnyOfAnyValues:StringEqualsIgnoreCase {'ServicePrincipal'}
     )
    )
    EOT
  ) : null
}

resource "azurerm_resource_group" "grant" {
  count    = local.grant_mode ? 1 : 0
  name     = local.grant_resource_group_name
  location = coalesce(var.grant_location, var.location, "unset")

  lifecycle {
    create_before_destroy = true

    precondition {
      condition     = var.grant_location != null || var.location != null
      error_message = "region_grant needs grant_location, or the module's location, for the resource group of the environment identity."
    }
  }
}

resource "azurerm_user_assigned_identity" "aso" {
  count               = local.grant_mode ? 1 : 0
  name                = "${local.region_grant_inputs.resourcePrefix}-aso"
  resource_group_name = azurerm_resource_group.grant[0].name
  location            = azurerm_resource_group.grant[0].location

  lifecycle {
    create_before_destroy = true
  }
}

# Blob data actions only. The role has no management action and no role assignment permission, and
# Storage Blob Data Contributor must not stand in for it, because that role reads and writes every
# container of the account it is assigned on.
resource "azurerm_role_definition" "environment_blob" {
  count              = local.grant_mode ? 1 : 0
  name               = "${local.region_grant_inputs.resourcePrefix}-environment-blob"
  role_definition_id = local.environment_blob_role_definition_id
  scope              = local.grant_scope
  description        = "Blob data actions for the environment identities of Restate Cloud region grant ${local.region_grant_id}."

  permissions {
    actions = []
    data_actions = [
      "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read",
      "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/write",
      "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/add/action",
      "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/delete",
    ]
  }

  assignable_scopes = [local.grant_scope]

  lifecycle {
    create_before_destroy = true
  }
}

resource "azurerm_role_assignment" "aso_managed_identity_contributor" {
  count                = local.grant_mode ? 1 : 0
  scope                = local.grant_scope
  role_definition_name = "Managed Identity Contributor"
  principal_id         = azurerm_user_assigned_identity.aso[0].principal_id
  principal_type       = "ServicePrincipal"

  lifecycle {
    create_before_destroy = true
  }
}

# The condition lets the identity create and delete role assignments only for the role above, and
# only for service principals, which is what a managed identity is. It does not limit the scope or
# the principal. The README section "Security" explains the residual risk and how regions close it.
resource "azurerm_role_assignment" "aso_role_assignment_administrator" {
  count                = local.grant_mode ? 1 : 0
  scope                = local.grant_scope
  role_definition_name = "Role Based Access Control Administrator"
  principal_id         = azurerm_user_assigned_identity.aso[0].principal_id
  principal_type       = "ServicePrincipal"
  condition_version    = "2.0"
  condition            = local.aso_role_assignment_condition

  # The condition names the role by its id, which does not make it a dependency.
  depends_on = [azurerm_role_definition.environment_blob]

  lifecycle {
    create_before_destroy = true
  }
}
