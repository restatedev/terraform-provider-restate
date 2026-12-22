package provider_test

import (
	"fmt"
	"regexp"
	"slices"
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

func organizationManagementProviderConfigForAccount(cloudURL, accountID string) string {
	return providerBlock(map[string]string{
		"cloud_api_url":      cloudURL,
		"account_id":         accountID,
		"management_api_key": "key_organization_management",
	})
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

func checkBindingRoles(cloud *testutil.CloudFake, scopeKind, accountID, organizationID, subjectKind, userID, groupID string, want []string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		binding := cloud.RoleBinding(scopeKind, accountID, organizationID, subjectKind, userID, groupID)
		if binding == nil {
			return fmt.Errorf("role binding missing for %s/%s/%s/%s", scopeKind, accountID+organizationID, subjectKind, userID+groupID)
		}
		got := append([]string{}, binding.Roles...)
		slices.Sort(got)
		expected := append([]string{}, want...)
		slices.Sort(expected)
		if !slices.Equal(got, expected) {
			return fmt.Errorf("binding roles = %v, want %v", got, expected)
		}
		return nil
	}
}

func TestCloudAccountRoleBindingUserLifecycle(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)

	config := func(roles string) string {
		return organizationManagementProviderConfig(cloud.URL, true) + fmt.Sprintf(`
resource "restate_cloud_account_role_binding" "test" {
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
					resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "id", testProviderAccountID+"/user/usr_1"),
					resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "account_id", testProviderAccountID),
					resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "user_id", "usr_1"),
					resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "roles.#", "1"),
					resource.TestCheckTypeSetElemAttr("restate_cloud_account_role_binding.test", "roles.*", "restate/AccountAdmin"),
					resource.TestCheckResourceAttrSet("restate_cloud_account_role_binding.test", "revision"),
				),
			},
			{
				Config: config(`"restate/AccountAdmin", "restate/AccountReadOnly"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_account_role_binding.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "id", testProviderAccountID+"/user/usr_1"),
					resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "roles.#", "2"),
					checkBindingRoles(cloud, "ACCOUNT", testProviderAccountID, "", "USER", "usr_1", "", []string{"restate/AccountAdmin", "restate/AccountReadOnly"}),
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

func TestCloudAccountRoleBindingGroupAndMembers(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)

	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_account_role_binding" "group" {
  group_id = "grp_1"
  roles    = ["custom/Reader"]
}

resource "restate_cloud_account_role_binding" "members" {
  organization_members = true
  roles                = ["restate/AccountReadOnly"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("restate_cloud_account_role_binding.group", "id", testProviderAccountID+"/group/grp_1"),
				resource.TestCheckResourceAttr("restate_cloud_account_role_binding.members", "id", testProviderAccountID+"/organization_members"),
				resource.TestCheckResourceAttr("restate_cloud_account_role_binding.members", "organization_members", "true"),
				resource.TestCheckResourceAttr("restate_cloud_account_role_binding.members", "account_id", testProviderAccountID),
				checkBindingRoles(cloud, "ACCOUNT", testProviderAccountID, "", "GROUP", "", "grp_1", []string{"custom/Reader"}),
				checkBindingRoles(cloud, "ACCOUNT", testProviderAccountID, "", "ORGANIZATION_MEMBERS", "", "", []string{"restate/AccountReadOnly"}),
			),
		}},
		CheckDestroy: func(state *terraform.State) error {
			if err := roleBindingGone(cloud, "ACCOUNT", testProviderAccountID, "", "GROUP", "", "grp_1")(state); err != nil {
				return err
			}
			return roleBindingGone(cloud, "ACCOUNT", testProviderAccountID, "", "ORGANIZATION_MEMBERS", "", "")(state)
		},
	})
}

