package provider_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/restatedev/terraform-provider-restate/internal/testutil"
)

func organizationManagementProviderConfig(cloudURL string, withAccount bool) string {
	attributes := map[string]string{
		"cloud_api_url":      cloudURL,
		"management_api_key": "key_organization_management",
	}
	if withAccount {
		attributes["account_id"] = testProviderAccountID
	}
	return providerBlock(attributes)
}

func roleBindingTestFake(t *testing.T) *testutil.CloudFake {
	t.Helper()
	cloud := cloudFake(t)
	cloud.OrganizationManagementKey = true
	return cloud
}

func roleBindingGone(cloud *testutil.CloudFake, scopeKind, accountID, organizationID, subjectKind, userID, groupID string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if binding := cloud.RoleBinding(scopeKind, accountID, organizationID, subjectKind, userID, groupID); binding != nil && len(binding.Roles) > 0 {
			return fmt.Errorf("role binding still exists after destroy: %+v", binding)
		}
		return nil
	}
}

func TestCloudRoleBindingUserLifecycle(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)

	config := func(roles string) string {
		return organizationManagementProviderConfig(cloud.URL, true) + fmt.Sprintf(`
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = [%s]
}
`, roles)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{
				Config: config(`"restate/AccountAdmin"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "id", "account/"+testProviderAccountID+"/user/usr_1"),
					resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "account_id", testProviderAccountID),
					resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "user_id", "usr_1"),
					resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "roles.#", "1"),
					resource.TestCheckTypeSetElemAttr("restate_cloud_role_binding.test", "roles.*", "restate/AccountAdmin"),
					resource.TestCheckResourceAttrSet("restate_cloud_role_binding.test", "revision"),
				),
			},
			{
				// Editing roles updates in place and advances revision; it must not replace.
				Config: config(`"restate/AccountAdmin", "restate/AccountReadOnly"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_role_binding.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "id", "account/"+testProviderAccountID+"/user/usr_1"),
					resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "roles.#", "2"),
					func(*terraform.State) error {
						binding := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", "")
						if binding == nil || len(binding.Roles) != 2 {
							return fmt.Errorf("binding after update = %+v", binding)
						}
						return nil
					},
				),
			},
			{
				Config: config(`"restate/AccountAdmin", "restate/AccountReadOnly"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
		CheckDestroy: roleBindingGone(cloud, "ACCOUNT", testProviderAccountID, "", "USER", "usr_1", ""),
	})
}

func TestCloudRoleBindingGroupAndOrganizationScopes(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)

	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "group" {
  group_id = "grp_1"
  roles    = ["custom/Reader"]
}

resource "restate_cloud_role_binding" "org_wide" {
  organization_id = "org_1"
  user_id         = "usr_2"
  roles           = ["restate/AccountAdmin"]
}

resource "restate_cloud_role_binding" "org_owner" {
  organization_id = "org_1"
  group_id        = "grp_2"
  roles           = ["restate/OrganizationOwner"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("restate_cloud_role_binding.group", "id", "account/"+testProviderAccountID+"/group/grp_1"),
				resource.TestCheckResourceAttr("restate_cloud_role_binding.org_wide", "id", "organization/org_1/user/usr_2"),
				resource.TestCheckNoResourceAttr("restate_cloud_role_binding.org_wide", "account_id"),
				// Organization roles are valid at organization scope.
				resource.TestCheckResourceAttr("restate_cloud_role_binding.org_owner", "id", "organization/org_1/group/grp_2"),
				resource.TestCheckTypeSetElemAttr("restate_cloud_role_binding.org_owner", "roles.*", "restate/OrganizationOwner"),
				func(*terraform.State) error {
					wide := cloud.RoleBinding("ORGANIZATION", "", "org_1", "USER", "usr_2", "")
					if wide == nil || wide.Roles[0] != "restate/AccountAdmin" {
						return fmt.Errorf("organization-wide account role binding = %+v", wide)
					}
					return nil
				},
			),
		}},
		CheckDestroy: func(*terraform.State) error {
			for _, binding := range []*testutil.FakeRoleBinding{
				cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "GROUP", "", "grp_1"),
				cloud.RoleBinding("ORGANIZATION", "", "org_1", "USER", "usr_2", ""),
				cloud.RoleBinding("ORGANIZATION", "", "org_1", "GROUP", "", "grp_2"),
			} {
				if binding != nil && len(binding.Roles) > 0 {
					return fmt.Errorf("role binding survived destroy: %+v", binding)
				}
			}
			return nil
		},
	})
}

func TestCloudRoleBindingOrganizationMembersDefault(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)

	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "members" {
  organization_members = true
  roles                = ["restate/AccountReadOnly"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("restate_cloud_role_binding.members", "id", "account/"+testProviderAccountID+"/organization_members"),
				resource.TestCheckResourceAttr("restate_cloud_role_binding.members", "organization_members", "true"),
				resource.TestCheckResourceAttr("restate_cloud_role_binding.members", "account_id", testProviderAccountID),
				func(*terraform.State) error {
					binding := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "ORGANIZATION_MEMBERS", "", "")
					if binding == nil || len(binding.Roles) != 1 || binding.Roles[0] != "restate/AccountReadOnly" {
						return fmt.Errorf("default organization members binding = %+v", binding)
					}
					return nil
				},
			),
		}},
		CheckDestroy: roleBindingGone(cloud, "ACCOUNT", testProviderAccountID, "", "ORGANIZATION_MEMBERS", "", ""),
	})
}

// A binding that already has roles is not silently adopted: creating it fails with the exact import
// command so the user chooses to adopt it and Terraform does not overwrite another administrator's
// roles.
// An organization-wide account-role binding is inherited into account-scope listings. It is not a
// direct account binding: creating an account-scoped binding for the same subject must not be blocked
// as "already exists", and reading it back must return only the direct account roles.
func TestCloudRoleBindingIgnoresInheritedOrganizationBinding(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	cloud.SetRoleBinding("ORGANIZATION", "", "org_1", "GROUP", "", "grp_1", []string{"restate/AccountAdmin"})

	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "test" {
  group_id = "grp_1"
  roles    = ["restate/AccountReadOnly"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "id", "account/"+testProviderAccountID+"/group/grp_1"),
				resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "roles.#", "1"),
				resource.TestCheckTypeSetElemAttr("restate_cloud_role_binding.test", "roles.*", "restate/AccountReadOnly"),
				func(*terraform.State) error {
					direct := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "GROUP", "", "grp_1")
					if direct == nil || len(direct.Roles) != 1 || direct.Roles[0] != "restate/AccountReadOnly" {
						return fmt.Errorf("direct account binding = %+v", direct)
					}
					inherited := cloud.RoleBinding("ORGANIZATION", "", "org_1", "GROUP", "", "grp_1")
					if inherited == nil || len(inherited.Roles) != 1 || inherited.Roles[0] != "restate/AccountAdmin" {
						return fmt.Errorf("organization binding was changed: %+v", inherited)
					}
					return nil
				},
			),
		}},
	})
}

func TestCloudRoleBindingCreateRefusesAnExistingBinding(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	cloud.SetRoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", "", []string{"restate/AccountReadOnly"})

	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: config,
			ExpectError: regexp.MustCompile(`(?s)already exists.*terraform import restate_cloud_role_binding\.<resource_name> ` +
				`account/` + testProviderAccountID + `/user/usr_1`),
		}},
	})

	// The refused create must not have overwritten the existing roles.
	if binding := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", ""); binding == nil || len(binding.Roles) != 1 || binding.Roles[0] != "restate/AccountReadOnly" {
		t.Errorf("existing binding was changed by a refused create: %+v", binding)
	}
}

func TestCloudRoleBindingConflictOnUpdateAndDelete(t *testing.T) {
	t.Run("update", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		config := func(roles string) string {
			return organizationManagementProviderConfig(cloud.URL, true) + fmt.Sprintf(`
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = [%s]
}
`, roles)
		}
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{
				{Config: config(`"restate/AccountAdmin"`)},
				{
					PreConfig:   func() { cloud.ConflictOnPutRoleBinding = true },
					Config:      config(`"restate/AccountAdmin", "restate/AccountReadOnly"`),
					ExpectError: regexp.MustCompile(`(?s)changed\s+outside\s+Terraform;\s+refresh\s+and\s+re-apply`),
				},
			},
		})
	})

	t.Run("delete", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{
				{Config: config},
				{
					PreConfig:   func() { cloud.ConflictOnDeleteRoleBinding = true },
					Config:      config,
					Destroy:     true,
					ExpectError: regexp.MustCompile(`(?s)changed\s+outside\s+Terraform;\s+refresh\s+and\s+re-apply`),
				},
			},
		})
	})
}

func TestCloudRoleBindingDriftRemovalRecreates(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{Config: config},
			{
				// Another administrator removes every role outside Terraform. Refresh must drop the
				// resource from state, and the same configuration recreates it instead of looping on a
				// missing binding.
				PreConfig: func() {
					cloud.DeleteRoleBindingOutOfBand("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", "")
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_role_binding.test", plancheck.ResourceActionCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "id", "account/"+testProviderAccountID+"/user/usr_1"),
					resource.TestCheckTypeSetElemAttr("restate_cloud_role_binding.test", "roles.*", "restate/AccountAdmin"),
				),
			},
		},
	})
}

func TestCloudRoleBindingReplacesOnSubjectAndScopeChange(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	userConfig := func(userID string) string {
		return organizationManagementProviderConfig(cloud.URL, true) + fmt.Sprintf(`
resource "restate_cloud_role_binding" "test" {
  user_id = %q
  roles   = ["restate/AccountAdmin"]
}
`, userID)
	}
	orgConfig := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "test" {
  organization_id = "org_1"
  user_id         = "usr_2"
  roles           = ["restate/AccountAdmin"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{Config: userConfig("usr_1")},
			{
				Config: userConfig("usr_2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_role_binding.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: func(*terraform.State) error {
					if old := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", ""); old != nil && len(old.Roles) > 0 {
						return fmt.Errorf("old user binding still exists: %+v", old)
					}
					if next := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_2", ""); next == nil {
						return fmt.Errorf("new user binding was not created")
					}
					return nil
				},
			},
			{
				Config: orgConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_role_binding.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "id", "organization/org_1/user/usr_2"),
			},
		},
	})
}

func TestCloudRoleBindingImportAllFormats(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		importID string
	}{
		{
			name: "account user",
			body: `
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]`,
			importID: "account/" + testProviderAccountID + "/user/usr_1",
		},
		{
			name: "account group",
			body: `
  group_id = "grp_1"
  roles    = ["custom/Reader"]`,
			importID: "account/" + testProviderAccountID + "/group/grp_1",
		},
		{
			name: "account organization_members",
			body: `
  organization_members = true
  roles                = ["restate/AccountReadOnly"]`,
			importID: "account/" + testProviderAccountID + "/organization_members",
		},
		{
			name: "organization user",
			body: `
  organization_id = "org_1"
  user_id         = "usr_2"
  roles           = ["restate/AccountOperator"]`,
			importID: "organization/org_1/user/usr_2",
		},
		{
			name: "organization group",
			body: `
  organization_id = "org_1"
  group_id        = "grp_2"
  roles           = ["restate/OrganizationOwner"]`,
			importID: "organization/org_1/group/grp_2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearProviderEnvironment(t)
			cloud := roleBindingTestFake(t)
			config := organizationManagementProviderConfig(cloud.URL, true) +
				"\nresource \"restate_cloud_role_binding\" \"test\" {" + tt.body + "\n}\n"
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: protocolProviders(),
				Steps: []resource.TestStep{
					{Config: config},
					{
						Config:            config,
						ResourceName:      "restate_cloud_role_binding.test",
						ImportState:       true,
						ImportStateId:     tt.importID,
						ImportStateVerify: true,
					},
					{
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
						},
					},
				},
			})
		})
	}
}

func TestCloudRoleBindingImportRejectsAnInvalidID(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{Config: config},
			{
				Config:            config,
				ResourceName:      "restate_cloud_role_binding.test",
				ImportState:       true,
				ImportStateId:     "account/" + testProviderAccountID + "/organization_members/extra",
				ImportStateVerify: false,
				ExpectError:       regexp.MustCompile(`Invalid import ID`),
			},
		},
	})
}

// An organization management key without account_id can manage organization-scoped bindings and
// account-scoped bindings whose account_id is supplied explicitly.
func TestCloudRoleBindingWithOrganizationManagementKeyOnlyProvider(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	config := organizationManagementProviderConfig(cloud.URL, false) + `
resource "restate_cloud_role_binding" "org" {
  organization_id = "org_1"
  user_id         = "usr_1"
  roles           = ["restate/AccountAdmin"]
}

