package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/restatedev/terraform-provider-restate/pkg/api"
	"github.com/restatedev/terraform-provider-restate/pkg/api/cloud"
)

var (
	roleBindingAccountPattern      = regexp.MustCompile(`^acc_[A-Za-z0-9]+$`)
	roleBindingOrganizationPattern = regexp.MustCompile(`^org_[A-Za-z0-9]+$`)
	roleBindingUserPattern         = regexp.MustCompile(`^usr_[A-Za-z0-9]+$`)
	roleBindingGroupPattern        = regexp.MustCompile(`^grp_[A-Za-z0-9]+$`)
)

const (
	roleOrganizationPrefix = "restate/Organization"
	roleAccountPrefix      = "restate/Account"
)

func requireConditionalRevision(revisionAttr types.String, operation string, diags *diag.Diagnostics) (string, bool) {
	if revisionAttr.IsNull() || revisionAttr.IsUnknown() || strings.TrimSpace(revisionAttr.ValueString()) == "" {
		diags.AddError("Restate Cloud role binding revision is missing",
			fmt.Sprintf("Terraform cannot %s this role binding because its state has no revision, and every "+
				"role-binding write must be conditional on expectedRevision. Run `terraform refresh` to read the "+
				"current revision, then apply again. If refresh still reports no revision, the server does not "+
				"support conditional writes for this binding; do not remove the binding out of band without "+
				"checking who owns it.", operation))
		return "", false
	}
	return revisionAttr.ValueString(), true
}

func extractKnownRoles(set types.Set) ([]string, bool) {
	if set.IsNull() || set.IsUnknown() {
		return nil, false
	}
	roles := make([]string, 0, len(set.Elements()))
	for _, element := range set.Elements() {
		if element.IsNull() || element.IsUnknown() {
			return nil, false
		}
		role, ok := element.(interface{ ValueString() string })
		if !ok {
			return nil, false
		}
		roles = append(roles, role.ValueString())
	}
	return roles, true
}

func extractRoleSlice(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	var diags diag.Diagnostics
	if set.IsNull() || set.IsUnknown() {
		return nil, diags
	}
	var roles []string
	diags.Append(set.ElementsAs(ctx, &roles, false)...)
	if diags.HasError() {
		return nil, diags
	}
	slices.Sort(roles)
	return roles, diags
}

func parseRoleBindingImportSubject(kind, id string) (cloud.RoleBindingSubject, error) {
	switch kind {
	case "user":
		if !roleBindingUserPattern.MatchString(id) {
			return cloud.RoleBindingSubject{}, fmt.Errorf("user ID %q is not valid (expected usr_...)", id)
		}
		return cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser, UserID: id}, nil
	case "group":
		if !roleBindingGroupPattern.MatchString(id) {
			return cloud.RoleBindingSubject{}, fmt.Errorf("group ID %q is not valid (expected grp_...)", id)
		}
		return cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectGroup, GroupID: id}, nil
	default:
		return cloud.RoleBindingSubject{}, fmt.Errorf("unknown role binding subject %q; expected `user` or `group`", kind)
	}
}

func roleBindingScopeDescription(scope cloud.RoleBindingScope) string {
	if scope.Kind == cloud.RoleBindingScopeOrganization {
		return "organization " + scope.OrganizationID
	}
	return "account " + scope.AccountID
}

func roleBindingSubjectDescription(subject cloud.RoleBindingSubject) string {
	switch subject.Kind {
	case cloud.RoleBindingSubjectUser:
		return "user " + subject.UserID
	case cloud.RoleBindingSubjectGroup:
		return "group " + subject.GroupID
	default:
		return "every member of the organization"
	}
}