func TestCloudAccountRoleBindingIgnoresInheritedOrganizationBinding(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	cloud.SetRoleBinding("ORGANIZATION", "", "org_1", "GROUP", "", "grp_1", []string{"restate/AccountAdmin"})

	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_account_role_binding" "test" {
  group_id = "grp_1"
  roles    = ["restate/AccountReadOnly"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "id", testProviderAccountID+"/group/grp_1"),
				resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "roles.#", "1"),
				resource.TestCheckTypeSetElemAttr("restate_cloud_account_role_binding.test", "roles.*", "restate/AccountReadOnly"),
				checkBindingRoles(cloud, "ACCOUNT", testProviderAccountID, "", "GROUP", "", "grp_1", []string{"restate/AccountReadOnly"}),
				checkBindingRoles(cloud, "ORGANIZATION", "", "org_1", "GROUP", "", "grp_1", []string{"restate/AccountAdmin"}),
			),
		}},
	})
}

func TestCloudAccountRoleBindingCreateRefusesExisting(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	cloud.SetRoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", "", []string{"restate/AccountReadOnly"})

	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_account_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: config,
			ExpectError: regexp.MustCompile(`(?s)already exists.*terraform import restate_cloud_account_role_binding\.<resource_name> ` +
				testProviderAccountID + `/user/usr_1`),
		}},
	})

	if binding := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", ""); binding == nil || len(binding.Roles) != 1 || binding.Roles[0] != "restate/AccountReadOnly" {
		t.Errorf("existing binding was changed by a refused create: %+v", binding)
	}
}

func TestCloudAccountRoleBindingConflictsAndDrift(t *testing.T) {
	t.Run("update conflict", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		config := func(roles string) string {
			return organizationManagementProviderConfig(cloud.URL, true) + fmt.Sprintf(`
resource "restate_cloud_account_role_binding" "test" {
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

	t.Run("delete conflict", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_account_role_binding" "test" {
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

	t.Run("out of band removal recreates", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_account_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{
				{Config: config},
				{
					PreConfig: func() {
						cloud.DeleteRoleBindingOutOfBand("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", "")
					},
					Config: config,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_account_role_binding.test", plancheck.ResourceActionCreate)},
					},
					Check: resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "id", testProviderAccountID+"/user/usr_1"),
				},
			},
		})
	})
}

func TestCloudAccountRoleBindingReplacesOnSubjectAndProviderAccountChange(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	cloud.AllowAccountID("acc_second")

	config := func(providerAccount, userID string) string {
		return organizationManagementProviderConfigForAccount(cloud.URL, providerAccount) + fmt.Sprintf(`
resource "restate_cloud_account_role_binding" "test" {
  user_id = %q
  roles   = ["restate/AccountAdmin"]
}
`, userID)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{
				Config: config(testProviderAccountID, "usr_1"),
				Check:  resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "id", testProviderAccountID+"/user/usr_1"),
			},
			{
				Config: config(testProviderAccountID, "usr_2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_account_role_binding.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "id", testProviderAccountID+"/user/usr_2"),
					roleBindingGone(cloud, "ACCOUNT", testProviderAccountID, "", "USER", "usr_1", ""),
				),
			},
			{
				Config: config("acc_second", "usr_2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_account_role_binding.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "id", "acc_second/user/usr_2"),
					resource.TestCheckResourceAttr("restate_cloud_account_role_binding.test", "account_id", "acc_second"),
					roleBindingGone(cloud, "ACCOUNT", testProviderAccountID, "", "USER", "usr_2", ""),
				),
			},
		},
	})
}

func TestCloudAccountRoleBindingImportAllFormats(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		importID string
	}{
		{
			name: "user",
			body: `
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]`,
			importID: testProviderAccountID + "/user/usr_1",
		},
		{
			name: "group",
			body: `
  group_id = "grp_1"
  roles    = ["custom/Reader"]`,
			importID: testProviderAccountID + "/group/grp_1",
		},
		{
			name: "organization_members",
			body: `
  organization_members = true
  roles                = ["restate/AccountReadOnly"]`,
			importID: testProviderAccountID + "/organization_members",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearProviderEnvironment(t)
			cloud := roleBindingTestFake(t)
			config := organizationManagementProviderConfig(cloud.URL, true) +
				"\nresource \"restate_cloud_account_role_binding\" \"test\" {" + tt.body + "\n}\n"
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: protocolProviders(),
				Steps: []resource.TestStep{
					{Config: config},
					{
						Config:            config,
						ResourceName:      "restate_cloud_account_role_binding.test",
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

func TestCloudAccountRoleBindingImportRejectsInvalidID(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_account_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{Config: config},
			{
				Config:        config,
				ResourceName:  "restate_cloud_account_role_binding.test",
				ImportState:   true,
				ImportStateId: "account/" + testProviderAccountID + "/user/usr_1",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
		},
	})
}

func TestCloudAccountRoleBindingReReadFailuresRetainState(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		cloud.FailRoleBindingReadAfterPut = true
		config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_account_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config: config,
				ExpectError: regexp.MustCompile(`(?s)was created but could not be read back.*terraform import\s+` +
					`restate_cloud_account_role_binding\.<resource_name>\s+` + testProviderAccountID + `/user/usr_1`),
			}},
		})
		if binding := cloud.RoleBinding("ACCOUNT", testProviderAccountID, "", "USER", "usr_1", ""); binding != nil {
			t.Errorf("failed create did not retain state for cleanup; binding remains: %+v", binding)
		}
	})

	t.Run("update", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		config := func(roles string) string {
			return organizationManagementProviderConfig(cloud.URL, true) + fmt.Sprintf(`
resource "restate_cloud_account_role_binding" "test" {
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
						resource.TestCheckResourceAttrWith("restate_cloud_account_role_binding.test", "revision", func(got string) error {
							if got == "" || got != revAfterUpdate {
								return fmt.Errorf("revision = %q, want %q", got, revAfterUpdate)
							}
							return nil
						}),
						resource.TestCheckTypeSetElemAttr("restate_cloud_account_role_binding.test", "roles.*", "restate/AccountAdmin"),
						resource.TestCheckTypeSetElemAttr("restate_cloud_account_role_binding.test", "roles.*", "restate/AccountReadOnly"),
					),
				},
			},
		})
	})
}