resource "restate_cloud_role_binding" "account" {
  account_id = "` + testProviderAccountID + `"
  group_id   = "grp_1"
  roles      = ["restate/AccountReadOnly"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("restate_cloud_role_binding.org", "id", "organization/org_1/user/usr_1"),
				resource.TestCheckNoResourceAttr("restate_cloud_role_binding.org", "account_id"),
				resource.TestCheckResourceAttr("restate_cloud_role_binding.account", "id", "account/"+testProviderAccountID+"/group/grp_1"),
			),
		}},
	})
}

func TestCloudRoleBindingRejectsKeysWithoutOrganizationManagementRole(t *testing.T) {
	t.Run("account key", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := cloudFake(t)
		config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)needs an organization management API key.*rst:role::OrganizationManagementAccess`),
			}},
		})
	})

	t.Run("organization region grant key", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := cloudFake(t)
		cloud.OrganizationKey = true
		config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)needs an organization management API key.*rst:role::OrganizationManagementAccess`),
			}},
		})
	})
}

func TestCloudRoleBindingCreateReReadFailureRetainsState(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	cloud.FailRoleBindingReadAfterPut = true
	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: config,
			ExpectError: regexp.MustCompile(`(?s)was created but could not be read back.*terraform import\s+` +
				`restate_cloud_role_binding\.<resource_name>\s+account/` + testProviderAccountID + `/user/usr_1`),
		}},
	})

	// The failed create must have recorded the binding in state so the harness destroys it. If state
	// had been lost, the fake would still hold an orphan binding.
	if binding := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", ""); binding != nil {
		t.Errorf("failed create did not retain state for cleanup; binding remains: %+v", binding)
	}
}

