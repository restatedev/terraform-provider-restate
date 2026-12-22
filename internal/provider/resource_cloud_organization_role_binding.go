package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/restatedev/terraform-provider-restate/pkg/api"
	"github.com/restatedev/terraform-provider-restate/pkg/api/cloud"
)

const cloudOrganizationRoleBindingTypeName = "restate_cloud_organization_role_binding"

// CloudOrganizationRoleBindingResource manages the organization roles and organization-wide default
// account roles a user or directory group holds in a Restate Cloud organization.
type CloudOrganizationRoleBindingResource struct {
	data *providerData
}

var (
	_ resource.Resource                   = (*CloudOrganizationRoleBindingResource)(nil)
	_ resource.ResourceWithConfigure      = (*CloudOrganizationRoleBindingResource)(nil)
	_ resource.ResourceWithImportState    = (*CloudOrganizationRoleBindingResource)(nil)
	_ resource.ResourceWithValidateConfig = (*CloudOrganizationRoleBindingResource)(nil)
)

// NewCloudOrganizationRoleBindingResource returns the resource factory.
func NewCloudOrganizationRoleBindingResource() resource.Resource {
	return &CloudOrganizationRoleBindingResource{}
}

func (r *CloudOrganizationRoleBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_organization_role_binding"
}

type cloudOrganizationRoleBindingModel struct {
	ID                  types.String `tfsdk:"id"`
	OrganizationID      types.String `tfsdk:"organization_id"`
	UserID              types.String `tfsdk:"user_id"`
	GroupID             types.String `tfsdk:"group_id"`
	OrganizationRoles   types.Set    `tfsdk:"organization_roles"`
	DefaultAccountRoles types.Set    `tfsdk:"default_account_roles"`
	Revision            types.String `tfsdk:"revision"`
}