func TestCloudAccountRoleBindingValidateConfig(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		expectError *regexp.Regexp
	}{
		{
			name:        "no subject",
			body:        `roles = ["restate/AccountAdmin"]`,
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
			name: "organization owner rejected",
			body: `
  user_id = "usr_1"
  roles   = ["restate/OrganizationOwner"]`,
			expectError: regexp.MustCompile(`Organization role at account scope`),
		},
		{
			name: "organization viewer rejected",
			body: `
  user_id = "usr_1"
  roles   = ["restate/OrganizationViewer"]`,
			expectError: regexp.MustCompile(`Organization role at account scope`),
		},
		{
			name: "empty roles",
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
				"\nresource \"restate_cloud_account_role_binding\" \"test\" {\n" + tt.body + "\n}\n"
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

func TestCloudAccountRoleBindingRequiresAccountWhenProviderOmitsIt(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	config := organizationManagementProviderConfig(cloud.URL, false) + `
resource "restate_cloud_account_role_binding" "test" {
  user_id = "usr_1"
  roles   = ["restate/AccountAdmin"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)Account role binding needs an account_id`),
		}},
	})
}

func TestCloudOrganizationRoleBindingLifecycle(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)

	step1 := organizationManagementProviderConfig(cloud.URL, false) + `
resource "restate_cloud_organization_role_binding" "engineering" {
  organization_id       = "org_1"
  group_id              = "grp_1"
  organization_roles    = ["restate/OrganizationViewer"]
  default_account_roles = ["restate/AccountOperator"]
}

resource "restate_cloud_organization_role_binding" "owner" {
  organization_id    = "org_1"
  user_id            = "usr_1"
  organization_roles = ["restate/OrganizationOwner"]
}

resource "restate_cloud_organization_role_binding" "defaults_only" {
  organization_id       = "org_1"
  group_id              = "grp_2"
  default_account_roles = ["restate/AccountReadOnly"]
}

resource "restate_cloud_organization_role_binding" "explicit_empty" {
  organization_id       = "org_1"
  user_id               = "usr_2"
  organization_roles    = ["restate/OrganizationViewer"]
  default_account_roles = []
}
`
	step2 := organizationManagementProviderConfig(cloud.URL, false) + `
resource "restate_cloud_organization_role_binding" "engineering" {
  organization_id    = "org_1"
  group_id           = "grp_1"
  organization_roles = ["restate/OrganizationOwner"]
}

resource "restate_cloud_organization_role_binding" "owner" {
  organization_id    = "org_1"
  user_id            = "usr_1"
  organization_roles = ["restate/OrganizationOwner"]
}

resource "restate_cloud_organization_role_binding" "defaults_only" {
  organization_id       = "org_1"
  group_id              = "grp_2"
  default_account_roles = ["restate/AccountReadOnly"]
}

resource "restate_cloud_organization_role_binding" "explicit_empty" {
  organization_id       = "org_1"
  user_id               = "usr_2"
  organization_roles    = ["restate/OrganizationViewer"]
  default_account_roles = []
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{
				Config: step1,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("restate_cloud_organization_role_binding.engineering", "id", "org_1/group/grp_1"),
					resource.TestCheckTypeSetElemAttr("restate_cloud_organization_role_binding.engineering", "organization_roles.*", "restate/OrganizationViewer"),
					resource.TestCheckTypeSetElemAttr("restate_cloud_organization_role_binding.engineering", "default_account_roles.*", "restate/AccountOperator"),
					checkBindingRoles(cloud, "ORGANIZATION", "", "org_1", "GROUP", "", "grp_1", []string{"restate/AccountOperator", "restate/OrganizationViewer"}),
					resource.TestCheckResourceAttr("restate_cloud_organization_role_binding.owner", "id", "org_1/user/usr_1"),
					resource.TestCheckNoResourceAttr("restate_cloud_organization_role_binding.owner", "default_account_roles"),
					resource.TestCheckResourceAttr("restate_cloud_organization_role_binding.defaults_only", "id", "org_1/group/grp_2"),
					resource.TestCheckNoResourceAttr("restate_cloud_organization_role_binding.defaults_only", "organization_roles"),
					resource.TestCheckResourceAttr("restate_cloud_organization_role_binding.explicit_empty", "default_account_roles.#", "0"),
				),
			},
			{
				// Removing default_account_roles updates the combined record in place with no drift.
				Config: step2,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("restate_cloud_organization_role_binding.engineering", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("restate_cloud_organization_role_binding.engineering", "default_account_roles"),
					checkBindingRoles(cloud, "ORGANIZATION", "", "org_1", "GROUP", "", "grp_1", []string{"restate/OrganizationOwner"}),
				),
			},
			{
				// Confirm neither omitted null nor explicit [] causes drift on refresh.
				Config: step2,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			for _, check := range []resource.TestCheckFunc{
				roleBindingGone(cloud, "ORGANIZATION", "", "org_1", "GROUP", "", "grp_1"),
				roleBindingGone(cloud, "ORGANIZATION", "", "org_1", "USER", "usr_1", ""),
				roleBindingGone(cloud, "ORGANIZATION", "", "org_1", "GROUP", "", "grp_2"),
				roleBindingGone(cloud, "ORGANIZATION", "", "org_1", "USER", "usr_2", ""),
			} {
				if err := check(state); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

func TestCloudOrganizationRoleBindingImportAndConflicts(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	config := func(defaultRoles string) string {
		return organizationManagementProviderConfig(cloud.URL, false) + fmt.Sprintf(`
