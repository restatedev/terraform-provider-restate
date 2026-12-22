package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/restatedev/terraform-provider-restate/pkg/api"
	"github.com/restatedev/terraform-provider-restate/pkg/api/cloud/internal/generated"
)

// RoleBindings is the endpoint adapter for RBAC role bindings and their conditional writes.
type RoleBindings struct{ client *Client }

// RoleBindings returns the role bindings adapter.
func (c *Client) RoleBindings() *RoleBindings { return &RoleBindings{client: c} }

// Put replaces every role a subject holds at a scope, conditioned on expectedRevision when non-empty.
// Delete removes every role at a scope under the same condition. Neither repeats safely through an
// ambiguous 5xx: a successful write changes the revision, so replaying the same expectedRevision would
// be refused as stale rather than idempotent.
var (
	_ = (*RoleBindings)(nil)
)

// Get returns one subject's direct binding at a scope. Inherited organization-wide account-role
// entries are filtered out before decoding: their binding lives at organization scope and has no
// revision, so treating one as a direct account binding would produce bogus state and lose
// conditional writes. Filtering happens before decoding so an inherited entry with a shape this
// version does not understand cannot fail the whole read.
//
// With no direct binding the API returns an empty entry carrying a revision, which is returned as an
// empty Roles slice so a create can use that revision for its conditional Put. A direct binding
// without a revision is an error: every write is conditional, so silently proceeding would issue an
// unconditional overwrite or delete.
func (r *RoleBindings) Get(ctx context.Context, scope RoleBindingScope, subject RoleBindingSubject) (RoleBinding, error) {
	if err := validateRoleBindingTarget(scope, subject); err != nil {
		return RoleBinding{}, err
	}
	wireScope, wireSubject, err := roleBindingWire(scope, subject)
	if err != nil {
		return RoleBinding{}, err
	}

	body := generated.ListRoleBindingsJSONRequestBody{Scope: wireScope, Subject: &wireSubject}
	response, err := api.Execute[generated.ListRoleBindingsResponse](ctx, r.client.executor, "ListRoleBindings", api.RetryTransportErrors,
		func(ctx context.Context) (*http.Response, error) {
			return r.client.generated.ListRoleBindings(ctx, body)
		})
	if err != nil {
		return RoleBinding{}, err
	}

	for _, entry := range response.Items {
		if entry.InheritedFrom != nil {
			continue
		}
		binding, decodeErr := roleBindingFromEntry(entry)
		if decodeErr != nil {
			return RoleBinding{}, decodeErr
		}
		if roleBindingMatches(binding.Scope, scope) && roleBindingSubjectMatches(binding.Subject, subject) {
			if binding.Revision == "" {
				return RoleBinding{}, fmt.Errorf("the API returned the direct role binding for %s at %s without a revision; refusing to treat it as safe for a conditional write. Verify the server supports conditional role-binding writes, or report this response to Restate with the operation ListRoleBindings",
					roleBindingSubjectDescriptionForError(binding.Subject), roleBindingScopeDescriptionForError(binding.Scope))
			}
			return binding, nil
		}
	}
	return RoleBinding{}, fmt.Errorf("the API returned no direct role binding for %s at %s in response to a subject-filtered ListRoleBindings; expected either the binding or an empty binding carrying a revision",
		roleBindingSubjectDescriptionForError(subject), roleBindingScopeDescriptionForError(scope))
}

// List returns the direct bindings at a scope. Inherited organization-wide account-role entries are
// filtered out for the same reason Get filters them: they are not this scope's bindings.
func (r *RoleBindings) List(ctx context.Context, scope RoleBindingScope) ([]RoleBinding, error) {
	if err := validateRoleBindingScope(scope); err != nil {
		return nil, err
	}
	wireScope, err := roleBindingScopeToWire(scope)
	if err != nil {
		return nil, err
	}

	response, err := api.Execute[generated.ListRoleBindingsResponse](ctx, r.client.executor, "ListRoleBindings", api.RetryTransportErrors,
		func(ctx context.Context) (*http.Response, error) {
			return r.client.generated.ListRoleBindings(ctx, generated.ListRoleBindingsJSONRequestBody{Scope: wireScope})
		})
	if err != nil {
		return nil, err
	}

	bindings := make([]RoleBinding, 0, len(response.Items))
	for _, entry := range response.Items {
		if entry.InheritedFrom != nil {
			continue
		}
		binding, decodeErr := roleBindingFromEntry(entry)
		if decodeErr != nil {
			return nil, decodeErr
		}
		bindings = append(bindings, binding)
	}
	return bindings, nil
}