func TestCloudRoleBindingUpdateReReadFailureRetainsState(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	config := func(roles string) string {
		return organizationManagementProviderConfig(cloud.URL, true) + fmt.Sprintf(`
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = [%s]
}
`, roles)
	}
	var revAfterUpdate string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{Config: config(`"restate/AccountAdmin"`)},
			{
				PreConfig:   func() { cloud.FailRoleBindingReadAfterPut = true },
				Config:      config(`"restate/AccountAdmin", "restate/AccountReadOnly"`),
				ExpectError: regexp.MustCompile(`(?s)was updated but could not be read back.*terraform refresh`),
			},
			{
				PreConfig: func() {
					cloud.FailRoleBindingReadAfterPut = false
					binding := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", "")
					if binding == nil {
						t.Fatal("binding disappeared after update")
					}
					revAfterUpdate = binding.Revision
				},
				Config: config(`"restate/AccountAdmin", "restate/AccountReadOnly"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith("restate_cloud_role_binding.test", "revision", func(got string) error {
						if got == "" || got != revAfterUpdate {
							return fmt.Errorf("revision = %q, want %q", got, revAfterUpdate)
						}
						return nil
					}),
					resource.TestCheckTypeSetElemAttr("restate_cloud_role_binding.test", "roles.*", "restate/AccountAdmin"),
					resource.TestCheckTypeSetElemAttr("restate_cloud_role_binding.test", "roles.*", "restate/AccountReadOnly"),
				),
			},
		},
	})
}

func TestCloudRoleBindingProviderAccountChangeRequiresReplacement(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	cloud.AllowAccountID("acc_second")
	resourceBody := `
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
	firstConfig := organizationManagementProviderConfigForAccount(cloud.URL, testProviderAccountID) + resourceBody
	secondConfig := organizationManagementProviderConfigForAccount(cloud.URL, "acc_second") + resourceBody

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{
				Config: firstConfig,
				Check:  resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "id", "account/"+testProviderAccountID+"/user/usr_1"),
			},
			{
				Config: secondConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_role_binding.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "id", "account/acc_second/user/usr_1"),
					resource.TestCheckResourceAttr("restate_cloud_role_binding.test", "account_id", "acc_second"),
					func(*terraform.State) error {
						if old := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", ""); old != nil {
							return fmt.Errorf("binding on the old default account survived replacement: %+v", old)
						}
						if next := cloud.RoleBinding("ACCOUNT", "acc_second", "", "USER", "usr_1", ""); next == nil {
							return fmt.Errorf("binding on the new default account was not created")
						}
						return nil
					},
				),
			},
		},
	})
}