func (r *CloudOrganizationRoleBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Restate Cloud RBAC role binding at organization scope: the organization roles " +
			"and/or default account roles a user or directory group holds.\n\n" +
			"`organization_roles` govern organization management (`restate/OrganizationOwner`, " +
			"`restate/OrganizationViewer`). `default_account_roles` grant account access on **every current and " +
			"future account** in the organization (`restate/AccountAdmin`, `restate/AccountOperator`, " +
			"`restate/AccountReadOnly`). Both sets are written together in one conditional `PutRoleBinding` call.\n\n" +
			"Use `restate_cloud_account_role_binding` to grant roles on one specific account.\n\n" +
			"Every mutation is conditional on `revision`. If another administrator changes the binding between " +
			"refresh and apply, the API answers 409 and the apply fails with `binding changed outside Terraform; " +
			"refresh and re-apply` rather than overwriting their change. Creating a resource whose binding already " +
			"has roles also fails with the exact `terraform import` command instead of silently taking ownership.\n\n" +
			"This resource needs an organization API key with role `" + string(cloud.RoleOrganizationManagementAccess) +
			"`. An account-scoped key cannot manage role bindings.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "Composite identity: `<organization_id>/user/<user_id>` or " +
					"`<organization_id>/group/<group_id>`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"organization_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Organization the binding applies to, for example `org_1a2b3c`. Changing it replaces the binding.",
				Validators: []validator.String{stringvalidator.RegexMatches(roleBindingOrganizationPattern,
					"must be an organization ID such as org_1a2b3c")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"user_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "User the binding grants roles to, for example `usr_1a2b3c`. Exactly one of `user_id` or `group_id` must be set. Changing it replaces the binding.",
				Validators: []validator.String{stringvalidator.RegexMatches(roleBindingUserPattern,
					"must be a user ID such as usr_1a2b3c")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"group_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Directory group the binding grants roles to, for example `grp_1a2b3c`. Exactly one of `user_id` or `group_id` must be set. Changing it replaces the binding.",
				Validators: []validator.String{stringvalidator.RegexMatches(roleBindingGroupPattern,
					"must be a group ID such as grp_1a2b3c")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"organization_roles": schema.SetAttribute{
				Optional:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Organization-level role IDs (`restate/OrganizationOwner`, " +
					"`restate/OrganizationViewer`). At least one role must be set across `organization_roles` and " +
					"`default_account_roles`.",
				Validators: []validator.Set{
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"default_account_roles": schema.SetAttribute{
				Optional:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Account role IDs granted on **every current and future account** in the " +
					"organization (`restate/AccountAdmin`, `restate/AccountOperator`, `restate/AccountReadOnly`). " +
					"At least one role must be set across `organization_roles` and `default_account_roles`.",
				Validators: []validator.Set{
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"revision": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "Opaque revision used to make writes conditional. It changes on every role " +
					"edit and is deliberately not carried across plans, so a plan after another administrator changed " +
					"the binding shows the new revision and the apply fails instead of overwriting.",
			},
		},
	}
}

func (r *CloudOrganizationRoleBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureProviderData(req.ProviderData, &resp.Diagnostics)
}

func (r *CloudOrganizationRoleBindingResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config cloudOrganizationRoleBindingModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	subjects := 0
	unknownSubject := false
	if !config.UserID.IsNull() {
		if config.UserID.IsUnknown() {
			unknownSubject = true
		} else {
			subjects++
		}
	}
	if !config.GroupID.IsNull() {
		if config.GroupID.IsUnknown() {
			unknownSubject = true
		} else {
			subjects++
		}
	}
	if subjects > 1 || (subjects == 0 && !unknownSubject) {
		resp.Diagnostics.AddError("Exactly one role binding subject is required",
			"Set exactly one of `user_id` or `group_id` on `restate_cloud_organization_role_binding`; "+
				"none or both were configured.")
	}

	orgRoles, orgKnown := extractKnownRoles(config.OrganizationRoles)
	acctRoles, acctKnown := extractKnownRoles(config.DefaultAccountRoles)

	if orgKnown {
		for _, role := range orgRoles {
			if strings.HasPrefix(role, roleAccountPrefix) {
				resp.Diagnostics.AddAttributeError(path.Root("organization_roles"), "Account role in organization_roles",
					fmt.Sprintf("Role %q is an account role and cannot be set in `organization_roles`. "+
						"Set it in `default_account_roles` to apply it across every account in the organization, "+
						"or use `restate_cloud_account_role_binding` for a single account.", role))
			}
		}
	}
	if acctKnown {
		for _, role := range acctRoles {
			if strings.HasPrefix(role, roleOrganizationPrefix) {
				resp.Diagnostics.AddAttributeError(path.Root("default_account_roles"), "Organization role in default_account_roles",
					fmt.Sprintf("Role %q is an organization role and cannot be set in `default_account_roles`. "+
						"Set it in `organization_roles` instead.", role))
			}
		}
	}
	if orgKnown && acctKnown {
		orgSet := make(map[string]struct{}, len(orgRoles))
		for _, role := range orgRoles {
			orgSet[role] = struct{}{}
		}
		for _, role := range acctRoles {
			if _, dup := orgSet[role]; dup {
				resp.Diagnostics.AddError("Duplicate role across organization_roles and default_account_roles",
					fmt.Sprintf("Role %q is listed in both `organization_roles` and `default_account_roles`. "+
						"Specify it in only one attribute.", role))
			}
		}
	}

	// Only reject an empty union when both attributes are known (an omitted attribute is null,
	// not unknown).
	orgUnknown := !config.OrganizationRoles.IsNull() && !orgKnown
	acctUnknown := !config.DefaultAccountRoles.IsNull() && !acctKnown
	if !orgUnknown && !acctUnknown && len(orgRoles)+len(acctRoles) == 0 {
		resp.Diagnostics.AddError("At least one role is required",
			"Set at least one role in `organization_roles` or `default_account_roles` on "+
				"`restate_cloud_organization_role_binding`.")
	}
}

func (r *CloudOrganizationRoleBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireOrganizationManagementClient(r.data, cloudOrganizationRoleBindingTypeName, &resp.Diagnostics) {
		return
	}
	var plan cloudOrganizationRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	scope, subject, err := organizationRoleBindingTargetFromModel(plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid organization role binding configuration", err.Error())
		return
	}
	importID, err := organizationRoleBindingImportID(scope.OrganizationID, subject)
	if err != nil {
		resp.Diagnostics.AddError("Invalid organization role binding configuration", err.Error())
		return
	}
	roles, ok := mergeOrganizationBindingRoles(ctx, plan.OrganizationRoles, plan.DefaultAccountRoles, &resp.Diagnostics)
	if !ok {
		return
	}

	binding, wrote, readBackErr := putRoleBindingOnCreate(
		ctx, r.data.Cloud, cloudOrganizationRoleBindingTypeName, scope, subject, importID, roles, &resp.Diagnostics,
	)
	if !wrote {
		return
	}
	state := plan
	applyOrganizationRoleBindingState(ctx, &state, binding, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if readBackErr != nil {
		stateImportID := importID
		if computed, idErr := organizationRoleBindingImportID(binding.Scope.OrganizationID, binding.Subject); idErr == nil {
			stateImportID = computed
		}
		resp.Diagnostics.AddError("Restate Cloud role binding was created but could not be read back",
			fmt.Sprintf("Role binding %s was written at Restate Cloud, but reading it back failed. Its state has "+
				"been recorded so Terraform keeps track of it: run `terraform refresh` to reconcile it, or if it "+
				"must be removed from state, adopt it with `terraform import %s.<resource_name> %s`.\n\n%s",
				stateImportID, cloudOrganizationRoleBindingTypeName, stateImportID, readBackErr.Error()))
	}
}

func (r *CloudOrganizationRoleBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireOrganizationManagementClient(r.data, cloudOrganizationRoleBindingTypeName, &resp.Diagnostics) {
		return
	}
	var state cloudOrganizationRoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	scope, subject, err := organizationRoleBindingTargetFromModel(state)
	if err != nil {
		resp.Diagnostics.AddError("Invalid organization role binding state", err.Error())
		return
	}
	binding, err := r.data.Cloud.RoleBindings().Get(ctx, scope, subject)
	if err != nil {
		if api.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Could not read the Restate Cloud role binding", err.Error())
		return
	}
	if len(binding.Roles) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	applyOrganizationRoleBindingState(ctx, &state, binding, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *CloudOrganizationRoleBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireOrganizationManagementClient(r.data, cloudOrganizationRoleBindingTypeName, &resp.Diagnostics) {
		return
	}
	var plan, state cloudOrganizationRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	scope, subject, err := organizationRoleBindingTargetFromModel(plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid organization role binding configuration", err.Error())
		return
	}
	revision, ok := requireConditionalRevision(state.Revision, "update", &resp.Diagnostics)
	if !ok {
		return
	}
	roles, ok := mergeOrganizationBindingRoles(ctx, plan.OrganizationRoles, plan.DefaultAccountRoles, &resp.Diagnostics)
	if !ok {
		return
	}

	binding, wrote, removed, readBackErr := putRoleBindingOnUpdate(
		ctx, r.data.Cloud, scope, subject, roles, revision, &resp.Diagnostics,
	)
	if !wrote {
		return
	}
	if removed {
		resp.State.RemoveResource(ctx)
		return
	}
	next := plan
	applyOrganizationRoleBindingState(ctx, &next, binding, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	if readBackErr != nil {
		resp.Diagnostics.AddError("Restate Cloud role binding was updated but could not be read back",
			fmt.Sprintf("Role binding %s was updated at Restate Cloud, but reading it back failed. "+
				"Its updated state and revision have been recorded so Terraform keeps track of it: "+
				"run `terraform refresh` to reconcile it.\n\n%s",
				state.ID.ValueString(), readBackErr.Error()))
	}
}

func (r *CloudOrganizationRoleBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireOrganizationManagementClient(r.data, cloudOrganizationRoleBindingTypeName, &resp.Diagnostics) {
		return
	}
	var state cloudOrganizationRoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	scope, subject, err := organizationRoleBindingTargetFromModel(state)
	if err != nil {
		resp.Diagnostics.AddError("Invalid organization role binding state", err.Error())
		return
	}
	revision, ok := requireConditionalRevision(state.Revision, "delete", &resp.Diagnostics)
	if !ok {
		return
	}
	deleteRoleBinding(ctx, r.data.Cloud, scope, subject, revision, &resp.Diagnostics)
}

func (r *CloudOrganizationRoleBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	organizationID, subject, err := parseOrganizationRoleBindingImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	if !requireOrganizationManagementClient(r.data, cloudOrganizationRoleBindingTypeName, &resp.Diagnostics) {
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_id"), organizationID)...)
	switch subject.Kind {
	case cloud.RoleBindingSubjectUser:
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("user_id"), subject.UserID)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), types.StringNull())...)
	case cloud.RoleBindingSubjectGroup:
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("user_id"), types.StringNull())...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), subject.GroupID)...)
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_roles"), types.SetNull(types.StringType))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("default_account_roles"), types.SetNull(types.StringType))...)
}

func mergeOrganizationBindingRoles(ctx context.Context, orgSet, acctSet types.Set, diags *diag.Diagnostics) ([]string, bool) {
	orgRoles, orgDiags := extractRoleSlice(ctx, orgSet)
	diags.Append(orgDiags...)
	acctRoles, acctDiags := extractRoleSlice(ctx, acctSet)
	diags.Append(acctDiags...)
	if diags.HasError() {
		return nil, false
	}
	merged := make([]string, 0, len(orgRoles)+len(acctRoles))
	merged = append(merged, orgRoles...)
	merged = append(merged, acctRoles...)
	slices.Sort(merged)
	return slices.Compact(merged), true
}

func applyOrganizationRoleBindingState(ctx context.Context, model *cloudOrganizationRoleBindingModel, binding cloud.RoleBinding, diags *diag.Diagnostics) {
	id, err := organizationRoleBindingImportID(binding.Scope.OrganizationID, binding.Subject)
	if err != nil {
		diags.AddError("The Restate Cloud API returned an unreadable organization role binding", err.Error())
		return
	}

	orgRoles, acctRoles, ok := partitionOrganizationBindingRoles(binding.Roles, model.OrganizationRoles, model.DefaultAccountRoles, diags)
	if !ok {
		return
	}

	orgSet, orgDiags := preserveEmptyOrNullRoleSet(ctx, model.OrganizationRoles, orgRoles)
	diags.Append(orgDiags...)
	acctSet, acctDiags := preserveEmptyOrNullRoleSet(ctx, model.DefaultAccountRoles, acctRoles)
	diags.Append(acctDiags...)
	if diags.HasError() {
		return
	}

	model.ID = types.StringValue(id)
	model.OrganizationID = types.StringValue(binding.Scope.OrganizationID)
	switch binding.Subject.Kind {
	case cloud.RoleBindingSubjectUser:
		model.UserID = types.StringValue(binding.Subject.UserID)
		model.GroupID = types.StringNull()
	case cloud.RoleBindingSubjectGroup:
		model.UserID = types.StringNull()
		model.GroupID = types.StringValue(binding.Subject.GroupID)
	}
	model.OrganizationRoles = orgSet
	model.DefaultAccountRoles = acctSet
	if binding.Revision == "" {
		model.Revision = types.StringNull()
	} else {
		model.Revision = types.StringValue(binding.Revision)
	}
}

func partitionOrganizationBindingRoles(remoteRoles []string, priorOrgSet, priorAcctSet types.Set, diags *diag.Diagnostics) ([]string, []string, bool) {
	priorOrg := roleLookupSet(priorOrgSet)
	priorAcct := roleLookupSet(priorAcctSet)

	var orgRoles, acctRoles []string
	for _, role := range remoteRoles {
		switch {
		case strings.HasPrefix(role, roleOrganizationPrefix):
			orgRoles = append(orgRoles, role)
		case strings.HasPrefix(role, roleAccountPrefix):
			acctRoles = append(acctRoles, role)
		default:
			_, inOrg := priorOrg[role]
			_, inAcct := priorAcct[role]
			switch {
			case inOrg && !inAcct:
				orgRoles = append(orgRoles, role)
			case inAcct && !inOrg:
				acctRoles = append(acctRoles, role)
			default:
				diags.AddError("Cannot classify organization role binding role",
					fmt.Sprintf("The API returned role %q, which does not start with %q or %q and is not uniquely "+
						"present in `organization_roles` or `default_account_roles`, so Terraform cannot place it "+
						"in either attribute safely.", role, roleOrganizationPrefix, roleAccountPrefix))
				return nil, nil, false
			}
		}
	}
	slices.Sort(orgRoles)
	slices.Sort(acctRoles)
	return orgRoles, acctRoles, true
}

func roleLookupSet(set types.Set) map[string]struct{} {
	roles, known := extractKnownRoles(set)
	if !known {
		return nil
	}
	lookup := make(map[string]struct{}, len(roles))
	for _, role := range roles {
		lookup[role] = struct{}{}
	}
	return lookup
}

// preserveEmptyOrNullRoleSet keeps an omitted attribute null and an explicitly empty [] empty so
// neither form causes perpetual drift after refresh or import.
func preserveEmptyOrNullRoleSet(ctx context.Context, prior types.Set, roles []string) (types.Set, diag.Diagnostics) {
	if len(roles) == 0 {
		if !prior.IsNull() && !prior.IsUnknown() && len(prior.Elements()) == 0 {
			return types.SetValueFrom(ctx, types.StringType, []string{})
		}
		return types.SetNull(types.StringType), nil
	}
	return types.SetValueFrom(ctx, types.StringType, roles)
}

func organizationRoleBindingTargetFromModel(model cloudOrganizationRoleBindingModel) (cloud.RoleBindingScope, cloud.RoleBindingSubject, error) {
	orgID := ""
	if !model.OrganizationID.IsNull() && !model.OrganizationID.IsUnknown() {
		orgID = model.OrganizationID.ValueString()
	}
	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeOrganization, OrganizationID: orgID}

	switch {
	case !model.UserID.IsNull() && !model.UserID.IsUnknown() && model.UserID.ValueString() != "":
		return scope, cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser, UserID: model.UserID.ValueString()}, nil
	case !model.GroupID.IsNull() && !model.GroupID.IsUnknown() && model.GroupID.ValueString() != "":
		return scope, cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectGroup, GroupID: model.GroupID.ValueString()}, nil
	default:
		return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, fmt.Errorf("exactly one of `user_id` or `group_id` must be set")
	}
}

