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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/restatedev/terraform-provider-restate/pkg/api"
	"github.com/restatedev/terraform-provider-restate/pkg/api/cloud"
)

const cloudAccountRoleBindingTypeName = "restate_cloud_account_role_binding"

// CloudAccountRoleBindingResource manages the roles a user, a directory group, or every member of
// the organization holds on a single Restate Cloud account.
type CloudAccountRoleBindingResource struct {
	data *providerData
}

var (
	_ resource.Resource                   = (*CloudAccountRoleBindingResource)(nil)
	_ resource.ResourceWithConfigure      = (*CloudAccountRoleBindingResource)(nil)
	_ resource.ResourceWithImportState    = (*CloudAccountRoleBindingResource)(nil)
	_ resource.ResourceWithValidateConfig = (*CloudAccountRoleBindingResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*CloudAccountRoleBindingResource)(nil)
)

// NewCloudAccountRoleBindingResource returns the resource factory.
func NewCloudAccountRoleBindingResource() resource.Resource {
	return &CloudAccountRoleBindingResource{}
}

func (r *CloudAccountRoleBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_account_role_binding"
}

type cloudAccountRoleBindingModel struct {
	ID                  types.String `tfsdk:"id"`
	AccountID           types.String `tfsdk:"account_id"`
	UserID              types.String `tfsdk:"user_id"`
	GroupID             types.String `tfsdk:"group_id"`
	OrganizationMembers types.Bool   `tfsdk:"organization_members"`
	Roles               types.Set    `tfsdk:"roles"`
	Revision            types.String `tfsdk:"revision"`
}

