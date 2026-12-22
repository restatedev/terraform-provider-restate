package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/restatedev/terraform-provider-restate/pkg/api/cloud"
)

// CloudGroupDataSource looks up one directory group in the organization by name.
type CloudGroupDataSource struct {
	data *providerData
}

var (
	_ datasource.DataSource              = (*CloudGroupDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*CloudGroupDataSource)(nil)
)

// NewCloudGroupDataSource returns the data source factory.
func NewCloudGroupDataSource() datasource.DataSource {
	return &CloudGroupDataSource{}
}

func (d *CloudGroupDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_group"
}

type cloudGroupModel struct {
	Name            types.String `tfsdk:"name"`
	IncludeArchived types.Bool   `tfsdk:"include_archived"`
	ID              types.String `tfsdk:"id"`
	Status          types.String `tfsdk:"status"`
}

func (d *CloudGroupDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Look up a directory group linked to the Restate Cloud organization by name.\n\n" +
			"By default only `ACTIVE` groups match; archived groups are ignored. Set `include_archived = true` to " +
			"match an archived group as well. Zero matches and ambiguous names are errors, and the error says " +
			"whether an archived group with that name exists or lists the candidate group IDs.\n\n" +
			"Requires an organization API key with role `" + string(cloud.RoleOrganizationManagementAccess) + "`.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Exact directory group name to look up.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"include_archived": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Whether an `ARCHIVED` group with this name can match. Defaults to `false`.",
			},
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Group ID, for example `grp_1a2b3c`. Use it as `group_id` of `restate_cloud_account_role_binding` or `restate_cloud_organization_role_binding`.",
			},
			"status": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Group lifecycle status: `ACTIVE` or `ARCHIVED`.",
			},
		},
	}
}

func (d *CloudGroupDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = configureProviderData(req.ProviderData, &resp.Diagnostics)
}

func (d *CloudGroupDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireOrganizationManagementClient(d.data, "restate_cloud_group", &resp.Diagnostics) {
		return
	}
	var config cloudGroupModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	includeArchived := false
	if !config.IncludeArchived.IsNull() && !config.IncludeArchived.IsUnknown() {
		includeArchived = config.IncludeArchived.ValueBool()
	}
	name := config.Name.ValueString()

	groups, err := d.data.Cloud.ListOrganizationGroups(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Could not list Restate Cloud organization groups", err.Error())
		return
	}

	var matches []cloud.OrganizationGroup
	var archivedWithName []cloud.OrganizationGroup
	for _, group := range groups {
		if group.Name != name {
			continue
		}
		if group.Status == "ARCHIVED" {
			archivedWithName = append(archivedWithName, group)
		}
		if group.Status == "ACTIVE" || (includeArchived && group.Status == "ARCHIVED") {
			matches = append(matches, group)
		}
	}

	switch len(matches) {
	case 0:
		detail := fmt.Sprintf("No organization group named %q exists in the Restate Cloud organization.", name)
		if !includeArchived && len(archivedWithName) > 0 {
			ids := make([]string, 0, len(archivedWithName))
			for _, group := range archivedWithName {
				ids = append(ids, group.ID)
			}
			detail += fmt.Sprintf(" An ARCHIVED group named %q exists (%s); set `include_archived = true` to match it.",
				name, strings.Join(ids, ", "))
		}
		resp.Diagnostics.AddError("Restate Cloud organization group not found", detail)
		return
	case 1:
		group := matches[0]
		state := cloudGroupModel{
			Name:            config.Name,
			IncludeArchived: types.BoolValue(includeArchived),
			ID:              types.StringValue(group.ID),
			Status:          types.StringValue(group.Status),
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	default:
		slices.SortFunc(matches, func(a, b cloud.OrganizationGroup) int {
			if a.Status != b.Status {
				return strings.Compare(a.Status, b.Status)
			}
			return strings.Compare(a.ID, b.ID)
		})
		candidates := make([]string, 0, len(matches))
		for _, group := range matches {
			candidates = append(candidates, fmt.Sprintf("%s (%s)", group.ID, group.Status))
		}
		resp.Diagnostics.AddError("Multiple Restate Cloud organization groups match",
			fmt.Sprintf("Group name %q matches %d groups: %s. Use `restate_cloud_groups` to inspect "+
				"them, and reference the group you mean by its `grp_...` ID.",
				name, len(matches), strings.Join(candidates, ", ")))
		return
	}
}

// CloudGroupsDataSource lists every directory group in the organization, active and by
// default archived too.
type CloudGroupsDataSource struct {
	data *providerData
}

var (
	_ datasource.DataSource              = (*CloudGroupsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*CloudGroupsDataSource)(nil)
)

// NewCloudGroupsDataSource returns the data source factory.
func NewCloudGroupsDataSource() datasource.DataSource {
	return &CloudGroupsDataSource{}
}

func (d *CloudGroupsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_groups"
}

type cloudGroupsModel struct {
	IncludeArchived types.Bool `tfsdk:"include_archived"`
	Groups          types.List `tfsdk:"groups"`
}

var directoryGroupAttributes = map[string]attr.Type{
	"id":     types.StringType,
	"name":   types.StringType,
	"status": types.StringType,
}

func (d *CloudGroupsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "List directory groups linked to the Restate Cloud organization.\n\n" +
			"The list is deterministically sorted with `ACTIVE` before `ARCHIVED`, then by name, then by ID, so " +
			"references such as `restate_cloud_groups.all.groups[0].id` are stable.\n\n" +
			"Requires an organization API key with role `" + string(cloud.RoleOrganizationManagementAccess) + "`.",
		Attributes: map[string]schema.Attribute{
			"include_archived": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Whether `ARCHIVED` groups are included. Defaults to `true`; set it to `false` to list `ACTIVE` groups only.",
			},
			"groups": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Groups in deterministic order: `ACTIVE` before `ARCHIVED`, then name, then ID.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":     schema.StringAttribute{Computed: true, MarkdownDescription: "Group ID, for example `grp_1a2b3c`."},
						"name":   schema.StringAttribute{Computed: true, MarkdownDescription: "Directory group name."},
						"status": schema.StringAttribute{Computed: true, MarkdownDescription: "Lifecycle status: `ACTIVE` or `ARCHIVED`."},
					},
				},
			},
		},
	}
}