resource "restate_cloud_organization_role_binding" "group" {
  organization_id       = "org_1"
  group_id              = "grp_1"
  organization_roles    = ["restate/OrganizationViewer"]
  default_account_roles = [%s]
}

resource "restate_cloud_organization_role_binding" "user" {
  organization_id    = "org_1"
  user_id            = "usr_1"
  organization_roles = ["restate/OrganizationOwner"]
}
`, defaultRoles)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{Config: config(`"restate/AccountOperator"`)},
			{
				Config:            config(`"restate/AccountOperator"`),
				ResourceName:      "restate_cloud_organization_role_binding.group",
				ImportState:       true,
				ImportStateId:     "org_1/group/grp_1",
				ImportStateVerify: true,
			},
			{
				Config:            config(`"restate/AccountOperator"`),
				ResourceName:      "restate_cloud_organization_role_binding.user",
				ImportState:       true,
				ImportStateId:     "org_1/user/usr_1",
				ImportStateVerify: true,
			},
			{
				Config:        config(`"restate/AccountOperator"`),
				ResourceName:  "restate_cloud_organization_role_binding.group",
				ImportState:   true,
				ImportStateId: "organization/org_1/group/grp_1",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
			{
				PreConfig:   func() { cloud.ConflictOnPutRoleBinding = true },
				Config:      config(`"restate/AccountAdmin"`),
				ExpectError: regexp.MustCompile(`(?s)changed\s+outside\s+Terraform;\s+refresh\s+and\s+re-apply`),
			},
		},
	})
}

func TestCloudOrganizationRoleBindingCreateRefusesExistingAndRetainsStateOnReReadFailure(t *testing.T) {
	t.Run("already exists", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		cloud.SetRoleBinding("ORGANIZATION", "", "org_1", "GROUP", "", "grp_1", []string{"restate/OrganizationViewer", "restate/AccountOperator"})
		config := organizationManagementProviderConfig(cloud.URL, false) + `