// Put replaces every role a subject holds at a scope. An empty expectedRevision omits the condition;
// a stale one is answered with a 409 that the facade returns as an error carrying the conflict.
func (r *RoleBindings) Put(ctx context.Context, scope RoleBindingScope, subject RoleBindingSubject, roles []string, expectedRevision string) (RoleBinding, error) {
	if len(roles) == 0 {
		return RoleBinding{}, errors.New("at least one role is required")
	}
	if err := validateRoleBindingTarget(scope, subject); err != nil {
		return RoleBinding{}, err
	}
	wireScope, wireSubject, err := roleBindingWire(scope, subject)
	if err != nil {
		return RoleBinding{}, err
	}

	wireRoles := make([]generated.PublicRoleId, len(roles))
	for index, role := range roles {
		if role == "" {
			return RoleBinding{}, errors.New("a role ID must not be empty")
		}
		wireRoles[index] = role
	}
	body := generated.PutRoleBindingJSONRequestBody{
		Scope:   wireScope,
		Subject: wireSubject,
		Roles:   wireRoles,
	}
	if expectedRevision != "" {
		body.ExpectedRevision = &expectedRevision
	}

	response, err := api.Execute[generated.PutRoleBindingResponse](ctx, r.client.executor, "PutRoleBinding", api.RetryThrottleOnly,
		func(ctx context.Context) (*http.Response, error) {
			return r.client.generated.PutRoleBinding(ctx, body)
		})
	if err != nil {
		return RoleBinding{}, err
	}
	binding, err := roleBindingFromEntry(response.Binding)
	if err != nil {
		return RoleBinding{}, err
	}
	return binding, nil
}

// Delete removes every role a subject holds at a scope. A missing binding is success; a stale
// expectedRevision is a 409 error. An organization-management key can delete a binding a user no
// longer holds, and the API says doing so changes nothing.
func (r *RoleBindings) Delete(ctx context.Context, scope RoleBindingScope, subject RoleBindingSubject, expectedRevision string) error {
	if err := validateRoleBindingTarget(scope, subject); err != nil {
		return err
	}
	wireScope, wireSubject, err := roleBindingWire(scope, subject)
	if err != nil {
		return err
	}
	body := generated.DeleteRoleBindingJSONRequestBody{
		Scope:   wireScope,
		Subject: wireSubject,
	}
	if expectedRevision != "" {
		body.ExpectedRevision = &expectedRevision
	}

	err = api.ExecuteNoContent(ctx, r.client.executor, "DeleteRoleBinding", api.RetryThrottleOnly,
		func(ctx context.Context) (*http.Response, error) {
			return r.client.generated.DeleteRoleBinding(ctx, body)
		})
	if api.IsNotFound(err) {
		return nil
	}
	return err
}

func roleBindingWire(scope RoleBindingScope, subject RoleBindingSubject) (generated.RoleBindingScope, generated.RoleBindingSubject, error) {
	wireScope, err := roleBindingScopeToWire(scope)
	if err != nil {
		return generated.RoleBindingScope{}, generated.RoleBindingSubject{}, err
	}
	wireSubject, err := roleBindingSubjectToWire(subject)
	if err != nil {
		return generated.RoleBindingScope{}, generated.RoleBindingSubject{}, err
	}
	return wireScope, wireSubject, nil
}