func (d *CloudGroupsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = configureProviderData(req.ProviderData, &resp.Diagnostics)
}

func (d *CloudGroupsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireOrganizationManagementClient(d.data, "restate_cloud_groups", &resp.Diagnostics) {
		return
	}
	var config cloudGroupsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	includeArchived := true
	if !config.IncludeArchived.IsNull() && !config.IncludeArchived.IsUnknown() {
		includeArchived = config.IncludeArchived.ValueBool()
	}

	groups, err := d.data.Cloud.ListOrganizationGroups(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Could not list Restate Cloud organization groups", err.Error())
		return
	}
	filtered := make([]cloud.OrganizationGroup, 0, len(groups))
	for _, group := range groups {
		if group.Status == "ACTIVE" || (includeArchived && group.Status == "ARCHIVED") {
			filtered = append(filtered, group)
		}
	}
	slices.SortFunc(filtered, func(a, b cloud.OrganizationGroup) int {
		if rankA, rankB := directoryGroupStatusRank(a.Status), directoryGroupStatusRank(b.Status); rankA != rankB {
			return rankA - rankB
		}
		if a.Name != b.Name {
			return strings.Compare(a.Name, b.Name)
		}
		return strings.Compare(a.ID, b.ID)
	})

	values := make([]attr.Value, 0, len(filtered))
	for _, group := range filtered {
		object, diags := types.ObjectValue(directoryGroupAttributes, map[string]attr.Value{
			"id":     types.StringValue(group.ID),
			"name":   types.StringValue(group.Name),
			"status": types.StringValue(group.Status),
		})
		resp.Diagnostics.Append(diags...)
		values = append(values, object)
	}
	list, diags := types.ListValue(types.ObjectType{AttrTypes: directoryGroupAttributes}, values)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state := cloudGroupsModel{
		IncludeArchived: types.BoolValue(includeArchived),
		Groups:          list,
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func directoryGroupStatusRank(status string) int {
	switch status {
	case "ACTIVE":
		return 0
	case "ARCHIVED":
		return 1
	default:
		return 2
	}
}

// CloudUserDataSource looks up one directory user in the organization by email.
type CloudUserDataSource struct {
	data *providerData
}

var (
	_ datasource.DataSource              = (*CloudUserDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*CloudUserDataSource)(nil)
)

// NewCloudUserDataSource returns the data source factory.
func NewCloudUserDataSource() datasource.DataSource {
	return &CloudUserDataSource{}
}

func (d *CloudUserDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_user"
}

type cloudUserModel struct {
	Email types.String `tfsdk:"email"`
	ID    types.String `tfsdk:"id"`
}

func (d *CloudUserDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Look up a user in the Restate Cloud organization by email address.\n\n" +
			"Zero matches and multiple matches are errors; an ambiguous match lists the candidate `usr_...` " +
			"IDs.\n\n" +
			"Requires an organization API key with role `" + string(cloud.RoleOrganizationManagementAccess) + "`.",
		Attributes: map[string]schema.Attribute{
			"email": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Email address of the user to look up.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "User ID, for example `usr_1a2b3c`. Use it as `user_id` of `restate_cloud_account_role_binding` or `restate_cloud_organization_role_binding`.",
			},
		},
	}
}