resource "restate_cloud_organization_role_binding" "test" {
  organization_id    = "org_1"
  group_id           = "grp_1"
  organization_roles = ["restate/OrganizationOwner"]
}
`
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)already exists.*terraform import restate_cloud_organization_role_binding\.<resource_name> org_1/group/grp_1`),
			}},
		})
	})

	t.Run("create re-read failure retains state", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		cloud.FailRoleBindingReadAfterPut = true
		config := organizationManagementProviderConfig(cloud.URL, false) + `
resource "restate_cloud_organization_role_binding" "test" {
  organization_id    = "org_1"
  group_id           = "grp_1"
  organization_roles = ["restate/OrganizationViewer"]
}
`
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config: config,
				ExpectError: regexp.MustCompile(`(?s)was created but could not be read back.*terraform import\s+` +
					`restate_cloud_organization_role_binding\.<resource_name>\s+org_1/group/grp_1`),
			}},
		})
		if binding := cloud.RoleBinding("ORGANIZATION", "", "org_1", "GROUP", "", "grp_1"); binding != nil {
			t.Errorf("failed create did not retain state for cleanup; binding remains: %+v", binding)
		}
	})

	t.Run("update re-read failure retains state", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		config := func(acctRole string) string {
			return organizationManagementProviderConfig(cloud.URL, false) + fmt.Sprintf(`
resource "restate_cloud_organization_role_binding" "test" {
  organization_id       = "org_1"
  group_id              = "grp_1"
  organization_roles    = ["restate/OrganizationViewer"]
  default_account_roles = [%q]
}
`, acctRole)
		}
		var revAfterUpdate string
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{
				{Config: config("restate/AccountReadOnly")},
				{
					PreConfig:   func() { cloud.FailRoleBindingReadAfterPut = true },
					Config:      config("restate/AccountOperator"),
					ExpectError: regexp.MustCompile(`(?s)was updated but could not be read back.*terraform refresh`),
				},
				{
					PreConfig: func() {
						cloud.FailRoleBindingReadAfterPut = false
						revAfterUpdate = cloud.RoleBinding("ORGANIZATION", "", "org_1", "GROUP", "", "grp_1").Revision
					},
					Config: config("restate/AccountOperator"),
					Check: resource.TestCheckResourceAttrWith("restate_cloud_organization_role_binding.test", "revision", func(got string) error {
						if got == "" || got != revAfterUpdate {
							return fmt.Errorf("revision = %q, want %q", got, revAfterUpdate)
						}
						return nil
					}),
				},
			},
		})
	})

	t.Run("delete conflict", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := roleBindingTestFake(t)
		config := organizationManagementProviderConfig(cloud.URL, false) + `
resource "restate_cloud_organization_role_binding" "test" {
  organization_id    = "org_1"
  group_id           = "grp_1"
  organization_roles = ["restate/OrganizationViewer"]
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

func TestCloudOrganizationRoleBindingImportRejectsUnclassifiedCustomRole(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := roleBindingTestFake(t)
	cloud.SetRoleBinding("ORGANIZATION", "", "org_1", "GROUP", "", "grp_1", []string{"custom/MysteryRole"})
	config := organizationManagementProviderConfig(cloud.URL, false) + `
resource "restate_cloud_organization_role_binding" "test" {
  organization_id    = "org_1"
  group_id           = "grp_1"
  organization_roles = ["restate/OrganizationViewer"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config:        config,
			ResourceName:  "restate_cloud_organization_role_binding.test",
			ImportState:   true,
			ImportStateId: "org_1/group/grp_1",
			ExpectError:   regexp.MustCompile(`Cannot classify organization role binding role`),
		}},
	})
}

