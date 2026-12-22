package cloud_test

import (
	"context"
	"strings"
	"testing"

	"github.com/restatedev/terraform-provider-restate/internal/testutil"
	"github.com/restatedev/terraform-provider-restate/pkg/api"
	"github.com/restatedev/terraform-provider-restate/pkg/api/cloud"
)

func TestRoleBindingsGetFiltersInheritedEntries(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("ListRoleBindings", testutil.JSON(`{"items":[
	  {
	    "scope":{"kind":"ORGANIZATION","organizationId":"org_1"},
	    "subject":{"kind":"USER","userId":"usr_1"},
	    "roles":["restate/AccountAdmin"],
	    "inheritedFrom":{"kind":"ORGANIZATION","organizationId":"org_1"}
	  },
	  {
	    "scope":{"kind":"ACCOUNT","accountId":"acc_1a2b3c"},
	    "subject":{"kind":"USER","userId":"usr_1"},
	    "roles":["restate/AccountReadOnly"],
	    "revision":"rev_2"
	  }
	]}`))

	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: testAccountID}
	subject := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser, UserID: "usr_1"}
	got, err := newClient(t, server).RoleBindings().Get(context.Background(), scope, subject)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Scope != scope || got.Subject != subject {
		t.Errorf("returned target = %+v %+v", got.Scope, got.Subject)
	}
	if got.Revision != "rev_2" {
		t.Errorf("Revision = %q, want the direct entry's revision", got.Revision)
	}
	if len(got.Roles) != 1 || got.Roles[0] != "restate/AccountReadOnly" {
		t.Errorf("Roles = %v, want only the direct account binding", got.Roles)
	}
	if got.InheritedFrom != nil {
		t.Errorf("InheritedFrom = %+v, want nil after filtering", got.InheritedFrom)
	}

	var body struct {
		Scope   map[string]string `json:"scope"`
		Subject map[string]string `json:"subject"`
	}
	server.LastRequest().DecodeBody(t, &body)
	if body.Scope["kind"] != "ACCOUNT" || body.Scope["accountId"] != testAccountID {
		t.Errorf("request scope = %v", body.Scope)
	}
	if body.Subject["kind"] != "USER" || body.Subject["userId"] != "usr_1" {
		t.Errorf("request subject = %v", body.Subject)
	}
}

func TestRoleBindingsGetReturnsAnEmptyBindingWithItsRevision(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("ListRoleBindings", testutil.JSON(`{"items":[{
	  "scope":{"kind":"ACCOUNT","accountId":"acc_1a2b3c"},
	  "subject":{"kind":"ORGANIZATION_MEMBERS"},
	  "roles":[],
	  "revision":"rev_7"
	}]}`))

	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: testAccountID}
	subject := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectOrganizationMembers}
	got, err := newClient(t, server).RoleBindings().Get(context.Background(), scope, subject)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(got.Roles) != 0 {
		t.Errorf("Roles = %v, want empty", got.Roles)
	}
	if got.Revision != "rev_7" {
		t.Errorf("Revision = %q, want rev_7", got.Revision)
	}
	if got.Subject.Kind != cloud.RoleBindingSubjectOrganizationMembers {
		t.Errorf("Subject = %+v", got.Subject)
	}
}

func TestRoleBindingsGetRejectsAResponseWithOnlyInheritedEntries(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("ListRoleBindings", testutil.JSON(`{"items":[{
	  "scope":{"kind":"ORGANIZATION","organizationId":"org_1"},
	  "subject":{"kind":"USER","userId":"usr_1"},
	  "roles":["restate/AccountAdmin"],
	  "inheritedFrom":{"kind":"ORGANIZATION","organizationId":"org_1"}
	}]}`))

	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: testAccountID}
	subject := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser, UserID: "usr_1"}
	got, err := newClient(t, server).RoleBindings().Get(context.Background(), scope, subject)
	if err == nil {
		t.Fatalf("Get returned %+v, want an error when no direct binding with a revision was returned", got)
	}
	if !strings.Contains(err.Error(), "no direct role binding") {
		t.Errorf("error = %v, want it to explain no direct entry was returned", err)
	}
}

