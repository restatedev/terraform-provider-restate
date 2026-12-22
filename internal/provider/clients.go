package provider

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/restatedev/terraform-provider-restate/pkg/api/cloud"
)

// requireCloudClient reports an actionable diagnostic when a Cloud resource or data source is used by a
// provider instance with no Cloud credentials.
//
// A Cloud-only, Admin-only, or combined configuration is all valid, so the absence of a client is not a
// configuration error in itself. It becomes one only when something needs it.
func requireCloudClient(data *providerData, typeName string, diags *diag.Diagnostics) bool {
	if !requireRegionGrantClient(data, typeName, diags) {
		return false
	}
	if data.CloudCredential == cloud.CredentialOrganizationRegionGrants {
		diags.AddError(
			fmt.Sprintf("%s needs an account's management API key", typeName),
			fmt.Sprintf("This provider instance authenticates with an organization API key with role `%s`, which "+
				"reaches only the organization's region grants and the regions built with them. Use a provider alias "+
				"configured with an account-scoped key with role `%s` for %s.",
				cloud.RoleOrganizationRegionGrantAccess, cloud.RoleManagementAccess, typeName))
		return false
	}
	if data.Cloud.AccountID() == "" {
		diags.AddError(
			fmt.Sprintf("%s needs a Restate Cloud account", typeName),
			fmt.Sprintf("This provider instance authenticates with an organization-management key but has no "+
				"`account_id`, so it cannot address a single account for %s. Set `account_id` on the provider, or "+
				"the `%s` environment variable. An organization-management key without `account_id` reaches only "+
				"organization-scoped resources such as role bindings and directory lookups.",
				typeName, envCloudAccountID))
		return false
	}
	return true
}

// requireOrganizationManagementClient reports an actionable diagnostic when a role binding resource
// or directory data source is used by a provider instance whose key is not an organization
// management key. Account keys can manage their own account's resources but not organization-wide
// RBAC or directory lookups.
func requireOrganizationManagementClient(data *providerData, typeName string, diags *diag.Diagnostics) bool {
	if data == nil || data.Cloud == nil {
		diags.AddError(
			fmt.Sprintf("%s requires Restate Cloud Management API configuration", typeName),
			fmt.Sprintf("This provider instance has no Cloud Management API credentials, so it cannot use %s.\n\n"+
				"Set `management_api_key` on the provider, or the `%s` environment variable, to an organization "+
				"API key with role `%s`. `account_id` is optional for organization-scoped operations. If this "+
				"configuration manages more than one account or environment, use a provider alias and set "+
				"`provider = restate.<alias>` on the resource.",
				typeName, envManagementAPIKey, cloud.RoleOrganizationManagementAccess))
		return false
	}
	if data.CloudCredential != cloud.CredentialOrganizationManagement {
		current := "an account-scoped key"
		if data.CloudCredential == cloud.CredentialOrganizationRegionGrants {
			current = fmt.Sprintf("an organization API key with role `%s`", cloud.RoleOrganizationRegionGrantAccess)
		}
		diags.AddError(
			fmt.Sprintf("%s needs an organization management API key", typeName),
			fmt.Sprintf("This provider instance authenticates with %s, which cannot read the organization's "+
				"directory or manage role bindings. %s requires an organization API key with role `%s`; configure "+
				"a provider alias with that key, and either omit `account_id` or set it to an account of the "+
				"organization. An account key with role `%s` only manages that account's own resources.",
				current, typeName, cloud.RoleOrganizationManagementAccess, cloud.RoleManagementAccess))
		return false
	}
	return true
}

// requireRegionGrantClient is requireCloudClient for the region grant and BYOC region resources, which
// an organization's region grant key may also manage.
func requireRegionGrantClient(data *providerData, typeName string, diags *diag.Diagnostics) bool {
	if data != nil && data.Cloud != nil {
		return true
	}
	diags.AddError(
		fmt.Sprintf("%s requires Restate Cloud Management API configuration", typeName),
		fmt.Sprintf("This provider instance has no Cloud Management API credentials, so it cannot manage %s.\n\n"+
			"Set `account_id` and `management_api_key` on the provider, or the `%s` and `%s` environment "+
			"variables. If this configuration manages more than one account or environment, use a provider alias "+
			"and set `provider = restate.<alias>` on the resource.",
			typeName, envCloudAccountID, envManagementAPIKey))
	return false
}

// requireAdminClient is the Admin API counterpart of requireCloudClient.
func requireAdminClient(data *providerData, typeName string, diags *diag.Diagnostics) bool {
	if data != nil && data.Admin != nil {
		return true
	}
	diags.AddError(
		fmt.Sprintf("%s requires Restate Admin API configuration", typeName),
		fmt.Sprintf("This provider instance has no environment Admin API credentials, so it cannot manage %s.\n\n"+
			"Set `admin_url` and `environment_api_key` on the provider, or the `%s` and `%s` environment "+
			"variables. An environment's admin URL and API key cannot come from resources in the same apply; see "+
			"the two-stage bootstrap guide.",
			typeName, envAdminURL, envEnvironmentAPIKey))
	return false
}

// configureProviderData extracts the shared provider data a resource or data source receives.
//
// A nil ProviderData means the framework has not configured the provider yet, which happens during
// validation; the read or apply that follows receives the real value.
func configureProviderData(raw any, diags *diag.Diagnostics) *providerData {
	if raw == nil {
		return nil
	}
	data, ok := raw.(*providerData)
	if !ok {
		diags.AddError("Unexpected provider data",
			fmt.Sprintf("Expected *providerData, got %T. This is a bug in the provider.", raw))
		return nil
	}
	return data
}