func (d *CloudUserDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = configureProviderData(req.ProviderData, &resp.Diagnostics)
}

func (d *CloudUserDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireOrganizationManagementClient(d.data, "restate_cloud_user", &resp.Diagnostics) {
		return
	}
	var config cloudUserModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	email := config.Email.ValueString()
	users, err := d.data.Cloud.ListOrganizationUsers(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Could not list Restate Cloud organization users", err.Error())
		return
	}
	var matches []cloud.OrganizationUser
	for _, user := range users {
		if strings.EqualFold(user.Email, email) {
			matches = append(matches, user)
		}
	}
	switch len(matches) {
	case 0:
		resp.Diagnostics.AddError("Restate Cloud organization user not found",
			fmt.Sprintf("No user with email %q exists in the Restate Cloud organization.", email))
		return
	case 1:
		state := cloudUserModel{
			Email: config.Email,
			ID:    types.StringValue(matches[0].ID),
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	default:
		slices.SortFunc(matches, func(a, b cloud.OrganizationUser) int {
			return strings.Compare(a.ID, b.ID)
		})
		ids := make([]string, 0, len(matches))
		for _, user := range matches {
			ids = append(ids, user.ID)
		}
		resp.Diagnostics.AddError("Multiple Restate Cloud organization users match",
			fmt.Sprintf("Email %q matches %d users: %s. Use `restate_cloud_users` to inspect the "+
				"directory, and reference the user you mean by its `usr_...` ID.",
				email, len(matches), strings.Join(ids, ", ")))
		return
	}
}

// CloudUsersDataSource lists every user in the organization.
type CloudUsersDataSource struct {
	data *providerData
}

var (
	_ datasource.DataSource              = (*CloudUsersDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*CloudUsersDataSource)(nil)
)

// NewCloudUsersDataSource returns the data source factory.
func NewCloudUsersDataSource() datasource.DataSource {
	return &CloudUsersDataSource{}
}

func (d *CloudUsersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_users"
}

type cloudUsersModel struct {
	Users types.List `tfsdk:"users"`
}

var directoryUserAttributes = map[string]attr.Type{
	"id":    types.StringType,
	"email": types.StringType,
}

func (d *CloudUsersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "List every user in the Restate Cloud organization.\n\n" +
			"The list is sorted by email, then by ID, so indexing into it is deterministic.\n\n" +
			"Requires an organization API key with role `" + string(cloud.RoleOrganizationManagementAccess) + "`.",
		Attributes: map[string]schema.Attribute{
			"users": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Users in deterministic order: email, then ID.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":    schema.StringAttribute{Computed: true, MarkdownDescription: "User ID, for example `usr_1a2b3c`."},
						"email": schema.StringAttribute{Computed: true, MarkdownDescription: "User email address. Empty when the API reports none."},
					},
				},
			},
		},
	}
}

func (d *CloudUsersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = configureProviderData(req.ProviderData, &resp.Diagnostics)
}

func (d *CloudUsersDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireOrganizationManagementClient(d.data, "restate_cloud_users", &resp.Diagnostics) {
		return
	}
	users, err := d.data.Cloud.ListOrganizationUsers(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Could not list Restate Cloud organization users", err.Error())
		return
	}
	sorted := append([]cloud.OrganizationUser{}, users...)
	slices.SortFunc(sorted, func(a, b cloud.OrganizationUser) int {
		if a.Email != b.Email {
			return strings.Compare(a.Email, b.Email)
		}
		return strings.Compare(a.ID, b.ID)
	})
	values := make([]attr.Value, 0, len(sorted))
	for _, user := range sorted {
		object, diags := types.ObjectValue(directoryUserAttributes, map[string]attr.Value{
			"id":    types.StringValue(user.ID),
			"email": types.StringValue(user.Email),
		})
		resp.Diagnostics.Append(diags...)
		values = append(values, object)
	}
	list, diags := types.ListValue(types.ObjectType{AttrTypes: directoryUserAttributes}, values)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &cloudUsersModel{Users: list})...)
}