func organizationManagementProviderConfigForAccount(cloudURL, accountID string) string {
	return providerBlock(map[string]string{
		"cloud_api_url":      cloudURL,
		"account_id":         accountID,
		"management_api_key": "key_organization_management",
	})
}

func TestCloudRoleBindingValidateConfig(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		expectError *regexp.Regexp
	}{
		{
			name: "conflicting scopes",
			body: `
  account_id      = "acc_1a2b3c"
  organization_id = "org_1"
  user_id         = "usr_1"
  roles           = ["restate/AccountAdmin"]`,
			expectError: regexp.MustCompile(`Conflicting role binding scopes`),
		},
		{
			name: "no subject",
			body: `
  roles = ["restate/AccountAdmin"]`,
			expectError: regexp.MustCompile(`Exactly one role binding subject is required`),
		},
		{
			name: "two subjects",
			body: `
  user_id  = "usr_1"
  group_id = "grp_1"
  roles    = ["restate/AccountAdmin"]`,
			expectError: regexp.MustCompile(`Exactly one role binding subject is required`),
		},
		{
			name: "organization_members false",
			body: `
  organization_members = false
  roles                = ["restate/AccountAdmin"]`,
			expectError: regexp.MustCompile(`must be\s+` + "`true`"),
		},
		{
			name: "organization_members at organization scope",
			body: `
  organization_id      = "org_1"
  organization_members = true
  roles                = ["restate/AccountAdmin"]`,
			expectError: regexp.MustCompile(`ACCOUNT scope only`),
		},
		{
			name: "organization role at account scope",
			body: `
  user_id = "usr_1"
  roles   = ["restate/OrganizationOwner"]`,
			expectError: regexp.MustCompile(`Organization role at account scope`),
		},
		{
			name: "organization viewer at account scope",
			body: `
  user_id = "usr_1"
  roles   = ["restate/OrganizationViewer"]`,
			expectError: regexp.MustCompile(`Organization role at account scope`),
		},
		{
			name: "empty role set",
			body: `
  user_id = "usr_1"
  roles   = []`,
			expectError: regexp.MustCompile(`at least 1`),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearProviderEnvironment(t)
			cloud := roleBindingTestFake(t)
			config := organizationManagementProviderConfig(cloud.URL, true) +
				"\nresource \"restate_cloud_role_binding\" \"test\" {" + tt.body + "\n}\n"
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: protocolProviders(),
				Steps: []resource.TestStep{{
					Config:      config,
					ExpectError: tt.expectError,
				}},
			})
		})
	}
}

func TestCloudRoleBindingNeedsAScopeWhenProviderHasNoAccount(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	config := organizationManagementProviderConfig(cloud.URL, false) + `
resource "restate_cloud_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)Role binding needs an account or organization scope.*account_id`),
		}},
	})
}