func organizationRoleBindingImportID(organizationID string, subject cloud.RoleBindingSubject) (string, error) {
	if !roleBindingOrganizationPattern.MatchString(organizationID) {
		return "", fmt.Errorf("organization ID %q is not valid", organizationID)
	}
	switch subject.Kind {
	case cloud.RoleBindingSubjectUser:
		if !roleBindingUserPattern.MatchString(subject.UserID) {
			return "", fmt.Errorf("user ID %q is not valid", subject.UserID)
		}
		return fmt.Sprintf("%s/user/%s", organizationID, subject.UserID), nil
	case cloud.RoleBindingSubjectGroup:
		if !roleBindingGroupPattern.MatchString(subject.GroupID) {
			return "", fmt.Errorf("group ID %q is not valid", subject.GroupID)
		}
		return fmt.Sprintf("%s/group/%s", organizationID, subject.GroupID), nil
	default:
		return "", fmt.Errorf("unsupported organization role binding subject")
	}
}

func parseOrganizationRoleBindingImportID(raw string) (string, cloud.RoleBindingSubject, error) {
	parts := strings.Split(raw, "/")
	invalid := func() error {
		return fmt.Errorf("expected `<organization_id>/user/<user_id>` or `<organization_id>/group/<group_id>`, "+
			"for example `org_1a2b3c/group/grp_1a2b3c`, but got %q", raw)
	}
	if len(parts) != 3 {
		return "", cloud.RoleBindingSubject{}, invalid()
	}
	if !roleBindingOrganizationPattern.MatchString(parts[0]) {
		return "", cloud.RoleBindingSubject{}, fmt.Errorf("organization ID %q is not valid; %v", parts[0], invalid())
	}
	subject, err := parseRoleBindingImportSubject(parts[1], parts[2])
	if err != nil {
		return "", cloud.RoleBindingSubject{}, err
	}
	return parts[0], subject, nil
}