func (r *CloudAccountRoleBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Restate Cloud RBAC role binding on a single account: the roles a user, a " +
			"directory group, or every member of the organization holds on that account.\n\n" +
			"Use `restate_cloud_organization_role_binding` for organization roles (`restate/OrganizationOwner`, " +
			"`restate/OrganizationViewer`) and for default account roles that apply across every account in the " +
			"organization.\n\n" +
			"Every mutation is conditional on `revision`. If another administrator changes the binding between " +
			"refresh and apply, the API answers 409 and the apply fails with `binding changed outside Terraform; " +
			"refresh and re-apply` rather than overwriting their change. Creating a resource whose binding already " +
			"has roles also fails with the exact `terraform import` command instead of silently taking ownership.\n\n" +
			"This resource needs an organization API key with role `" + string(cloud.RoleOrganizationManagementAccess) +
			"`. An account-scoped key cannot manage role bindings.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "Composite identity: `<account_id>/user/<user_id>`, " +
					"`<account_id>/group/<group_id>`, or `<account_id>/organization_members`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"account_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Account the binding applies to. Defaults to the provider's " +
					"`account_id` when omitted. Changing it replaces the binding.",
				Validators: []validator.String{stringvalidator.RegexMatches(roleBindingAccountPattern,
					"must be an account ID such as acc_1a2b3c")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"user_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "User the binding grants roles to, for example `usr_1a2b3c`. Exactly one of `user_id`, `group_id`, or `organization_members = true` must be set. Changing it replaces the binding.",
				Validators: []validator.String{stringvalidator.RegexMatches(roleBindingUserPattern,
					"must be a user ID such as usr_1a2b3c")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"group_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Directory group the binding grants roles to, for example `grp_1a2b3c`. Exactly one of `user_id`, `group_id`, or `organization_members = true` must be set. Changing it replaces the binding.",
				Validators: []validator.String{stringvalidator.RegexMatches(roleBindingGroupPattern,
					"must be a group ID such as grp_1a2b3c")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"organization_members": schema.BoolAttribute{
				Optional: true,
				MarkdownDescription: "Set to `true` to grant `roles` to every member of the organization on " +
					"`account_id` (the account's default roles). Omit it when using `user_id` or `group_id`. " +
					"Changing it replaces the binding.",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"roles": schema.SetAttribute{
				Required:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Account role IDs the subject holds on this account. Replaces every role " +
					"previously held directly on the account. Built-in roles are `restate/AccountAdmin`, " +
					"`restate/AccountOperator`, and `restate/AccountReadOnly`. Customer-defined role IDs must use " +
					"a namespace other than `restate/`. Organization roles are not valid here; use " +
					"`restate_cloud_organization_role_binding`.",
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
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

func (r *CloudAccountRoleBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureProviderData(req.ProviderData, &resp.Diagnostics)
}

func (r *CloudAccountRoleBindingResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config cloudAccountRoleBindingModel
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
	if !config.OrganizationMembers.IsNull() {
		if config.OrganizationMembers.IsUnknown() {
			unknownSubject = true
		} else if config.OrganizationMembers.ValueBool() {
			subjects++
		} else {
			resp.Diagnostics.AddAttributeError(path.Root("organization_members"), "Invalid role binding subject",
				"`organization_members`, when set, must be `true`: it represents every member of the organization. "+
					"Omit it instead of setting it to `false`.")
		}
	}
	if subjects > 1 || (subjects == 0 && !unknownSubject) {
		resp.Diagnostics.AddError("Exactly one role binding subject is required",
			"Set exactly one of `user_id`, `group_id`, or `organization_members = true` on "+
				"`restate_cloud_account_role_binding`; none or more than one were configured.")
	}

	roles, known := extractKnownRoles(config.Roles)
	if !known {
		return
	}
	for _, role := range roles {
		if strings.HasPrefix(role, roleOrganizationPrefix) {
			resp.Diagnostics.AddAttributeError(path.Root("roles"), "Organization role at account scope",
				fmt.Sprintf("Role %q is an organization role and cannot be bound on `restate_cloud_account_role_binding`. "+
					"Use `restate_cloud_organization_role_binding` to grant organization roles, or choose an account role "+
					"such as `restate/AccountAdmin`.", role))
		}
	}
}

// ModifyPlan defaults account_id from the provider when omitted. Treating the default as planned
// state keeps an omitted account_id stable across refreshes. When the provider default changes
// between applies, account_id is added to RequiresReplace explicitly because the attribute-level
// modifier already ran.
func (r *CloudAccountRoleBindingResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, config cloudAccountRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !config.AccountID.IsNull() {
		return
	}
	if r.data == nil || r.data.Cloud == nil || r.data.Cloud.AccountID() == "" {
		resp.Diagnostics.AddAttributeError(path.Root("account_id"), "Account role binding needs an account_id",
			fmt.Sprintf("`account_id` was not set on the resource and this provider instance has no `account_id` "+
				"to default to. Set `account_id` on `restate_cloud_account_role_binding` or configure `account_id`/`%s` "+
				"on the provider.", envCloudAccountID))
		return
	}
	plannedAccountID := r.data.Cloud.AccountID()
	plan.AccountID = types.StringValue(plannedAccountID)
	if !req.State.Raw.IsNull() {
		var state cloudAccountRoleBindingModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if !state.AccountID.IsNull() && !state.AccountID.IsUnknown() && state.AccountID.ValueString() != plannedAccountID {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("account_id"))
		}
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *CloudAccountRoleBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireOrganizationManagementClient(r.data, cloudAccountRoleBindingTypeName, &resp.Diagnostics) {
		return
	}
	var plan cloudAccountRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	scope, subject, err := accountRoleBindingTargetFromModel(plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid account role binding configuration", err.Error())
		return
	}
	importID, err := accountRoleBindingImportID(scope.AccountID, subject)
	if err != nil {
		resp.Diagnostics.AddError("Invalid account role binding configuration", err.Error())
		return
	}
	roles, diags := extractRoleSlice(ctx, plan.Roles)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	binding, wrote, readBackErr := putRoleBindingOnCreate(
		ctx, r.data.Cloud, cloudAccountRoleBindingTypeName, scope, subject, importID, roles, &resp.Diagnostics,
	)
	if !wrote {
		return
	}
	state := plan
	applyAccountRoleBindingState(ctx, &state, binding, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if readBackErr != nil {
		stateImportID := importID
		if computed, idErr := accountRoleBindingImportID(binding.Scope.AccountID, binding.Subject); idErr == nil {
			stateImportID = computed
		}
		resp.Diagnostics.AddError("Restate Cloud role binding was created but could not be read back",
			fmt.Sprintf("Role binding %s was written at Restate Cloud, but reading it back failed. Its state has "+
				"been recorded so Terraform keeps track of it: run `terraform refresh` to reconcile it, or if it "+
				"must be removed from state, adopt it with `terraform import %s.<resource_name> %s`.\n\n%s",
				stateImportID, cloudAccountRoleBindingTypeName, stateImportID, readBackErr.Error()))
	}
}

func (r *CloudAccountRoleBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireOrganizationManagementClient(r.data, cloudAccountRoleBindingTypeName, &resp.Diagnostics) {
		return
	}
	var state cloudAccountRoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	scope, subject, err := accountRoleBindingTargetFromModel(state)
	if err != nil {
		resp.Diagnostics.AddError("Invalid account role binding state", err.Error())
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
	applyAccountRoleBindingState(ctx, &state, binding, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *CloudAccountRoleBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireOrganizationManagementClient(r.data, cloudAccountRoleBindingTypeName, &resp.Diagnostics) {
		return
	}
	var plan, state cloudAccountRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	scope, subject, err := accountRoleBindingTargetFromModel(plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid account role binding configuration", err.Error())
		return
	}
	revision, ok := requireConditionalRevision(state.Revision, "update", &resp.Diagnostics)
	if !ok {
		return
	}
	roles, diags := extractRoleSlice(ctx, plan.Roles)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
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
	applyAccountRoleBindingState(ctx, &next, binding, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	if readBackErr != nil {
		resp.Diagnostics.AddError("Restate Cloud role binding was updated but could not be read back",
			fmt.Sprintf("Role binding %s was updated at Restate Cloud, but reading it back failed. "+
				"Its updated state and revision have been recorded so Terraform keeps track of it: "+
				"run `terraform refresh` to reconcile it.\n\n%s",
				state.ID.ValueString(), readBackErr.Error()))
	}
}

func (r *CloudAccountRoleBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireOrganizationManagementClient(r.data, cloudAccountRoleBindingTypeName, &resp.Diagnostics) {
		return
	}
	var state cloudAccountRoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	scope, subject, err := accountRoleBindingTargetFromModel(state)
	if err != nil {
		resp.Diagnostics.AddError("Invalid account role binding state", err.Error())
		return
	}
	revision, ok := requireConditionalRevision(state.Revision, "delete", &resp.Diagnostics)
	if !ok {
		return
	}
	deleteRoleBinding(ctx, r.data.Cloud, scope, subject, revision, &resp.Diagnostics)
}

func (r *CloudAccountRoleBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	accountID, subject, err := parseAccountRoleBindingImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	if !requireOrganizationManagementClient(r.data, cloudAccountRoleBindingTypeName, &resp.Diagnostics) {
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("account_id"), accountID)...)
	switch subject.Kind {
	case cloud.RoleBindingSubjectUser:
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("user_id"), subject.UserID)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), types.StringNull())...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_members"), types.BoolNull())...)
	case cloud.RoleBindingSubjectGroup:
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("user_id"), types.StringNull())...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), subject.GroupID)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_members"), types.BoolNull())...)
	case cloud.RoleBindingSubjectOrganizationMembers:
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("user_id"), types.StringNull())...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), types.StringNull())...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_members"), true)...)
	}
}