func TestRoleBindingsGetRejectsADirectBindingWithoutRevision(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("ListRoleBindings", testutil.JSON(`{"items":[{
	  "scope":{"kind":"ACCOUNT","accountId":"acc_1a2b3c"},
	  "subject":{"kind":"USER","userId":"usr_1"},
	  "roles":["restate/AccountAdmin"]
	}]}`))

	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: testAccountID}
	subject := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser, UserID: "usr_1"}
	got, err := newClient(t, server).RoleBindings().Get(context.Background(), scope, subject)
	if err == nil {
		t.Fatalf("Get returned %+v, want an error for a direct binding without a revision", got)
	}
	if !strings.Contains(err.Error(), "without a revision") {
		t.Errorf("error = %v, want it to name the missing revision", err)
	}
}

// An inherited entry has no revision and lives at another scope. Filtering it before decoding means
// an inherited entry this provider version does not understand (for example a future subject kind)
// must not fail a Get or List that also carries the direct binding.
func TestRoleBindingsFiltersInheritedEntriesBeforeDecoding(t *testing.T) {
	response := `{"items":[
	  {
	    "scope":{"kind":"ORGANIZATION","organizationId":"org_1"},
	    "subject":{"kind":"FUTURE_SUBJECT","futureId":"future_1"},
	    "roles":["restate/AccountAdmin"],
	    "inheritedFrom":{"kind":"ORGANIZATION","organizationId":"org_1"}
	  },
	  {
	    "scope":{"kind":"ACCOUNT","accountId":"acc_1a2b3c"},
	    "subject":{"kind":"USER","userId":"usr_1"},
	    "roles":["restate/AccountReadOnly"],
	    "revision":"rev_2"
	  }
	]}`

	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: testAccountID}
	subject := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser, UserID: "usr_1"}

	getServer := testutil.NewAPIServer(t)
	getServer.On("ListRoleBindings", testutil.JSON(response))
	got, err := newClient(t, getServer).RoleBindings().Get(context.Background(), scope, subject)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(got.Roles) != 1 || got.Roles[0] != "restate/AccountReadOnly" || got.Revision != "rev_2" {
		t.Errorf("Get returned %+v, want the direct binding", got)
	}

	listServer := testutil.NewAPIServer(t)
	listServer.On("ListRoleBindings", testutil.JSON(response))
	bindings, err := newClient(t, listServer).RoleBindings().List(context.Background(), scope)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(bindings) != 1 || bindings[0].Subject.UserID != "usr_1" {
		t.Errorf("List returned %+v, want only the direct binding", bindings)
	}
}

func TestRoleBindingsListFiltersInheritedEntries(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("ListRoleBindings", testutil.JSON(`{"items":[
	  {
	    "scope":{"kind":"ORGANIZATION","organizationId":"org_1"},
	    "subject":{"kind":"GROUP","groupId":"grp_1"},
	    "roles":["restate/AccountAdmin"],
	    "inheritedFrom":{"kind":"ORGANIZATION","organizationId":"org_1"}
	  },
	  {
	    "scope":{"kind":"ACCOUNT","accountId":"acc_1a2b3c"},
	    "subject":{"kind":"GROUP","groupId":"grp_1"},
	    "roles":["restate/AccountReadOnly"],
	    "revision":"rev_3"
	  }
	]}`))

	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: testAccountID}
	got, err := newClient(t, server).RoleBindings().List(context.Background(), scope)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d bindings, want only the direct one: %+v", len(got), got)
	}
	if got[0].Subject.Kind != cloud.RoleBindingSubjectGroup || got[0].Subject.GroupID != "grp_1" {
		t.Errorf("Subject = %+v", got[0].Subject)
	}
	if got[0].Revision != "rev_3" || len(got[0].Roles) != 1 || got[0].Roles[0] != "restate/AccountReadOnly" {
		t.Errorf("binding = %+v", got[0])
	}
}

