package cloud_test

import (
	"context"
	"testing"

	"github.com/restatedev/terraform-provider-restate/internal/testutil"
	"github.com/restatedev/terraform-provider-restate/pkg/api/cloud"
)

func TestListOrganizationGroups(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("ListOrganizationGroups", testutil.JSON(`{"groups":[
	  {"groupId":"grp_active","name":"platform","status":"ACTIVE"},
	  {"groupId":"grp_old","name":"legacy","status":"ARCHIVED"},
	  {"groupId":"grp_no_status","name":"unknown"}
	]}`))

	groups, err := newClient(t, server).ListOrganizationGroups(context.Background())
	if err != nil {
		t.Fatalf("ListOrganizationGroups: %v", err)
	}
	if len(groups) != 3 {
		t.Fatalf("got %d groups, want 3", len(groups))
	}
	if groups[0] != (cloud.OrganizationGroup{ID: "grp_active", Name: "platform", Status: "ACTIVE"}) {
		t.Errorf("group 0 = %+v", groups[0])
	}
	if groups[1].Status != "ARCHIVED" {
		t.Errorf("group 1 status = %q, want ARCHIVED", groups[1].Status)
	}
	// An absent status stays empty: the facade must not invent ACTIVE for a newer or malformed server.
	if groups[2].Status != "" {
		t.Errorf("group 2 status = %q, want empty when the API omits it", groups[2].Status)
	}
	request := server.LastRequest()
	if request.Path != "/ListOrganizationGroups" {
		t.Errorf("path = %q, want /ListOrganizationGroups without an account prefix", request.Path)
	}
	if request.Authorization != "Bearer "+testKey {
		t.Errorf("Authorization = %q", request.Authorization)
	}
}

func TestListOrganizationUsersToleratesAnAbsentEmail(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("ListOrganizationUsers", testutil.JSON(`{"users":[
	  {"userId":"usr_one","email":"one@example.com"},
	  {"userId":"usr_two"}
	]}`))

	users, err := newClient(t, server).ListOrganizationUsers(context.Background())
	if err != nil {
		t.Fatalf("ListOrganizationUsers: %v", err)
	}
	want := []cloud.OrganizationUser{
		{ID: "usr_one", Email: "one@example.com"},
		{ID: "usr_two", Email: ""},
	}
	if len(users) != len(want) {
		t.Fatalf("got %d users, want %d", len(users), len(want))
	}
	for index := range want {
		if users[index] != want[index] {
			t.Errorf("user %d = %+v, want %+v", index, users[index], want[index])
		}
	}
	if path := server.LastRequest().Path; path != "/ListOrganizationUsers" {
		t.Errorf("path = %q", path)
	}
}

func TestListAccounts(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("ListAccounts", testutil.JSON(`{"accounts":[
	  {"accountId":"acc_one","name":"one","organizationId":"org_1","ownershipType":"OWNED","roles":["restate/AccountAdmin"]},
	  {"accountId":"acc_two","name":"two"}
	]}`))

	accounts, err := newClient(t, server).ListAccounts(context.Background())
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	if len(accounts) != 2 {
		t.Fatalf("got %d accounts, want 2", len(accounts))
	}
	first := accounts[0]
	if first.ID != "acc_one" || first.Name != "one" || first.OrganizationID != "org_1" || first.OwnershipType != "OWNED" {
		t.Errorf("account 0 = %+v", first)
	}
	if len(first.Roles) != 1 || first.Roles[0] != "restate/AccountAdmin" {
		t.Errorf("account 0 roles = %v", first.Roles)
	}
	second := accounts[1]
	if second.ID != "acc_two" || second.OrganizationID != "" || second.OwnershipType != "" || len(second.Roles) != 0 {
		t.Errorf("account 1 = %+v", second)
	}
	if path := server.LastRequest().Path; path != "/ListAccounts" {
		t.Errorf("path = %q", path)
	}
}

func TestListOrganizationGroupsSurfacesAnError(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("ListOrganizationGroups", testutil.Error(403, "not an organization key"))

	if _, err := newClient(t, server).ListOrganizationGroups(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
}