func validateRoleBindingScope(scope RoleBindingScope) error {
	switch scope.Kind {
	case RoleBindingScopeAccount:
		if scope.AccountID == "" {
			return errors.New("an account-scoped role binding needs an account ID")
		}
		if scope.OrganizationID != "" {
			return errors.New("an account-scoped role binding must not carry an organization ID")
		}
	case RoleBindingScopeOrganization:
		if scope.OrganizationID == "" {
			return errors.New("an organization-scoped role binding needs an organization ID")
		}
		if scope.AccountID != "" {
			return errors.New("an organization-scoped role binding must not carry an account ID")
		}
	default:
		return fmt.Errorf("unknown role binding scope %q; expected %s or %s", scope.Kind,
			RoleBindingScopeAccount, RoleBindingScopeOrganization)
	}
	return nil
}

func validateRoleBindingSubject(subject RoleBindingSubject) error {
	switch subject.Kind {
	case RoleBindingSubjectUser:
		if subject.UserID == "" {
			return errors.New("a user role binding needs a user ID")
		}
		if subject.GroupID != "" {
			return errors.New("a user role binding must not carry a group ID")
		}
	case RoleBindingSubjectGroup:
		if subject.GroupID == "" {
			return errors.New("a group role binding needs a group ID")
		}
		if subject.UserID != "" {
			return errors.New("a group role binding must not carry a user ID")
		}
	case RoleBindingSubjectOrganizationMembers:
		if subject.UserID != "" || subject.GroupID != "" {
			return errors.New("an organization-members role binding must not carry a user or group ID")
		}
	default:
		return fmt.Errorf("unknown role binding subject %q; expected %s, %s or %s", subject.Kind,
			RoleBindingSubjectUser, RoleBindingSubjectGroup, RoleBindingSubjectOrganizationMembers)
	}
	return nil
}

func validateRoleBindingTarget(scope RoleBindingScope, subject RoleBindingSubject) error {
	if err := validateRoleBindingScope(scope); err != nil {
		return err
	}
	if err := validateRoleBindingSubject(subject); err != nil {
		return err
	}
	if subject.Kind == RoleBindingSubjectOrganizationMembers && scope.Kind != RoleBindingScopeAccount {
		return errors.New("an organization-members role binding is valid at ACCOUNT scope only: it grants default roles on one account to every member of the organization")
	}
	return nil
}

func roleBindingScopeToWire(scope RoleBindingScope) (generated.RoleBindingScope, error) {
	var out generated.RoleBindingScope
	switch scope.Kind {
	case RoleBindingScopeAccount:
		if err := out.FromRoleBindingScope1(generated.RoleBindingScope1{
			Kind:      generated.RoleBindingScope1Kind("ACCOUNT"),
			AccountId: scope.AccountID,
		}); err != nil {
			return generated.RoleBindingScope{}, err
		}
	case RoleBindingScopeOrganization:
		if err := out.FromRoleBindingScope0(generated.RoleBindingScope0{
			Kind:           generated.RoleBindingScope0Kind("ORGANIZATION"),
			OrganizationId: scope.OrganizationID,
		}); err != nil {
			return generated.RoleBindingScope{}, err
		}
	default:
		return generated.RoleBindingScope{}, fmt.Errorf("unknown role binding scope %q", scope.Kind)
	}
	return out, nil
}

func roleBindingSubjectToWire(subject RoleBindingSubject) (generated.RoleBindingSubject, error) {
	var out generated.RoleBindingSubject
	switch subject.Kind {
	case RoleBindingSubjectUser:
		if err := out.FromRoleBindingSubject0(generated.RoleBindingSubject0{
			Kind:   generated.RoleBindingSubject0Kind("USER"),
			UserId: subject.UserID,
		}); err != nil {
			return generated.RoleBindingSubject{}, err
		}
	case RoleBindingSubjectGroup:
		if err := out.FromRoleBindingSubject1(generated.RoleBindingSubject1{
			Kind:    generated.RoleBindingSubject1Kind("GROUP"),
			GroupId: subject.GroupID,
		}); err != nil {
			return generated.RoleBindingSubject{}, err
		}
	case RoleBindingSubjectOrganizationMembers:
		if err := out.FromRoleBindingSubject2(generated.RoleBindingSubject2{
			Kind: generated.RoleBindingSubject2Kind("ORGANIZATION_MEMBERS"),
		}); err != nil {
			return generated.RoleBindingSubject{}, err
		}
	default:
		return generated.RoleBindingSubject{}, fmt.Errorf("unknown role binding subject %q", subject.Kind)
	}
	return out, nil
}