func applyAccountRoleBindingState(ctx context.Context, model *cloudAccountRoleBindingModel, binding cloud.RoleBinding, diags *diag.Diagnostics) {
	id, err := accountRoleBindingImportID(binding.Scope.AccountID, binding.Subject)
	if err != nil {
		diags.AddError("The Restate Cloud API returned an unreadable account role binding", err.Error())
		return
	}
	model.AccountID = types.StringValue(binding.Scope.AccountID)
	switch binding.Subject.Kind {
	case cloud.RoleBindingSubjectUser:
		model.UserID = types.StringValue(binding.Subject.UserID)
		model.GroupID = types.StringNull()
		model.OrganizationMembers = types.BoolNull()
	case cloud.RoleBindingSubjectGroup:
		model.UserID = types.StringNull()
		model.GroupID = types.StringValue(binding.Subject.GroupID)
		model.OrganizationMembers = types.BoolNull()
	case cloud.RoleBindingSubjectOrganizationMembers:
		model.UserID = types.StringNull()
		model.GroupID = types.StringNull()
		model.OrganizationMembers = types.BoolValue(true)
	}
	roles := append([]string{}, binding.Roles...)
	slices.Sort(roles)
	roleSet, roleDiags := types.SetValueFrom(ctx, types.StringType, roles)
	diags.Append(roleDiags...)
	if diags.HasError() {
		return
	}
	model.ID = types.StringValue(id)
	model.Roles = roleSet
	if binding.Revision == "" {
		model.Revision = types.StringNull()
	} else {
		model.Revision = types.StringValue(binding.Revision)
	}
}

