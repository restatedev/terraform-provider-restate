package provider_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/restatedev/terraform-provider-restate/internal/testutil"
)

func directoryTestFake(t *testing.T) *testutil.CloudFake {
	t.Helper()
	cloud := cloudFake(t)
	cloud.OrganizationManagementKey = true
	return cloud
}

func TestCloudOrganizationGroupDataSource(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := directoryTestFake(t)
	cloud.OrgGroups = []testutil.FakeOrgGroup{
		{ID: "grp_platform", Name: "platform", Status: "ACTIVE"},
		{ID: "grp_legacy", Name: "legacy", Status: "ARCHIVED"},
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_group" "lookup" {
  name = "platform"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.restate_cloud_organization_group.lookup", "id", "grp_platform"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_group.lookup", "name", "platform"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_group.lookup", "status", "ACTIVE"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_group.lookup", "include_archived", "false"),
			),
		}},
	})
}

func TestCloudOrganizationGroupDataSourceArchivedHandling(t *testing.T) {
	t.Run("zero matches hints at archived group", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := directoryTestFake(t)
		cloud.OrgGroups = []testutil.FakeOrgGroup{{ID: "grp_old", Name: "platform", Status: "ARCHIVED"}}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_group" "lookup" {
  name = "platform"
}
`,
				ExpectError: regexp.MustCompile(`(?s)not found.*ARCHIVED.*include_archived = true`),
			}},
		})
	})

	t.Run("include_archived matches", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := directoryTestFake(t)
		cloud.OrgGroups = []testutil.FakeOrgGroup{{ID: "grp_old", Name: "platform", Status: "ARCHIVED"}}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_group" "lookup" {
  name             = "platform"
  include_archived = true
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.restate_cloud_organization_group.lookup", "id", "grp_old"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_group.lookup", "status", "ARCHIVED"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_group.lookup", "include_archived", "true"),
				),
			}},
		})
	})

	t.Run("absent status is not invented as active", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := directoryTestFake(t)
		cloud.OrgGroups = []testutil.FakeOrgGroup{{ID: "grp_future", Name: "platform"}}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_group" "lookup" {
  name             = "platform"
  include_archived = true
}
`,
				ExpectError: regexp.MustCompile(`Restate Cloud organization group not found`),
			}},
		})
	})

	t.Run("multiple matches list candidate IDs", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := directoryTestFake(t)
		cloud.OrgGroups = []testutil.FakeOrgGroup{
			{ID: "grp_a", Name: "platform", Status: "ACTIVE"},
			{ID: "grp_b", Name: "platform", Status: "ACTIVE"},
		}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_group" "lookup" {
  name = "platform"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Multiple.*grp_a \(ACTIVE\).*grp_b \(ACTIVE\)`),
			}},
		})
	})
}

func TestCloudOrganizationGroupsDataSource(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := directoryTestFake(t)
	cloud.OrgGroups = []testutil.FakeOrgGroup{
		{ID: "grp_9", Name: "legacy", Status: "ARCHIVED"},
		{ID: "grp_2", Name: "platform", Status: "ACTIVE"},
		{ID: "grp_3", Name: "alpha", Status: "ACTIVE"},
		{ID: "grp_1", Name: "aaa", Status: "ARCHIVED"},
		// An absent or unknown future status must never be invented as ACTIVE or admitted as archived.
		{ID: "grp_future", Name: "future", Status: ""},
	}
	config := func(includeArchived string) string {
		return organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_groups" "all" {
  include_archived = ` + includeArchived + `
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{
			{
				Config: config("true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.#", "4"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.0.id", "grp_3"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.0.name", "alpha"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.0.status", "ACTIVE"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.1.id", "grp_2"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.2.id", "grp_1"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.2.status", "ARCHIVED"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.3.id", "grp_9"),
				),
			},
			{
				Config: config("false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.#", "2"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.0.id", "grp_3"),
					resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.1.id", "grp_2"),
				),
			},
		},
	})
}

func TestCloudOrganizationGroupsDataSourceOnAnEmptyDirectory(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := directoryTestFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_groups" "all" {}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "groups.#", "0"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_groups.all", "include_archived", "true"),
			),
		}},
	})
}

func TestCloudOrganizationUserDataSource(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := directoryTestFake(t)
	cloud.OrgUsers = []testutil.FakeOrgUser{
		{ID: "usr_1", Email: "alice@example.com"},
		{ID: "usr_2", Email: "bob@example.com"},
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_user" "lookup" {
  email = "ALICE@example.com"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.restate_cloud_organization_user.lookup", "id", "usr_1"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_user.lookup", "email", "ALICE@example.com"),
			),
		}},
	})
}

func TestCloudOrganizationUserDataSourceFailures(t *testing.T) {
	t.Run("no match", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := directoryTestFake(t)
		cloud.OrgUsers = []testutil.FakeOrgUser{{ID: "usr_1", Email: "alice@example.com"}}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_user" "lookup" {
  email = "nobody@example.com"
}
`,
				ExpectError: regexp.MustCompile(`(?s)user not found.*nobody@example.com`),
			}},
		})
	})

	t.Run("multiple matches list candidate IDs", func(t *testing.T) {
		clearProviderEnvironment(t)
		cloud := directoryTestFake(t)
		cloud.OrgUsers = []testutil.FakeOrgUser{
			{ID: "usr_b", Email: "same@example.com"},
			{ID: "usr_a", Email: "same@example.com"},
		}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: protocolProviders(),
			Steps: []resource.TestStep{{
				Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_user" "lookup" {
  email = "same@example.com"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Multiple.*usr_a.*usr_b`),
			}},
		})
	})
}

func TestCloudOrganizationUsersDataSource(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := directoryTestFake(t)
	cloud.OrgUsers = []testutil.FakeOrgUser{
		{ID: "usr_b", Email: "b@example.com"},
		{ID: "usr_c", Email: "a@example.com"},
		{ID: "usr_a", Email: "a@example.com"},
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_users" "all" {}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.restate_cloud_organization_users.all", "users.#", "3"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_users.all", "users.0.id", "usr_a"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_users.all", "users.0.email", "a@example.com"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_users.all", "users.1.id", "usr_c"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_users.all", "users.2.id", "usr_b"),
			),
		}},
	})
}

func TestCloudOrganizationUsersDataSourceReportsAbsentEmailAsEmpty(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := directoryTestFake(t)
	cloud.OrgUsers = []testutil.FakeOrgUser{
		{ID: "usr_none"},
		{ID: "usr_a", Email: "a@example.com"},
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: organizationManagementProviderConfig(cloud.URL, false) + `
data "restate_cloud_organization_users" "all" {}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.restate_cloud_organization_users.all", "users.#", "2"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_users.all", "users.0.id", "usr_none"),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_users.all", "users.0.email", ""),
				resource.TestCheckResourceAttr("data.restate_cloud_organization_users.all", "users.1.email", "a@example.com"),
			),
		}},
	})
}

func TestCloudDirectoryDataSourceRejectsAnAccountKey(t *testing.T) {
	clearProviderEnvironment(t)
	cloud := cloudFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protocolProviders(),
		Steps: []resource.TestStep{{
			Config: organizationManagementProviderConfig(cloud.URL, true) + `
data "restate_cloud_organization_groups" "all" {}
`,
			ExpectError: regexp.MustCompile(`(?s)needs an organization management API key.*rst:role::OrganizationManagementAccess`),
		}},
	})
}
