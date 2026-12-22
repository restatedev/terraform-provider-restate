package cloud

import (
	"context"
	"net/http"

	"github.com/restatedev/terraform-provider-restate/pkg/api"
	"github.com/restatedev/terraform-provider-restate/pkg/api/cloud/internal/generated"
)

// ListOrganizationGroups lists the directory groups linked to the caller's organization, including
// archived ones. Callers that want only active groups filter on Status.
func (c *Client) ListOrganizationGroups(ctx context.Context) ([]OrganizationGroup, error) {
	response, err := api.Execute[generated.ListOrganizationGroupsResponse](ctx, c.executor, "ListOrganizationGroups", api.RetryTransportErrors,
		func(ctx context.Context) (*http.Response, error) {
			return c.generated.ListOrganizationGroups(ctx, generated.ListOrganizationGroupsJSONRequestBody{})
		})
	if err != nil {
		return nil, err
	}

	groups := make([]OrganizationGroup, 0, len(response.Groups))
	for _, group := range response.Groups {
		groups = append(groups, OrganizationGroup{
			ID:     group.GroupId,
			Name:   group.Name,
			Status: string(group.Status),
		})
	}
	return groups, nil
}

// ListOrganizationUsers lists every user in the caller's organization.
func (c *Client) ListOrganizationUsers(ctx context.Context) ([]OrganizationUser, error) {
	response, err := api.Execute[generated.ListOrganizationUsersResponse](ctx, c.executor, "ListOrganizationUsers", api.RetryTransportErrors,
		func(ctx context.Context) (*http.Response, error) {
			return c.generated.ListOrganizationUsers(ctx, generated.ListOrganizationUsersJSONRequestBody{})
		})
	if err != nil {
		return nil, err
	}

	users := make([]OrganizationUser, 0, len(response.Users))
	for _, user := range response.Users {
		users = append(users, OrganizationUser{
			ID:    user.UserId,
			Email: derefString(user.Email),
		})
	}
	return users, nil
}

// ListAccounts lists the accounts available to the caller's organization.
func (c *Client) ListAccounts(ctx context.Context) ([]AccountSummary, error) {
	response, err := api.Execute[generated.ListAccountsResponse](ctx, c.executor, "ListAccounts", api.RetryTransportErrors,
		func(ctx context.Context) (*http.Response, error) {
			return c.generated.ListAccounts(ctx, generated.ListAccountsJSONRequestBody{})
		})
	if err != nil {
		return nil, err
	}

	accounts := make([]AccountSummary, 0, len(response.Accounts))
	for _, account := range response.Accounts {
		summary := AccountSummary{
			ID:             account.AccountId,
			Name:           account.Name,
			OrganizationID: derefString(account.OrganizationId),
		}
		if account.OwnershipType != nil {
			summary.OwnershipType = string(*account.OwnershipType)
		}
		if account.Roles != nil {
			summary.Roles = append([]string{}, (*account.Roles)...)
		}
		accounts = append(accounts, summary)
	}
	return accounts, nil
}