func TestRoleBindingsPutSendsConditionalWrite(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("PutRoleBinding", testutil.JSON(`{"binding":{
	  "scope":{"kind":"ORGANIZATION","organizationId":"org_1"},
	  "subject":{"kind":"GROUP","groupId":"grp_1"},
	  "roles":["restate/AccountAdmin","custom/Reader"],
	  "revision":"rev_8"
	}}`))

	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeOrganization, OrganizationID: "org_1"}
	subject := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectGroup, GroupID: "grp_1"}
	got, err := newClient(t, server).RoleBindings().Put(context.Background(), scope, subject,
		[]string{"restate/AccountAdmin", "custom/Reader"}, "rev_7")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if got.Revision != "rev_8" || len(got.Roles) != 2 || got.Subject.GroupID != "grp_1" {
		t.Errorf("returned binding = %+v", got)
	}

	var body struct {
		Scope            map[string]string `json:"scope"`
		Subject          map[string]string `json:"subject"`
		Roles            []string          `json:"roles"`
		ExpectedRevision string            `json:"expectedRevision"`
	}
	server.LastRequest().DecodeBody(t, &body)
	if body.Scope["kind"] != "ORGANIZATION" || body.Scope["organizationId"] != "org_1" {
		t.Errorf("request scope = %v", body.Scope)
	}
	if body.Subject["kind"] != "GROUP" || body.Subject["groupId"] != "grp_1" {
		t.Errorf("request subject = %v", body.Subject)
	}
	if body.ExpectedRevision != "rev_7" {
		t.Errorf("expectedRevision = %q, want rev_7", body.ExpectedRevision)
	}
	if len(body.Roles) != 2 || body.Roles[0] != "restate/AccountAdmin" || body.Roles[1] != "custom/Reader" {
		t.Errorf("roles = %v", body.Roles)
	}
}

func TestRoleBindingsPutOmitsEmptyExpectedRevisionAndSurfacesConflict(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("PutRoleBinding", testutil.Error(409, "binding changed"))

	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: testAccountID}
	subject := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectOrganizationMembers}
	_, err := newClient(t, server).RoleBindings().Put(context.Background(), scope, subject,
		[]string{"restate/AccountReadOnly"}, "")
	if err == nil {
		t.Fatal("expected a conflict error")
	}
	if !api.IsConflict(err) {
		t.Errorf("error = %v, want a 409 conflict", err)
	}
	var body map[string]any
	server.LastRequest().DecodeBody(t, &body)
	if _, present := body["expectedRevision"]; present {
		t.Errorf("request body included an empty expectedRevision: %v", body)
	}
}

func TestRoleBindingsDeleteIsConditionalAndTreatsNotFoundAsSuccess(t *testing.T) {
	server := testutil.NewAPIServer(t)
	server.On("DeleteRoleBinding", testutil.JSON(`{}`))

	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: testAccountID}
	subject := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser, UserID: "usr_1"}
	if err := newClient(t, server).RoleBindings().Delete(context.Background(), scope, subject, "rev_4"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	var body struct {
		ExpectedRevision string `json:"expectedRevision"`
	}
	server.LastRequest().DecodeBody(t, &body)
	if body.ExpectedRevision != "rev_4" {
		t.Errorf("expectedRevision = %q, want rev_4", body.ExpectedRevision)
	}

	missing := testutil.NewAPIServer(t)
	missing.On("DeleteRoleBinding", testutil.Error(404, "binding not found"))
	if err := newClient(t, missing).RoleBindings().Delete(context.Background(), scope, subject, "rev_4"); err != nil {
		t.Errorf("a 404 delete should be success, got %v", err)
	}

	conflict := testutil.NewAPIServer(t)
	conflict.On("DeleteRoleBinding", testutil.Error(409, "binding changed"))
	err := newClient(t, conflict).RoleBindings().Delete(context.Background(), scope, subject, "rev_4")
	if err == nil || !api.IsConflict(err) {
		t.Errorf("a stale delete error = %v, want a 409 conflict", err)
	}
}

func TestRoleBindingsRejectsInvalidTargetsBeforeSendingARequest(t *testing.T) {
	server := testutil.NewAPIServer(t)
	client := newClient(t, server)

	orgScope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeOrganization, OrganizationID: "org_1"}
	members := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectOrganizationMembers}
	if _, err := client.RoleBindings().Put(context.Background(), orgScope, members, []string{"restate/AccountAdmin"}, "rev_1"); err == nil || !strings.Contains(err.Error(), "ACCOUNT scope") {
		t.Errorf("organization-members at organization scope error = %v", err)
	}
	userMissingID := cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser}
	if _, err := client.RoleBindings().Get(context.Background(), cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: testAccountID}, userMissingID); err == nil {
		t.Error("expected an error for a user subject without an ID")
	}
	if _, err := client.RoleBindings().Put(context.Background(), orgScope,
		cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectGroup, GroupID: "grp_1"}, nil, "rev_1"); err == nil {
		t.Error("expected an error for an empty role list")
	}
	if count := len(server.Requests()); count != 0 {
		t.Errorf("server received %d requests, want none for invalid targets", count)
	}
}
