package provider

import (
	"context"
	"fmt"
	"regexp"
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

var (
	roleBindingAccountPattern      = regexp.MustCompile(`^acc_[A-Za-z0-9]+$`)
	roleBindingOrganizationPattern = regexp.MustCompile(`^org_[A-Za-z0-9]+$`)
	roleBindingUserPattern         = regexp.MustCompile(`^usr_[A-Za-z0-9]+$`)
	roleBindingGroupPattern        = regexp.MustCompile(`^grp_[A-Za-z0-9]+$`)
)

const (
	roleOrganizationOwner  = "restate/OrganizationOwner"
	roleOrganizationViewer = "restate/OrganizationViewer"
)

// CloudRoleBindingResource manages a Restate Cloud RBAC role binding: the roles a user, a directory
// group, or every member of the organization holds at an account or organization scope.
type CloudRoleBindingResource struct {
	data *providerData
}

var (
	_ resource.Resource                   = (*CloudRoleBindingResource)(nil)
	_ resource.ResourceWithConfigure      = (*CloudRoleBindingResource)(nil)
	_ resource.ResourceWithImportState    = (*CloudRoleBindingResource)(nil)
	_ resource.ResourceWithValidateConfig = (*CloudRoleBindingResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*CloudRoleBindingResource)(nil)
)

// NewCloudRoleBindingResource returns the resource factory.
func NewCloudRoleBindingResource() resource.Resource { return &CloudRoleBindingResource{} }

func (r *CloudRoleBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_role_binding"
}

type cloudRoleBindingModel struct {
	ID                  types.String `tfsdk:"id"`
	AccountID           types.String `tfsdk:"account_id"`
	OrganizationID      types.String `tfsdk:"organization_id"`
	UserID              types.String `tfsdk:"user_id"`
	GroupID             types.String `tfsdk:"group_id"`
	OrganizationMembers types.Bool   `tfsdk:"organization_members"`
	Roles               types.Set    `tfsdk:"roles"`
	Revision            types.String `tfsdk:"revision"`
}

func (r *CloudRoleBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Restate Cloud RBAC role binding: the roles a user, a directory group, or every " +
			"member of the organization holds at an account or organization scope.\n\n" +
			"At `ACCOUNT` scope a binding grants roles on one account. `organization_members = true` sets the " +
			"account's default roles for every member of the organization; that subject is valid at account scope " +
			"only. At `ORGANIZATION` scope a binding grants organization roles, or account roles that apply on " +
			"every account of the organization.\n\n" +
			"Every mutation is conditional on `revision`. If another administrator changes the binding between " +
			"refresh and apply, the API answers 409 and the apply fails with `binding changed outside Terraform; " +
			"refresh and re-apply` rather than overwriting their change. Creating a resource whose binding already " +
			"has roles also fails with the exact `terraform import` command instead of silently taking ownership.\n\n" +
			"This resource needs an organization API key with role `" + string(cloud.RoleOrganizationManagementAccess) +
			"`. An account-scoped key cannot manage role bindings.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "Composite identity: `account/<account_id>/user/<user_id>`, " +
					"`account/<account_id>/group/<group_id>`, `account/<account_id>/organization_members`, " +
					"`organization/<organization_id>/user/<user_id>`, or `organization/<organization_id>/group/<group_id>`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"account_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Account the binding applies to. Defaults to the provider's " +
					"`account_id` when neither `account_id` nor `organization_id` is configured. Conflicts with " +
					"`organization_id`. Changing it replaces the binding.",
				Validators: []validator.String{stringvalidator.RegexMatches(roleBindingAccountPattern,
					"must be an account ID such as acc_1a2b3c")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"organization_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Organization the binding applies to, for organization roles and for account " +
					"roles that apply on every account of the organization. Conflicts with `account_id`. Changing " +
					"it replaces the binding.",
				Validators: []validator.String{stringvalidator.RegexMatches(roleBindingOrganizationPattern,
					"must be an organization ID such as org_1a2b3c")},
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
					"`account_id` -- the account's default roles. Valid at `ACCOUNT` scope only. Omit it when using " +
					"`user_id` or `group_id`. Changing it replaces the binding.",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"roles": schema.SetAttribute{
				Required:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Role IDs the subject holds at the scope. Replaces every role previously held " +
					"there. Built-in account roles (`restate/AccountAdmin`, `restate/AccountOperator`, " +
					"`restate/AccountReadOnly`) are valid at both scopes; at `ORGANIZATION` scope they apply on " +
					"every account of the organization. Organization roles (`restate/OrganizationOwner`, " +
					"`restate/OrganizationViewer`) are valid at `ORGANIZATION` scope only. Customer-defined role IDs " +
					"must use a namespace other than `restate/`.",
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

func (r *CloudRoleBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureProviderData(req.ProviderData, &resp.Diagnostics)
}

func (r *CloudRoleBindingResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config cloudRoleBindingModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	accountKnownSet := !config.AccountID.IsNull() && !config.AccountID.IsUnknown()
	organizationKnownSet := !config.OrganizationID.IsNull() && !config.OrganizationID.IsUnknown()
	organizationUnknown := !config.OrganizationID.IsNull() && config.OrganizationID.IsUnknown()
	if accountKnownSet && organizationKnownSet {
		resp.Diagnostics.AddAttributeError(path.Root("account_id"), "Conflicting role binding scopes",
			"`account_id` and `organization_id` cannot both be set: a role binding applies either to one account "+
				"or to the whole organization. Remove one of them.")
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
				"`restate_cloud_role_binding`; none or more than one were configured.")
	}

	if organizationKnownSet && !config.OrganizationMembers.IsNull() && !config.OrganizationMembers.IsUnknown() && config.OrganizationMembers.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("organization_members"), "Invalid organization_members scope",
			"`organization_members` is valid at ACCOUNT scope only: it grants default account roles on one account "+
				"to every member of the organization. Omit `organization_id` or bind a user or group instead.")
	}

	if config.Roles.IsNull() || config.Roles.IsUnknown() || organizationKnownSet || organizationUnknown {
		return
	}
	var roles []string
	for _, element := range config.Roles.Elements() {
		if element.IsNull() || element.IsUnknown() {
			return
		}
		role, ok := element.(interface{ ValueString() string })
		if !ok {
			return
		}
		roles = append(roles, role.ValueString())
	}
	for _, role := range roles {
		if role == roleOrganizationOwner || role == roleOrganizationViewer {
			resp.Diagnostics.AddAttributeError(path.Root("roles"), "Organization role at account scope",
				fmt.Sprintf("Role %q is an organization role and can only be bound at ORGANIZATION scope. "+
					"Set `organization_id` instead of `account_id`/the provider account to grant it, or choose an "+
					"account role such as `restate/AccountAdmin`.", role))
		}
	}
}

// ModifyPlan defaults account_id from the provider when neither scope attribute is configured. Treating
// the default as planned state keeps an omitted account_id stable across refreshes. An organization
// scope keeps account_id null rather than unknown, because the two scopes are mutually exclusive.
// Configuration is consulted rather than the plan so an account_id or organization_id that is unknown
// until apply is never replaced with a provider default. When the default changes between applies,
// account_id is added to RequiresReplace explicitly because the attribute-level modifier already ran.
func (r *CloudRoleBindingResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, config cloudRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	organizationConfigured := !config.OrganizationID.IsNull()
	accountConfigured := !config.AccountID.IsNull()
	if organizationConfigured && accountConfigured {
		return
	}
	if organizationConfigured {
		if config.OrganizationID.IsUnknown() {
			return
		}
		if plan.AccountID.IsUnknown() {
			plan.AccountID = types.StringNull()
			resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
		}
		return
	}
	if accountConfigured {
		return
	}

	if r.data == nil || r.data.Cloud == nil || r.data.Cloud.AccountID() == "" {
		resp.Diagnostics.AddAttributeError(path.Root("account_id"), "Role binding needs an account or organization scope",
			fmt.Sprintf("Neither `account_id` nor `organization_id` was set, and this provider instance has no "+
				"`account_id` to default to. Set `account_id` on the resource, set `organization_id` for an "+
				"organization-scoped binding, or configure `account_id`/`%s` on the provider.", envCloudAccountID))
		return
	}
	plannedAccountID := r.data.Cloud.AccountID()
	plan.AccountID = types.StringValue(plannedAccountID)
	if !req.State.Raw.IsNull() {
		var state cloudRoleBindingModel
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

func (r *CloudRoleBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireOrganizationManagementClient(r.data, "restate_cloud_role_binding", &resp.Diagnostics) {
		return
	}
	var plan cloudRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	scope, subject, err := roleBindingTargetFromModel(plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid role binding configuration", err.Error())
		return
	}
	importID, err := roleBindingImportID(scope, subject)
	if err != nil {
		resp.Diagnostics.AddError("Invalid role binding configuration", err.Error())
		return
	}

	existing, err := r.data.Cloud.RoleBindings().Get(ctx, scope, subject)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the existing Restate Cloud role binding", err.Error())
		return
	}
	if len(existing.Roles) > 0 {
		resp.Diagnostics.AddError("Restate Cloud role binding already exists",
			fmt.Sprintf("A role binding for %s already exists at %s with roles %s, and this resource does not own "+
				"it yet. Import it instead of creating it:\n\n    terraform import "+
				"restate_cloud_role_binding.<resource_name> %s\n\n"+
				"Importing adopts the existing binding so this configuration manages it; creating without importing "+
				"would silently overwrite roles set by another administrator or configuration.",
				roleBindingSubjectDescription(subject), roleBindingScopeDescription(scope),
				strings.Join(existing.Roles, ", "), importID))
		return
	}

	if strings.TrimSpace(existing.Revision) == "" {
		resp.Diagnostics.AddError("Restate Cloud role binding cannot be created without a revision",
			fmt.Sprintf("The API returned no revision for the existing binding of %s at %s, so Terraform cannot "+
				"send a conditional write. Refusing to overwrite it unconditionally. Verify the server supports "+
				"conditional role-binding writes, or import and inspect the binding manually with "+
				"`terraform import restate_cloud_role_binding.<resource_name> %s`.",
				roleBindingSubjectDescription(subject), roleBindingScopeDescription(scope), importID))
		return
	}

	roles, diags := roleBindingRoles(ctx, plan.Roles)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	written, err := r.data.Cloud.RoleBindings().Put(ctx, scope, subject, roles, existing.Revision)
	if err != nil {
		if api.IsConflict(err) {
			resp.Diagnostics.AddError("Restate Cloud role binding changed outside Terraform",
				fmt.Sprintf("The role binding for %s at %s changed while it was being created, so the conditional "+
					"write was refused. Run `terraform refresh` (or apply again) to read the current binding, then "+
					"re-apply; another administrator or configuration edited it in between.", roleBindingSubjectDescription(subject),
					roleBindingScopeDescription(scope)))
			return
		}
		resp.Diagnostics.AddError("Could not create the Restate Cloud role binding", err.Error())
		return
	}

	fresh, err := r.data.Cloud.RoleBindings().Get(ctx, scope, subject)
	if err != nil {
		state := plan
		r.applyRoleBindingState(ctx, &state, written, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		stateImportID := importID
		if computed, idErr := roleBindingImportID(written.Scope, written.Subject); idErr == nil {
			stateImportID = computed
		}
		resp.Diagnostics.AddError("Restate Cloud role binding was created but could not be read back",
			fmt.Sprintf("Role binding %s was written at Restate Cloud, but reading it back failed. Its state has "+
				"been recorded so Terraform keeps track of it: run `terraform refresh` to reconcile it, or if it "+
				"must be removed from state, adopt it with `terraform import restate_cloud_role_binding.<resource_name> "+
				"%s`.\n\n%s", stateImportID, stateImportID, err.Error()))
		return
	}
	state := plan
	r.applyRoleBindingState(ctx, &state, fresh, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *CloudRoleBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireOrganizationManagementClient(r.data, "restate_cloud_role_binding", &resp.Diagnostics) {
		return
	}
	var state cloudRoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	scope, subject, err := roleBindingTargetFromModel(state)
	if err != nil {
		resp.Diagnostics.AddError("Invalid role binding state", err.Error())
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
	r.applyRoleBindingState(ctx, &state, binding, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *CloudRoleBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireOrganizationManagementClient(r.data, "restate_cloud_role_binding", &resp.Diagnostics) {
		return
	}
	var plan, state cloudRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	scope, subject, err := roleBindingTargetFromModel(plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid role binding configuration", err.Error())
		return
	}
	revision, ok := requireConditionalRevision(state, "update", &resp.Diagnostics)
	if !ok {
		return
	}
	roles, diags := roleBindingRoles(ctx, plan.Roles)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	written, err := r.data.Cloud.RoleBindings().Put(ctx, scope, subject, roles, revision)
	if err != nil {
		if api.IsConflict(err) {
			resp.Diagnostics.AddError("Restate Cloud role binding changed outside Terraform",
				fmt.Sprintf("The role binding for %s at %s changed since revision %s was read, so the conditional "+
					"write was refused: binding changed outside Terraform; refresh and re-apply. Another "+
					"administrator or configuration edited it in between.", roleBindingSubjectDescription(subject),
					roleBindingScopeDescription(scope), state.Revision.ValueString()))
			return
		}
		resp.Diagnostics.AddError("Could not update the Restate Cloud role binding", err.Error())
		return
	}

	fresh, err := r.data.Cloud.RoleBindings().Get(ctx, scope, subject)
	if err != nil {
		if api.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		// Keep state aligned with the successful write so the next refresh/apply does not reuse the
		// consumed revision and hit a spurious 409 conflict.
		next := plan
		r.applyRoleBindingState(ctx, &next, written, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		resp.Diagnostics.AddError("Restate Cloud role binding was updated but could not be read back",
			fmt.Sprintf("Role binding %s was updated at Restate Cloud, but reading it back failed. "+
				"Its updated state and revision have been recorded so Terraform keeps track of it: "+
				"run `terraform refresh` to reconcile it.\n\n%s",
				state.ID.ValueString(), err.Error()))
		return
	}
	if len(fresh.Roles) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	next := plan
	r.applyRoleBindingState(ctx, &next, fresh, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *CloudRoleBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireOrganizationManagementClient(r.data, "restate_cloud_role_binding", &resp.Diagnostics) {
		return
	}
	var state cloudRoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	scope, subject, err := roleBindingTargetFromModel(state)
	if err != nil {
		resp.Diagnostics.AddError("Invalid role binding state", err.Error())
		return
	}
	revision, ok := requireConditionalRevision(state, "delete", &resp.Diagnostics)
	if !ok {
		return
	}
	if err := r.data.Cloud.RoleBindings().Delete(ctx, scope, subject, revision); err != nil {
		if api.IsConflict(err) {
			resp.Diagnostics.AddError("Restate Cloud role binding changed outside Terraform",
				fmt.Sprintf("The role binding for %s at %s changed since revision %s was read, so the conditional "+
					"delete was refused: binding changed outside Terraform; refresh and re-apply. Run `terraform "+
					"refresh` to adopt the current binding, or remove it from state if another administrator should "+
					"keep managing it.", roleBindingSubjectDescription(subject), roleBindingScopeDescription(scope),
					state.Revision.ValueString()))
			return
		}
		resp.Diagnostics.AddError("Could not delete the Restate Cloud role binding", err.Error())
	}
}

func (r *CloudRoleBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	scope, subject, err := parseRoleBindingImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	if !requireOrganizationManagementClient(r.data, "restate_cloud_role_binding", &resp.Diagnostics) {
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	if scope.Kind == cloud.RoleBindingScopeAccount {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("account_id"), scope.AccountID)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_id"), types.StringNull())...)
	} else {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("account_id"), types.StringNull())...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_id"), scope.OrganizationID)...)
	}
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

func (r *CloudRoleBindingResource) applyRoleBindingState(ctx context.Context, model *cloudRoleBindingModel, binding cloud.RoleBinding, diags *diag.Diagnostics) {
	id, err := roleBindingImportID(binding.Scope, binding.Subject)
	if err != nil {
		diags.AddError("The Restate Cloud API returned an unreadable role binding", err.Error())
		return
	}
	switch binding.Scope.Kind {
	case cloud.RoleBindingScopeAccount:
		model.AccountID = types.StringValue(binding.Scope.AccountID)
		model.OrganizationID = types.StringNull()
	case cloud.RoleBindingScopeOrganization:
		model.AccountID = types.StringNull()
		model.OrganizationID = types.StringValue(binding.Scope.OrganizationID)
	}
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

func requireConditionalRevision(state cloudRoleBindingModel, operation string, diags *diag.Diagnostics) (string, bool) {
	if state.Revision.IsNull() || state.Revision.IsUnknown() || strings.TrimSpace(state.Revision.ValueString()) == "" {
		diags.AddError("Restate Cloud role binding revision is missing",
			fmt.Sprintf("Terraform cannot %s this role binding because its state has no revision, and every "+
				"role-binding write must be conditional on expectedRevision. Run `terraform refresh` to read the "+
				"current revision, then apply again. If refresh still reports no revision, the server does not "+
				"support conditional writes for this binding; do not remove the binding out of band without "+
				"checking who owns it.", operation))
		return "", false
	}
	return state.Revision.ValueString(), true
}

func roleBindingRoles(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	var diags diag.Diagnostics
	var roles []string
	diags.Append(set.ElementsAs(ctx, &roles, false)...)
	if diags.HasError() {
		return nil, diags
	}
	slices.Sort(roles)
	return roles, diags
}

func roleBindingTargetFromModel(model cloudRoleBindingModel) (cloud.RoleBindingScope, cloud.RoleBindingSubject, error) {
	var scope cloud.RoleBindingScope
	if !model.OrganizationID.IsNull() && !model.OrganizationID.IsUnknown() && model.OrganizationID.ValueString() != "" {
		scope = cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeOrganization, OrganizationID: model.OrganizationID.ValueString()}
	} else {
		accountID := ""
		if !model.AccountID.IsNull() && !model.AccountID.IsUnknown() {
			accountID = model.AccountID.ValueString()
		}
		scope = cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: accountID}
	}

	var subject cloud.RoleBindingSubject
	switch {
	case !model.UserID.IsNull() && !model.UserID.IsUnknown() && model.UserID.ValueString() != "":
		subject = cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectUser, UserID: model.UserID.ValueString()}
	case !model.GroupID.IsNull() && !model.GroupID.IsUnknown() && model.GroupID.ValueString() != "":
		subject = cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectGroup, GroupID: model.GroupID.ValueString()}
	case !model.OrganizationMembers.IsNull() && !model.OrganizationMembers.IsUnknown() && model.OrganizationMembers.ValueBool():
		subject = cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectOrganizationMembers}
	default:
		return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, fmt.Errorf("exactly one of `user_id`, `group_id`, or `organization_members = true` must be set")
	}
	return scope, subject, nil
}

func roleBindingImportID(scope cloud.RoleBindingScope, subject cloud.RoleBindingSubject) (string, error) {
	switch scope.Kind {
	case cloud.RoleBindingScopeAccount:
		if !roleBindingAccountPattern.MatchString(scope.AccountID) {
			return "", fmt.Errorf("account ID %q is not valid", scope.AccountID)
		}
		switch subject.Kind {
		case cloud.RoleBindingSubjectUser:
			if !roleBindingUserPattern.MatchString(subject.UserID) {
				return "", fmt.Errorf("user ID %q is not valid", subject.UserID)
			}
			return fmt.Sprintf("account/%s/user/%s", scope.AccountID, subject.UserID), nil
		case cloud.RoleBindingSubjectGroup:
			if !roleBindingGroupPattern.MatchString(subject.GroupID) {
				return "", fmt.Errorf("group ID %q is not valid", subject.GroupID)
			}
			return fmt.Sprintf("account/%s/group/%s", scope.AccountID, subject.GroupID), nil
		case cloud.RoleBindingSubjectOrganizationMembers:
			return fmt.Sprintf("account/%s/organization_members", scope.AccountID), nil
		}
	case cloud.RoleBindingScopeOrganization:
		if !roleBindingOrganizationPattern.MatchString(scope.OrganizationID) {
			return "", fmt.Errorf("organization ID %q is not valid", scope.OrganizationID)
		}
		switch subject.Kind {
		case cloud.RoleBindingSubjectUser:
			if !roleBindingUserPattern.MatchString(subject.UserID) {
				return "", fmt.Errorf("user ID %q is not valid", subject.UserID)
			}
			return fmt.Sprintf("organization/%s/user/%s", scope.OrganizationID, subject.UserID), nil
		case cloud.RoleBindingSubjectGroup:
			if !roleBindingGroupPattern.MatchString(subject.GroupID) {
				return "", fmt.Errorf("group ID %q is not valid", subject.GroupID)
			}
			return fmt.Sprintf("organization/%s/group/%s", scope.OrganizationID, subject.GroupID), nil
		}
	}
	return "", fmt.Errorf("unsupported role binding scope/subject combination")
}

func parseRoleBindingImportID(raw string) (cloud.RoleBindingScope, cloud.RoleBindingSubject, error) {
	parts := strings.Split(raw, "/")
	invalid := func() error {
		return fmt.Errorf("expected one of `account/<account_id>/user/<user_id>`, "+
			"`account/<account_id>/group/<group_id>`, `account/<account_id>/organization_members`, "+
			"`organization/<organization_id>/user/<user_id>`, or `organization/<organization_id>/group/<group_id>`, "+
			"for example `account/acc_1a2b3c/user/usr_1a2b3c`, but got %q", raw)
	}
	if len(parts) < 3 {
		return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, invalid()
	}
	switch parts[0] {
	case "account":
		if len(parts) == 3 && parts[2] == "organization_members" {
			if !roleBindingAccountPattern.MatchString(parts[1]) {
				return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, fmt.Errorf("account ID %q is not valid; %v", parts[1], invalid())
			}
			return cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: parts[1]},
				cloud.RoleBindingSubject{Kind: cloud.RoleBindingSubjectOrganizationMembers}, nil
		}
		if len(parts) != 4 {
			return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, invalid()
		}
		if !roleBindingAccountPattern.MatchString(parts[1]) {
			return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, fmt.Errorf("account ID %q is not valid; %v", parts[1], invalid())
		}
		subject, err := parseRoleBindingImportSubject(parts[2], parts[3])
		if err != nil {
			return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, err
		}
		return cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeAccount, AccountID: parts[1]}, subject, nil
	case "organization":
		if len(parts) != 4 {
			return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, invalid()
		}
		if !roleBindingOrganizationPattern.MatchString(parts[1]) {
			return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, fmt.Errorf("organization ID %q is not valid; %v", parts[1], invalid())
		}
		subject, err := parseRoleBindingImportSubject(parts[2], parts[3])
		if err != nil {
			return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, err
		}
		return cloud.RoleBindingScope{Kind: cloud.RoleBindingScopeOrganization, OrganizationID: parts[1]}, subject, nil
	default:
		return cloud.RoleBindingScope{}, cloud.RoleBindingSubject{}, invalid()
	}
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