func TestCloudOrganizationRoleBindingValidateConfig(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		expectError *regexp.Regexp
	}{
		{
			name: "no subject",
			body: `
  organization_id    = "org_1"
  organization_roles = ["restate/OrganizationViewer"]`,
			expectError: regexp.MustCompile(`Exactly one role binding subject is required`),
		},
		{
			name: "two subjects",
			body: `
  organization_id    = "org_1"
  user_id            = "usr_1"
  group_id           = "grp_1"
  organization_roles = ["restate/OrganizationViewer"]`,
			expectError: regexp.MustCompile(`Exactly one role binding subject is required`),
		},
		{
			name: "account role in organization_roles",
			body: `
  organization_id    = "org_1"
  group_id           = "grp_1"
  organization_roles = ["restate/AccountAdmin"]`,
			expectError: regexp.MustCompile(`Account role in organization_roles`),
		},
		{
			name: "organization role in default_account_roles",
			body: `
  organization_id       = "org_1"
  group_id              = "grp_1"
  default_account_roles = ["restate/OrganizationOwner"]`,
			expectError: regexp.MustCompile(`Organization role in default_account_roles`),
		},
		{
			name: "duplicate role across both sets",
			body: `
  organization_id       = "org_1"
  group_id              = "grp_1"
  organization_roles    = ["custom/Role"]
  default_account_roles = ["custom/Role"]`,
			expectError: regexp.MustCompile(`Duplicate role across organization_roles and default_account_roles`),
		},
		{
			name: "both omitted",
			body: `
  organization_id = "org_1"
  group_id        = "grp_1"`,
			expectError: regexp.MustCompile(`At least one role is required`),
		},
		{
			name: "both empty",
			body: `
  organization_id       = "org_1"
  group_id              = "grp_1"
  organization_roles    = []
  default_account_roles = []`,
			expectError: regexp.MustCompile(`At least one role is required`),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearProviderEnvironment(t)
			cloud := roleBindingTestFake(t)
			config := organizationManagementProviderConfig(cloud.URL, false) +
				"\nresource \"restate_cloud_organization_role_binding\" \"test\" {" + tt.body + "\n}\n"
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

func TestCloudRoleBindingsRejectNonOrganizationManagementKeys(t *testing.T) {
	t.Run("account binding with account key", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := cloudFake(t)
		config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_account_role_binding" "test" {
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

	t.Run("organization binding with region grant key", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := cloudFake(t)
		cloud.OrganizationKey = true
		config := organizationManagementProviderConfig(cloud.URL, true) + `
resource "restate_cloud_organization_role_binding" "test" {
  organization_id    = "org_1"
  group_id           = "grp_1"
  organization_roles = ["restate/OrganizationViewer"]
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