// putRoleBindingOnCreate enforces fail-closed conditional creation: it reads the current binding,
// refuses to overwrite an existing binding or write without a server revision, issues the
// conditional Put, and re-reads to reconcile. If the post-Put re-read fails, it returns the Put
// response together with readBackErr so the caller can still record state and avoid orphans.
func putRoleBindingOnCreate(
	ctx context.Context,
	client *cloud.Client,
	resourceType string,
	scope cloud.RoleBindingScope,
	subject cloud.RoleBindingSubject,
	importID string,
	roles []string,
	diags *diag.Diagnostics,
) (result cloud.RoleBinding, wrote bool, readBackErr error) {
	existing, err := client.RoleBindings().Get(ctx, scope, subject)
	if err != nil {
		diags.AddError("Could not read the existing Restate Cloud role binding", err.Error())
		return cloud.RoleBinding{}, false, nil
	}
	if len(existing.Roles) > 0 {
		diags.AddError("Restate Cloud role binding already exists",
			fmt.Sprintf("A role binding for %s already exists at %s with roles %s, and this resource does not own "+
				"it yet. Import it instead of creating it:\n\n    terraform import "+
				"%s.<resource_name> %s\n\n"+
				"Importing adopts the existing binding so this configuration manages it; creating without importing "+
				"would silently overwrite roles set by another administrator or configuration.",
				roleBindingSubjectDescription(subject), roleBindingScopeDescription(scope),
				strings.Join(existing.Roles, ", "), resourceType, importID))
		return cloud.RoleBinding{}, false, nil
	}
	if strings.TrimSpace(existing.Revision) == "" {
		diags.AddError("Restate Cloud role binding cannot be created without a revision",
			fmt.Sprintf("The API returned no revision for the existing binding of %s at %s, so Terraform cannot "+
				"send a conditional write. Refusing to overwrite it unconditionally. Verify the server supports "+
				"conditional role-binding writes, or import and inspect the binding manually with "+
				"`terraform import %s.<resource_name> %s`.",
				roleBindingSubjectDescription(subject), roleBindingScopeDescription(scope), resourceType, importID))
		return cloud.RoleBinding{}, false, nil
	}

	written, err := client.RoleBindings().Put(ctx, scope, subject, roles, existing.Revision)
	if err != nil {
		if api.IsConflict(err) {
			diags.AddError("Restate Cloud role binding changed outside Terraform",
				fmt.Sprintf("The role binding for %s at %s changed while it was being created, so the conditional "+
					"write was refused. Run `terraform refresh` (or apply again) to read the current binding, then "+
					"re-apply; another administrator or configuration edited it in between.",
					roleBindingSubjectDescription(subject), roleBindingScopeDescription(scope)))
			return cloud.RoleBinding{}, false, nil
		}
		diags.AddError("Could not create the Restate Cloud role binding", err.Error())
		return cloud.RoleBinding{}, false, nil
	}

	fresh, err := client.RoleBindings().Get(ctx, scope, subject)
	if err != nil {
		return written, true, err
	}
	return fresh, true, nil
}

// putRoleBindingOnUpdate performs a conditional update and re-reads to reconcile. If the re-read
// returns not-found or an empty role list, removed is true. If the re-read fails with another error,
// it returns written alongside readBackErr so the caller can persist the updated revision in state.
func putRoleBindingOnUpdate(
	ctx context.Context,
	client *cloud.Client,
	scope cloud.RoleBindingScope,
	subject cloud.RoleBindingSubject,
	roles []string,
	revision string,
	diags *diag.Diagnostics,
) (result cloud.RoleBinding, wrote bool, removed bool, readBackErr error) {
	written, err := client.RoleBindings().Put(ctx, scope, subject, roles, revision)
	if err != nil {
		if api.IsConflict(err) {
			diags.AddError("Restate Cloud role binding changed outside Terraform",
				fmt.Sprintf("The role binding for %s at %s changed since revision %s was read, so the conditional "+
					"write was refused: binding changed outside Terraform; refresh and re-apply. Another "+
					"administrator or configuration edited it in between.",
					roleBindingSubjectDescription(subject), roleBindingScopeDescription(scope), revision))
			return cloud.RoleBinding{}, false, false, nil
		}
		diags.AddError("Could not update the Restate Cloud role binding", err.Error())
		return cloud.RoleBinding{}, false, false, nil
	}

	fresh, err := client.RoleBindings().Get(ctx, scope, subject)
	if err != nil {
		if api.IsNotFound(err) {
			return cloud.RoleBinding{}, true, true, nil
		}
		return written, true, false, err
	}
	if len(fresh.Roles) == 0 {
		return cloud.RoleBinding{}, true, true, nil
	}
	return fresh, true, false, nil
}

func deleteRoleBinding(
	ctx context.Context,
	client *cloud.Client,
	scope cloud.RoleBindingScope,
	subject cloud.RoleBindingSubject,
	revision string,
	diags *diag.Diagnostics,
) {
	if err := client.RoleBindings().Delete(ctx, scope, subject, revision); err != nil {
		if api.IsConflict(err) {
			diags.AddError("Restate Cloud role binding changed outside Terraform",
				fmt.Sprintf("The role binding for %s at %s changed since revision %s was read, so the conditional "+
					"delete was refused: binding changed outside Terraform; refresh and re-apply. Run `terraform "+
					"refresh` to adopt the current binding, or remove it from state if another administrator should "+
					"keep managing it.",
					roleBindingSubjectDescription(subject), roleBindingScopeDescription(scope), revision))
			return
		}
		diags.AddError("Could not delete the Restate Cloud role binding", err.Error())
	}
}