func roleBindingFromEntry(entry generated.RoleBindingEntry) (RoleBinding, error) {
	scope, err := roleBindingScopeFromWire(entry.Scope)
	if err != nil {
		return RoleBinding{}, err
	}
	subject, err := roleBindingSubjectFromEntry(entry.Subject)
	if err != nil {
		return RoleBinding{}, err
	}
	binding := RoleBinding{
		Scope:    scope,
		Subject:  subject,
		Roles:    append([]string{}, entry.Roles...),
		Revision: derefString(entry.Revision),
	}
	if entry.InheritedFrom != nil {
		binding.InheritedFrom = &RoleBindingScope{
			Kind:           RoleBindingScopeOrganization,
			OrganizationID: entry.InheritedFrom.OrganizationId,
		}
	}
	return binding, nil
}

func roleBindingScopeFromWire(scope generated.RoleBindingScope) (RoleBindingScope, error) {
	organization, orgErr := scope.AsRoleBindingScope0()
	if orgErr == nil && string(organization.Kind) == string(RoleBindingScopeOrganization) {
		return RoleBindingScope{
			Kind:           RoleBindingScopeOrganization,
			OrganizationID: organization.OrganizationId,
		}, nil
	}
	account, accountErr := scope.AsRoleBindingScope1()
	if accountErr == nil && string(account.Kind) == string(RoleBindingScopeAccount) {
		return RoleBindingScope{
			Kind:      RoleBindingScopeAccount,
			AccountID: account.AccountId,
		}, nil
	}
	return RoleBindingScope{}, fmt.Errorf("the API returned an unreadable role binding scope: %v", errors.Join(orgErr, accountErr))
}

func roleBindingSubjectFromEntry(subject generated.RoleBindingEntry_Subject) (RoleBindingSubject, error) {
	user, userErr := subject.AsRoleBindingEntrySubject0()
	if userErr == nil && string(user.Kind) == string(RoleBindingSubjectUser) {
		return RoleBindingSubject{Kind: RoleBindingSubjectUser, UserID: user.UserId}, nil
	}
	group, groupErr := subject.AsRoleBindingEntrySubject1()
	if groupErr == nil && string(group.Kind) == string(RoleBindingSubjectGroup) {
		return RoleBindingSubject{Kind: RoleBindingSubjectGroup, GroupID: group.GroupId}, nil
	}
	members, membersErr := subject.AsRoleBindingEntrySubject2()
	if membersErr == nil && string(members.Kind) == string(RoleBindingSubjectOrganizationMembers) {
		return RoleBindingSubject{Kind: RoleBindingSubjectOrganizationMembers}, nil
	}
	return RoleBindingSubject{}, fmt.Errorf("the API returned an unreadable role binding subject: %v", errors.Join(userErr, groupErr, membersErr))
}

func roleBindingScopeDescriptionForError(scope RoleBindingScope) string {
	if scope.Kind == RoleBindingScopeOrganization {
		return "organization " + scope.OrganizationID
	}
	return "account " + scope.AccountID
}

func roleBindingSubjectDescriptionForError(subject RoleBindingSubject) string {
	switch subject.Kind {
	case RoleBindingSubjectUser:
		return "user " + subject.UserID
	case RoleBindingSubjectGroup:
		return "group " + subject.GroupID
	default:
		return "every member of the organization"
	}
}

func roleBindingMatches(got, want RoleBindingScope) bool {
	if got.Kind != want.Kind {
		return false
	}
	switch want.Kind {
	case RoleBindingScopeAccount:
		return got.AccountID == want.AccountID
	case RoleBindingScopeOrganization:
		return got.OrganizationID == want.OrganizationID
	default:
		return false
	}
}

func roleBindingSubjectMatches(got, want RoleBindingSubject) bool {
	if got.Kind != want.Kind {
		return false
	}
	switch want.Kind {
	case RoleBindingSubjectUser:
		return got.UserID == want.UserID
	case RoleBindingSubjectGroup:
		return got.GroupID == want.GroupID
	default:
		return true
	}
}