func accountRoleBindingTargetFromModel(model cloudAccountRoleBindingModel) (cloud.RoleBindingScope, cloud.RoleBindingSubject, error) {
	accountID := ""
	if !model.AccountID.IsNull() && !model.AccountID.IsUnknown() {
		accountID = model.AccountID.ValueString()
	}
	scope := cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: accountID}

	switch {
	case !model.UserID.IsNull() && !model.UserID.IsUnknown() && model.UserID.ValueString() != "":
		return scope, cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser, UserID: model.UserID.ValueString()}, nil
	case !model.GroupID.IsNull() && !model.GroupID.IsUnknown() && model.GroupID.ValueString() != "":
		return scope, cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectGroup, GroupID: model.GroupID.ValueString()}, nil
	case !model.OrganizationMembers.IsNull() && !model.OrganizationMembers.IsUnknown() && model.OrganizationMembers.ValueBool():
		return scope, cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectOrganizationMembers}, nil
	default:
		return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, fmt.Errorf("exactly one of `user_id`, `group_id`, or `organization_members = true` must be set")
	}
}

func accountRoleBindingImportID(accountID string, subject cloud.RoleBindingSubject) (string, error) {
	if !roleBindingAccountPattern.MatchString(accountID) {
		return "", fmt.Errorf("account ID %q is not valid", accountID)
	}
	switch subject.Kind {
	case cloud.RoleBindingSubjectUser:
		if !roleBindingUserPattern.MatchString(subject.UserID) {
			return "", fmt.Errorf("user ID %q is not valid", subject.UserID)
		}
		return fmt.Sprintf("%s/user/%s", accountID, subject.UserID), nil
	case cloud.RoleBindingSubjectGroup:
		if !roleBindingGroupPattern.MatchString(subject.GroupID) {
			return "", fmt.Errorf("group ID %q is not valid", subject.GroupID)
		}
		return fmt.Sprintf("%s/group/%s", accountID, subject.GroupID), nil
	case cloud.RoleBindingSubjectOrganizationMembers:
		return fmt.Sprintf("%s/organization_members", accountID), nil
	default:
		return "", fmt.Errorf("unsupported account role binding subject")
	}
}

func parseAccountRoleBindingImportID(raw string) (string, cloud.RoleBindingSubject, error) {
	parts := strings.Split(raw, "/")
	invalid := func() error {
		return fmt.Errorf("expected `<account_id>/user/<user_id>`, `<account_id>/group/<group_id>`, "+
			"or `<account_id>/organization_members`, for example `acc_1a2b3c/group/grp_1a2b3c`, but got %q", raw)
	}
	if len(parts) == 2 && parts[1] == "organization_members" {
		if !roleBindingAccountPattern.MatchString(parts[0]) {
			return "", cloud.RoleBindingSubject{}, fmt.Errorf("account ID %q is not valid; %v", parts[0], invalid())
		}
		return parts[0], cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectOrganizationMembers}, nil
	}
	if len(parts) != 3 {
		return "", cloud.RoleBindingSubject{}, invalid()
	}
	if !roleBindingAccountPattern.MatchString(parts[0]) {
		return "", cloud.RoleBindingSubject{}, fmt.Errorf("account ID %q is not valid; %v", parts[0], invalid())
	}
	subject, err := parseRoleBindingImportSubject(parts[1], parts[2])
	if err != nil {
		return "", cloud.RoleBindingSubject{}, err
	}
	return parts[0], subject, nil
}
