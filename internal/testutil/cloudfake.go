package testutil

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// CloudFake is a small stateful model of the Restate Cloud Management API's environment and API key
// lifecycle.
//
// It exists because those lifecycles are asynchronous and self-referential: after a destroy is
// accepted, describing the environment must start reporting it deleted, or the provider's -- correct
// -- decision to poll to a terminal state turns into a test that waits out its timeout. A fixed
// queue of responses cannot express that, and trying to script it produces tests that pass for the
// wrong reason or hang.
//
// The fake deliberately models only what the provider depends on. Anything a test wants to bend --
// a failed provision, an interactive checkout, an out-of-band change -- is done by setting a field
// or reaching into the state directly.
type CloudFake struct {
	*APIServer

	mu sync.Mutex

	accountID string
	// nextID names the next environment or key created, so tests can assert on identifiers.
	environmentCounter int
	keyCounter         int

	environments map[string]*FakeEnvironment
	keys         map[string]*FakeAPIKey

	// BillingMode and Regions are reported by the account and region lookups.
	BillingMode string
	Regions     []string

	// CheckoutURLOnCreate and CheckoutURLOnTierChange make the API demand interactive payment, which
	// Terraform cannot complete.
	CheckoutURLOnCreate     string
	CheckoutURLOnTierChange string

	// FailProvisioning makes a newly created environment settle in FAILED rather than ACTIVE.
	FailProvisioning bool
	// CreatedEnvironmentNameOverride and CreatedAPIKeyRoleOverride simulate successful creates whose
	// read-back disagrees with the request, for partial-state cleanup tests.
	CreatedEnvironmentNameOverride string
	CreatedAPIKeyRoleOverride      string

	// PendingPolls is how many times an environment reports PENDING before becoming ACTIVE, so a
	// test can exercise the create poll loop.
	PendingPolls int

	grantCounter  int
	regionCounter int
	grants        map[string]*FakeRegionGrant
	regions       map[string]*FakeByocRegion

	// OrganizationKey makes the key an organization's region grant key, which cannot describe the
	// account.
	OrganizationKey bool
	// OrganizationManagementKey makes the key an organization's management key with role
	// OrganizationManagementAccess: it can describe accounts, read the directory and manage role
	// bindings across the organization, without an account ID.
	OrganizationManagementKey bool
	// OrgGroups and OrgUsers are the organization's directory. OrgGroups entries with an empty Status
	// answer ACTIVE.
	OrgGroups []FakeOrgGroup
	OrgUsers  []FakeOrgUser
	// Accounts are the accounts ListAccounts reports. Empty answers the fake's own account.
	Accounts []FakeAccount
	// RoleBindings is the in-memory binding store, keyed by scope and subject. Use SetRoleBinding or
	// DeleteRoleBindingOutOfBand to change it out of band so revisions advance.
	RoleBindings map[string]*FakeRoleBinding
	// ConflictOnPutRoleBinding makes the next PutRoleBinding answer 409 once, simulating a race after
	// the provider read the revision. ConflictOnDeleteRoleBinding does the same for DeleteRoleBinding.
	// Both refuse a request with no expectedRevision instead of pretending a conditional write raced.
	ConflictOnPutRoleBinding    bool
	ConflictOnDeleteRoleBinding bool
	// FailRoleBindingReadAfterPut makes the ListRoleBindings call immediately after a successful
	// PutRoleBinding answer 403 once (non-retryable), so a test can prove a create that cannot
	// re-read its binding still records state for cleanup.
	FailRoleBindingReadAfterPut bool

	knownAccountIDs  map[string]bool
	failBindingReads int
	revisionCounter  int
	bindingRevisions map[string]string
	// OrganizationID owns the account's ORGANIZATION grants.
	OrganizationID string
	// ConfirmFailure makes the background sign-in end in CONFIRMATION_FAILED with this message.
	ConfirmFailure string
	// RegionPendingPolls is how many describes a new region answers PENDING before it is ACTIVE, and
	// RegionDeletingPolls how many deletes answer 409 while the teardown runs.
	RegionPendingPolls  int
	RegionDeletingPolls int

	// AccessServicePolls is how many describes of a region answer without the endpoint service after
	// SetRegionAccess enabled PrivateLink, as while AWS creates it.
	AccessServicePolls int
	// AccessFailures are answered by SetRegionAccess, in order, before it does any work, so a test can
	// script a 503 or a 501.
	AccessFailures []Response
	// OmitDisabledPrivateLink makes a region with PrivateLink disabled report none, rather than
	// privateLink with enabled false. The contract allows either.
	OmitDisabledPrivateLink bool

	byokKeyCounter int
	byokKeys       map[string]*FakeByokKey
	// ByokKeyLimit is how many keys that no region has used the account may hold before the API
	// answers 429. Zero means no limit.
	ByokKeyLimit int
	// OmitByokImagePull makes CreateByokRegistrationKey answer without imagePull, as a control plane
	// that predates it or a stage that serves no images does.
	OmitByokImagePull bool
}

// FakeByokKey is one BYOK registration key's state. The region it reserves exists only after
// RegisterByokRegion, as at Restate, where the chart's registration creates it.
type FakeByokKey struct {
	Secret         string
	RegionID       string
	Cloud          string
	ProviderRegion string
	DisplayName    string
	Registered     bool
}

// FakeRegionGrant is one region grant's state.
type FakeRegionGrant struct {
	ID           string
	Owner        string
	OwnerID      string
	DisplayName  string
	Cloud        string
	CloudAccount string
	Status       string
	Output       map[string]string
	// confirming is set while the background sign-in runs, and failure once it has given up.
	confirming bool
	failure    string
}

// FakeByocRegion is one BYOC region's state.
type FakeByocRegion struct {
	ID           string
	Name         string
	DisplayName  string
	GrantID      string
	Cloud        string
	CloudRegion  string
	CloudAccount string
	MachineType  string
	Status       string
	// Environments is how many environments the region holds; a delete is refused while it is not 0.
	Environments int

	// Access is nil until SetRegionAccess has run.
	Access *FakeRegionAccess

	pendingPolls  int
	deletingPolls int
}

// FakeRegionAccess is the access setting of a region as SetRegionAccess stored it. A nil
// EntrySourceCIDRs admits every address, and an empty one admits none.
type FakeRegionAccess struct {
	EntrySourceCIDRs []string
	PrivateLink      *FakePrivateLink
}

// FakePrivateLink is a region's PrivateLink. The endpoint service fields are what AWS made of it.
type FakePrivateLink struct {
	Enabled             bool
	AllowedPrincipals   []string
	AcceptanceRequired  bool
	ServiceName         string
	ServiceState        string
	AvailabilityZoneIDs []string

	pendingPolls int
}

// ClearPendingPolls makes the endpoint service appear at once, as when AWS has finished creating it.
func (l *FakePrivateLink) ClearPendingPolls() { l.pendingPolls = 0 }

// FakeEnvironment is one environment's state.
type FakeEnvironment struct {
	ID     string
	Name   string
	Region string
	Tier   string
	Status string

	// pendingPolls counts down the remaining PENDING responses.
	pendingPolls int
}

// FakeOrgGroup is one directory group.
type FakeOrgGroup struct {
	ID     string
	Name   string
	Status string
}

// FakeOrgUser is one user in the organization.
type FakeOrgUser struct {
	ID    string
	Email string
}

// FakeAccount is one account ListAccounts reports.
type FakeAccount struct {
	ID             string
	Name           string
	OrganizationID string
	OwnershipType  string
	Roles          []string
}

// FakeRoleBinding is one subject's roles at one scope.
type FakeRoleBinding struct {
	ScopeKind      string // ACCOUNT or ORGANIZATION
	AccountID      string
	OrganizationID string
	SubjectKind    string // USER, GROUP or ORGANIZATION_MEMBERS
	UserID         string
	GroupID        string
	Roles          []string
	Revision       string
}

// FakeAPIKey is one API key's state.
type FakeAPIKey struct {
	ID            string
	EnvironmentID string
	Role          string
	Description   string
	State         string
	Secret        string
}

// NewCloudFake starts a fake Cloud Management API for the given account.
func NewCloudFake(t *testing.T, accountID string) *CloudFake {
	t.Helper()

	fake := &CloudFake{
		APIServer:        NewAPIServer(t),
		accountID:        accountID,
		environments:     map[string]*FakeEnvironment{},
		keys:             map[string]*FakeAPIKey{},
		BillingMode:      "account",
		grants:           map[string]*FakeRegionGrant{},
		regions:          map[string]*FakeByocRegion{},
		byokKeys:         map[string]*FakeByokKey{},
		RoleBindings:     map[string]*FakeRoleBinding{},
		knownAccountIDs:  map[string]bool{accountID: true},
		bindingRevisions: map[string]string{},
		OrganizationID:   "org_1",
		Regions:          []string{"us-east-1", "eu-central-1"},
	}
	fake.register()
	return fake
}

// Environment returns an environment's state so a test can inspect or mutate it directly, which is
// how out-of-band drift is simulated.
func (f *CloudFake) Environment(id string) *FakeEnvironment {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.environments[id]
}

// Key returns an API key's state.
func (f *CloudFake) Key(id string) *FakeAPIKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keys[id]
}

// EnvironmentCount is how many environments currently exist, deleted ones excluded. It is how a test
// asserts that a destroy actually happened.
func (f *CloudFake) EnvironmentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, environment := range f.environments {
		if environment.Status != "DELETED" {
			count++
		}
	}
	return count
}

// KeyCount is how many API keys currently exist, revoked ones excluded.
func (f *CloudFake) KeyCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, key := range f.keys {
		if key.State != "DELETED" {
			count++
		}
	}
	return count
}

// Grant returns a region grant's state so a test can inspect or mutate it directly.
func (f *CloudFake) Grant(id string) *FakeRegionGrant {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.grants[id]
}

// ByocRegion returns a BYOC region's state.
func (f *CloudFake) ByocRegion(id string) *FakeByocRegion {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.regions[id]
}

func (f *CloudFake) register() {
	f.OnFunc("DescribeAccount", func(Request) Response {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.OrganizationKey {
			return clientError(http.StatusUnauthorized, "not an account key")
		}

		summaries := make([]map[string]any, 0, len(f.environments))
		for _, environment := range f.environments {
			if environment.Status == "DELETED" {
				continue
			}
			summaries = append(summaries, map[string]any{
				"environmentId": environment.ID,
				"region":        environment.Region,
				"name":          environment.Name,
				"tierId":        environment.Tier,
			})
		}
		return jsonResponse(http.StatusOK, map[string]any{
			"environments": summaries,
			"billingMode":  f.BillingMode,
		})
	})

	f.OnFunc("GetAccountLimits", func(Request) Response {
		return jsonResponse(http.StatusOK, map[string]any{
			"freeEnvironments": map[string]any{"usage": f.EnvironmentCount(), "limit": 3},
		})
	})

	f.OnFunc("ListRegions", func(Request) Response {
		f.mu.Lock()
		defer f.mu.Unlock()
		regions := make([]map[string]any, 0, len(f.Regions))
		for _, region := range f.Regions {
			regions = append(regions, map[string]any{"regionName": region})
		}
		return jsonResponse(http.StatusOK, map[string]any{"regions": regions})
	})

	f.OnFunc("ListEnvironments", func(Request) Response {
		f.mu.Lock()
		defer f.mu.Unlock()
		summaries := make([]map[string]any, 0, len(f.environments))
		for _, environment := range f.environments {
			if environment.Status == "DELETED" {
				continue
			}
			summaries = append(summaries, map[string]any{
				"environmentId": environment.ID,
				"region":        environment.Region,
				"name":          environment.Name,
				"tierId":        environment.Tier,
			})
		}
		return jsonResponse(http.StatusOK, map[string]any{"environments": summaries})
	})

	f.OnFunc("CreateEnvironment", f.createEnvironment)
	f.OnFunc("DescribeEnvironment", f.describeEnvironment)
	f.OnFunc("UpdateEnvironment", f.updateEnvironment)
	f.OnFunc("UpdateEnvironmentTier", f.updateEnvironmentTier)
	f.OnFunc("DestroyEnvironment", f.destroyEnvironment)

	f.OnFunc("CreateRegionGrant", f.createRegionGrant)
	f.OnFunc("ConfirmRegionGrant", f.confirmRegionGrant)
	f.OnFunc("DescribeRegionGrant", f.describeRegionGrant)
	f.OnFunc("ListRegionGrants", f.listRegionGrants)
	f.OnFunc("DeleteRegionGrant", f.deleteRegionGrant)
	f.OnFunc("CreateRegion", f.createRegion)
	f.OnFunc("DescribeRegion", f.describeRegion)
	f.OnFunc("DeleteRegion", f.deleteRegion)
	f.OnFunc("SetRegionAccess", f.setRegionAccess)

	f.OnFunc("CreateByokRegistrationKey", f.createByokRegistrationKey)
	f.OnFunc("DeleteByokRegion", f.deleteByokRegion)

	f.OnFunc("CreateApiKey", f.createAPIKey)
	f.OnFunc("DescribeApiKey", f.describeAPIKey)
	f.OnFunc("ListApiKeys", f.listAPIKeys)
	f.OnFunc("DeleteApiKey", f.deleteAPIKey)

	f.OnFunc("ListOrganizationGroups", f.listOrganizationGroups)
	f.OnFunc("ListOrganizationUsers", f.listOrganizationUsers)
	f.OnFunc("ListAccounts", f.listAccounts)
	f.OnFunc("ListRoleBindings", f.listRoleBindings)
	f.OnFunc("PutRoleBinding", f.putRoleBinding)
	f.OnFunc("DeleteRoleBinding", f.deleteRoleBinding)
}

func (f *CloudFake) createEnvironment(request Request) Response {
	var body struct {
		Name   string  `json:"name"`
		Region *string `json:"region"`
		TierID *string `json:"tierId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	if body.Name == "" {
		return clientError(http.StatusBadRequest, "name is required")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.environmentCounter++
	environment := &FakeEnvironment{
		ID:     fmt.Sprintf("env_%d", f.environmentCounter),
		Name:   body.Name,
		Region: "us-east-1",
		Tier:   "FREE",
		Status: "ACTIVE",
	}
	if f.CreatedEnvironmentNameOverride != "" {
		environment.Name = f.CreatedEnvironmentNameOverride
	}
	if body.Region != nil {
		environment.Region = *body.Region
	}
	if body.TierID != nil {
		environment.Tier = *body.TierID
	}
	if f.FailProvisioning {
		environment.Status = "FAILED"
	} else if f.PendingPolls > 0 {
		environment.Status = "PENDING"
		environment.pendingPolls = f.PendingPolls
	}
	f.environments[environment.ID] = environment

	response := map[string]any{"environmentId": environment.ID, "name": environment.Name}
	if f.CheckoutURLOnCreate != "" {
		response["checkoutUrl"] = f.CheckoutURLOnCreate
	}
	return jsonResponse(http.StatusOK, response)
}

func (f *CloudFake) describeEnvironment(request Request) Response {
	id, response := f.environmentIDFrom(request)
	if response != nil {
		return *response
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	environment, ok := f.environments[id]
	if !ok {
		return clientError(http.StatusNotFound, "environment not found")
	}

	// Advance the provisioning state machine one step per describe, which is what makes the
	// provider's create poll loop observable without any real waiting.
	if environment.Status == "PENDING" && environment.pendingPolls > 0 {
		environment.pendingPolls--
		if environment.pendingPolls == 0 {
			environment.Status = "ACTIVE"
		}
	}

	return jsonResponse(http.StatusOK, map[string]any{
		"environmentId":        environment.ID,
		"region":               environment.Region,
		"regionDisplayName":    "US East (N. Virginia)",
		"name":                 environment.Name,
		"status":               environment.Status,
		"signingPublicKey":     "publickeyv1_" + environment.ID,
		"apiKeys":              f.keyRefsFor(environment.ID),
		"ingressBaseUrl":       "https://" + environment.ID + ".env.us.restate.cloud",
		"adminBaseUrl":         "https://" + environment.ID + ".env.us.restate.cloud:9070",
		"invocationMetricsUrl": "https://metrics.us.restate.cloud/" + environment.ID,
		"tunnelBaseUrl":        "https://tunnel.us.restate.cloud",
		"tunnelSrv":            "_tunnel._tcp.us.restate.cloud",
		"proxyBaseUrl":         "https://proxy.us.restate.cloud",
		"tierId":               environment.Tier,
	})
}

func (f *CloudFake) updateEnvironment(request Request) Response {
	var body struct {
		EnvironmentID string `json:"environmentId"`
		Name          string `json:"name"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	environment, ok := f.environments[body.EnvironmentID]
	if !ok {
		return clientError(http.StatusNotFound, "environment not found")
	}
	environment.Name = body.Name
	return jsonResponse(http.StatusOK, map[string]any{"environmentId": environment.ID, "name": environment.Name})
}

func (f *CloudFake) updateEnvironmentTier(request Request) Response {
	var body struct {
		EnvironmentID string `json:"environmentId"`
		TierID        string `json:"tierId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	environment, ok := f.environments[body.EnvironmentID]
	if !ok {
		return clientError(http.StatusNotFound, "environment not found")
	}
	if f.CheckoutURLOnTierChange != "" {
		// The tier is deliberately not applied: a checkout URL means the change did not take effect.
		return jsonResponse(http.StatusOK, map[string]any{"checkoutUrl": f.CheckoutURLOnTierChange})
	}
	environment.Tier = body.TierID
	return jsonResponse(http.StatusOK, map[string]any{})
}

func (f *CloudFake) destroyEnvironment(request Request) Response {
	id, response := f.environmentIDFrom(request)
	if response != nil {
		return *response
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	environment, ok := f.environments[id]
	if !ok {
		return clientError(http.StatusNotFound, "environment not found")
	}
	// Teardown is immediate here. The provider still polls, which is what it must do against the real
	// asynchronous API; the fake simply converges on the first poll.
	environment.Status = "DELETED"
	for _, key := range f.keys {
		if key.EnvironmentID == id {
			key.State = "DELETED"
		}
	}
	return jsonResponse(http.StatusOK, map[string]any{"result": map[string]any{"ok": true}})
}

func (f *CloudFake) createAPIKey(request Request) Response {
	var body struct {
		EnvironmentID string  `json:"environmentId"`
		RoleID        string  `json:"roleId"`
		Description   *string `json:"description"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.keyCounter++
	key := &FakeAPIKey{
		ID:            fmt.Sprintf("key_%d", f.keyCounter),
		EnvironmentID: body.EnvironmentID,
		Role:          body.RoleID,
		State:         "ACTIVE",
		// A distinct per-key secret, so a test can tell one key's secret from another's after a
		// replacement.
		Secret: fmt.Sprintf("key_secret_%d", f.keyCounter),
	}
	if f.CreatedAPIKeyRoleOverride != "" {
		key.Role = f.CreatedAPIKeyRoleOverride
	}
	if body.Description != nil {
		key.Description = *body.Description
	}
	f.keys[key.ID] = key

	return jsonResponse(http.StatusOK, map[string]any{
		"keyId":         key.ID,
		"roleId":        key.Role,
		"environmentId": key.EnvironmentID,
		"accountId":     f.accountID,
		"apiKey":        key.Secret,
		"state":         key.State,
	})
}

func (f *CloudFake) describeAPIKey(request Request) Response {
	var body struct {
		EnvironmentID string `json:"environmentId"`
		KeyID         string `json:"keyId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	key, ok := f.keys[body.KeyID]
	if !ok || key.EnvironmentID != body.EnvironmentID {
		return clientError(http.StatusNotFound, "api key not found")
	}

	// The real API never returns the secret from a describe, which is the whole reason the provider
	// preserves what it already holds. The fake must not return it either, or that behaviour would
	// go untested.
	response := map[string]any{
		"keyId":         key.ID,
		"roleId":        key.Role,
		"environmentId": key.EnvironmentID,
		"accountId":     f.accountID,
		"state":         key.State,
	}
	if key.Description != "" {
		response["description"] = key.Description
	}
	return jsonResponse(http.StatusOK, response)
}

func (f *CloudFake) listAPIKeys(request Request) Response {
	var body struct {
		EnvironmentID string `json:"environmentId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	return jsonResponse(http.StatusOK, map[string]any{"apiKeys": f.keyRefsFor(body.EnvironmentID)})
}

func (f *CloudFake) deleteAPIKey(request Request) Response {
	var body struct {
		EnvironmentID string `json:"environmentId"`
		KeyID         string `json:"keyId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	key, ok := f.keys[body.KeyID]
	if !ok || key.EnvironmentID != body.EnvironmentID {
		return clientError(http.StatusNotFound, "api key not found")
	}
	key.State = "DELETED"
	return jsonResponse(http.StatusOK, map[string]any{"result": map[string]any{"ok": true}})
}

// keyRefsFor lists an environment's live keys. The caller must hold the lock.
func (f *CloudFake) keyRefsFor(environmentID string) []map[string]any {
	refs := make([]map[string]any, 0)
	for _, key := range f.keys {
		if key.EnvironmentID == environmentID && key.State != "DELETED" {
			refs = append(refs, map[string]any{"keyId": key.ID, "environmentId": key.EnvironmentID})
		}
	}
	return refs
}

func (f *CloudFake) environmentIDFrom(request Request) (string, *Response) {
	var body struct {
		EnvironmentID string `json:"environmentId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		response := clientError(http.StatusBadRequest, "malformed request body")
		return "", &response
	}
	if body.EnvironmentID == "" {
		response := clientError(http.StatusBadRequest, "environmentId is required")
		return "", &response
	}
	return body.EnvironmentID, nil
}

func (f *CloudFake) createRegionGrant(request Request) Response {
	var body struct {
		Owner       string            `json:"owner"`
		DisplayName string            `json:"displayName"`
		Cloud       string            `json:"cloud"`
		AWS         map[string]string `json:"aws"`
		GCP         map[string]string `json:"gcp"`
		Azure       map[string]string `json:"azure"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	if body.Owner == "" {
		body.Owner = "ACCOUNT"
	}
	account := body.AWS["accountId"] + body.GCP["projectId"] + body.Azure["subscriptionId"]

	f.mu.Lock()
	defer f.mu.Unlock()
	if (body.Owner == "ACCOUNT") == f.OrganizationKey {
		return clientError(http.StatusForbidden, "the key cannot manage this owner's grants")
	}

	ownerID := f.accountID
	if body.Owner == "ORGANIZATION" {
		ownerID = f.OrganizationID
	}
	for _, grant := range f.grants {
		if grant.OwnerID == ownerID && grant.CloudAccount == account && (grant.Status == "PENDING" || grant.Status == "READY") {
			if body.DisplayName != "" && body.DisplayName != grant.DisplayName {
				return clientError(http.StatusConflict, "the owner has a grant for this cloud account under another display name")
			}
			return jsonResponse(http.StatusOK, f.grantJSON(grant))
		}
	}

	f.grantCounter++
	grant := &FakeRegionGrant{
		ID:           fmt.Sprintf("rgr_%d", f.grantCounter),
		Owner:        body.Owner,
		OwnerID:      ownerID,
		DisplayName:  body.DisplayName,
		Cloud:        body.Cloud,
		CloudAccount: account,
		Status:       "PENDING",
	}
	if grant.DisplayName == "" {
		grant.DisplayName = body.Cloud + " " + account
	}
	f.grants[grant.ID] = grant
	return jsonResponse(http.StatusOK, f.grantJSON(grant))
}

func (f *CloudFake) confirmRegionGrant(request Request) Response {
	var body struct {
		GrantID string            `json:"grantId"`
		Grant   map[string]string `json:"grant"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	grant, ok := f.grants[body.GrantID]
	if !ok {
		return clientError(http.StatusNotFound, "region grant not found")
	}
	switch grant.Status {
	case "EXPIRED", "DELETED":
		return clientError(http.StatusGone, "region grant is "+grant.Status)
	case "READY":
		if fmt.Sprint(grant.Output) != fmt.Sprint(body.Grant) {
			return clientError(http.StatusConflict, "the grant was confirmed with another output")
		}
		return jsonResponse(http.StatusOK, f.grantJSON(grant))
	}
	// Restate signs in through the output in the background: the grant is CONFIRMING now, and the
	// next describe finds it READY or failed.
	grant.Output = body.Grant
	grant.confirming = true
	grant.failure = ""
	return jsonResponse(http.StatusOK, f.grantJSON(grant))
}

func (f *CloudFake) describeRegionGrant(request Request) Response {
	var body struct {
		GrantID string `json:"grantId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	grant, ok := f.grants[body.GrantID]
	if !ok {
		return clientError(http.StatusNotFound, "region grant not found")
	}
	if grant.confirming {
		grant.confirming = false
		if f.ConfirmFailure != "" {
			grant.failure = f.ConfirmFailure
		} else {
			grant.Status = "READY"
		}
	}
	return jsonResponse(http.StatusOK, f.grantJSON(grant))
}

func (f *CloudFake) listRegionGrants(request Request) Response {
	var body struct {
		Owner string `json:"owner"`
	}
	_ = json.Unmarshal([]byte(request.Body), &body)
	if body.Owner == "" {
		body.Owner = "ACCOUNT"
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if (body.Owner == "ACCOUNT") == f.OrganizationKey {
		return clientError(http.StatusForbidden, "the key cannot list this owner's grants")
	}
	grants := make([]map[string]any, 0)
	for _, grant := range f.grants {
		if grant.Owner == body.Owner && (grant.Status == "PENDING" || grant.Status == "READY") {
			grants = append(grants, f.grantJSON(grant))
		}
	}
	return jsonResponse(http.StatusOK, map[string]any{"grants": grants})
}

func (f *CloudFake) deleteRegionGrant(request Request) Response {
	var body struct {
		GrantID string `json:"grantId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	grant, ok := f.grants[body.GrantID]
	if !ok {
		return clientError(http.StatusNotFound, "region grant not found")
	}
	if len(f.regionIDsOf(grant.ID)) > 0 {
		return clientError(http.StatusConflict, "a region still uses the grant")
	}
	grant.Status = "DELETED"
	return jsonResponse(http.StatusOK, f.grantJSON(grant))
}

// grantJSON renders a grant as the API describes it. The caller must hold the lock.
func (f *CloudFake) grantJSON(grant *FakeRegionGrant) map[string]any {
	described := map[string]any{
		"grantId":     grant.ID,
		"owner":       grant.Owner,
		"ownerId":     grant.OwnerID,
		"displayName": grant.DisplayName,
		"cloud":       grant.Cloud,
		"status":      grant.Status,
		"regionIds":   f.regionIDsOf(grant.ID),
		"createdAt":   "2026-11-12T00:00:00.000Z",
	}
	switch grant.Cloud {
	case "aws":
		described["aws"] = map[string]any{"accountId": grant.CloudAccount}
	case "gcp":
		described["gcp"] = map[string]any{"projectId": grant.CloudAccount}
	case "azure":
		described["azure"] = map[string]any{"subscriptionId": grant.CloudAccount}
	}
	switch grant.Status {
	case "PENDING":
		described["expiresAt"] = "2026-11-19T00:00:00.000Z"
		switch {
		case grant.failure != "":
			described["statusReason"] = "CONFIRMATION_FAILED"
			described["statusMessage"] = grant.failure
		case grant.confirming:
			described["statusReason"] = "CONFIRMING"
		default:
			described["statusReason"] = "AWAITING_CONFIRMATION"
		}
	case "READY":
		described["confirmedAt"] = "2026-11-12T00:01:00.000Z"
	}
	if grant.Status == "PENDING" || grant.Status == "READY" {
		described["grantInputs"] = map[string]any{
			"restateIssuer":  "https://issuer.restate.cloud",
			"grantSubject":   "grant:" + grant.ID,
			"tokenAudience":  "sts.amazonaws.com",
			"resourcePrefix": "rgr-" + grant.ID[len("rgr_"):] + "-",
		}
	}
	return described
}

// regionIDsOf lists the regions built with a grant that are not deleted yet. The caller must hold the
// lock.
func (f *CloudFake) regionIDsOf(grantID string) []string {
	ids := make([]string, 0)
	for _, region := range f.regions {
		if region.GrantID == grantID && region.Status != "DELETED" {
			ids = append(ids, region.ID)
		}
	}
	return ids
}

func (f *CloudFake) createRegion(request Request) Response {
	var body struct {
		Name           string            `json:"name"`
		DisplayName    string            `json:"displayName"`
		Setup          string            `json:"setup"`
		Cloud          string            `json:"cloud"`
		CloudRegion    string            `json:"cloudRegion"`
		AWS            map[string]string `json:"aws"`
		GCP            map[string]string `json:"gcp"`
		Azure          map[string]string `json:"azure"`
		GrantID        string            `json:"grantId"`
		Infrastructure map[string]string `json:"infrastructure"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	account := body.AWS["accountId"] + body.GCP["projectId"] + body.Azure["subscriptionId"]

	f.mu.Lock()
	defer f.mu.Unlock()
	grant, ok := f.grants[body.GrantID]
	if !ok {
		return clientError(http.StatusNotFound, "region grant not found")
	}
	if grant.Status != "READY" {
		return clientError(http.StatusConflict, "region grant is "+grant.Status+", not READY")
	}
	if grant.Cloud != body.Cloud || grant.CloudAccount != account {
		return clientError(http.StatusBadRequest, "region grant builds regions in another cloud account")
	}
	for _, region := range f.regions {
		if region.Name == body.Name && region.Status != "DELETED" {
			return jsonResponse(http.StatusOK, f.regionJSON(region))
		}
	}

	f.regionCounter++
	region := &FakeByocRegion{
		ID:           fmt.Sprintf("rgn_%d", f.regionCounter),
		Name:         body.Name,
		DisplayName:  body.DisplayName,
		GrantID:      body.GrantID,
		Cloud:        body.Cloud,
		CloudRegion:  body.CloudRegion,
		CloudAccount: account,
		MachineType:  body.Infrastructure["machineType"],
		Status:       "PENDING",
		pendingPolls: f.RegionPendingPolls,
	}
	if region.DisplayName == "" {
		region.DisplayName = region.Name
	}
	if region.MachineType == "" && region.Cloud != "aws" {
		region.MachineType = "e2-standard-4"
	}
	if region.pendingPolls == 0 {
		region.Status = "ACTIVE"
	}
	f.regions[region.ID] = region
	return jsonResponse(http.StatusOK, f.regionJSON(region))
}

func (f *CloudFake) describeRegion(request Request) Response {
	var body struct {
		RegionID string `json:"regionId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	region, ok := f.regions[body.RegionID]
	if !ok {
		return clientError(http.StatusNotFound, "region not found")
	}
	if region.Status == "PENDING" && region.pendingPolls > 0 {
		region.pendingPolls--
		if region.pendingPolls == 0 {
			region.Status = "ACTIVE"
		}
	}
	if link := regionPrivateLink(region); link != nil && link.pendingPolls > 0 {
		link.pendingPolls--
	}
	return jsonResponse(http.StatusOK, f.regionJSON(region))
}

func regionPrivateLink(region *FakeByocRegion) *FakePrivateLink {
	if region.Access == nil {
		return nil
	}
	return region.Access.PrivateLink
}

var (
	fakePrincipalPattern = regexp.MustCompile(`^arn:aws:iam::[0-9]{12}:(root|role/.+|user/.+)$`)
	fakeAccessFields     = []string{"regionId", "entrySourceCidrs", "privateLink", "dryRun"}
)

// setRegionAccess follows the contract: it replaces the whole setting, answers 409 for a region that
// is not built, and refuses a field it does not define, which is how a realm principal is refused.
func (f *CloudFake) setRegionAccess(request Request) Response {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.AccessFailures) > 0 {
		failure := f.AccessFailures[0]
		f.AccessFailures = f.AccessFailures[1:]
		return failure
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(request.Body), &fields); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	for name := range fields {
		if !slices.Contains(fakeAccessFields, name) {
			return clientError(http.StatusBadRequest, "unrecognized key "+name)
		}
	}
	var body struct {
		RegionID         string    `json:"regionId"`
		EntrySourceCIDRs *[]string `json:"entrySourceCidrs"`
		PrivateLink      *struct {
			Enabled            *bool     `json:"enabled"`
			AllowedPrincipals  *[]string `json:"allowedPrincipals"`
			AcceptanceRequired *bool     `json:"acceptanceRequired"`
		} `json:"privateLink"`
		DryRun bool `json:"dryRun"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	if body.PrivateLink != nil {
		var link map[string]json.RawMessage
		_ = json.Unmarshal(fields["privateLink"], &link)
		for name := range link {
			if !slices.Contains([]string{"enabled", "allowedPrincipals", "acceptanceRequired"}, name) {
				return clientError(http.StatusBadRequest, "unrecognized key "+name+" in privateLink")
			}
		}
		if body.PrivateLink.Enabled == nil {
			return clientError(http.StatusBadRequest, "privateLink.enabled is required")
		}
	}

	region, ok := f.regions[body.RegionID]
	if !ok {
		return clientError(http.StatusNotFound, "region not found")
	}
	switch {
	case region.Cloud != "aws":
		return clientError(http.StatusBadRequest, "access is available for AWS regions only")
	case region.GrantID == "":
		return clientError(http.StatusConflict, "the region is set up with an installer")
	case region.Status == "PENDING":
		return clientError(http.StatusConflict, "the region is not built yet")
	case region.Status != "ACTIVE":
		return clientError(http.StatusConflict, "the region is "+region.Status)
	}

	access := &FakeRegionAccess{}
	if body.EntrySourceCIDRs != nil {
		cidrs := *body.EntrySourceCIDRs
		if len(cidrs) > 10 {
			return clientError(http.StatusBadRequest, "at most 10 entry source networks")
		}
		seen := map[string]bool{}
		for _, cidr := range cidrs {
			prefix, err := netip.ParsePrefix(cidr)
			if err != nil || !prefix.Addr().Is4() || prefix != prefix.Masked() || prefix.String() != cidr {
				return clientError(http.StatusBadRequest, cidr+" is not an IPv4 network address")
			}
			if seen[cidr] {
				return clientError(http.StatusBadRequest, cidr+" is listed twice")
			}
			seen[cidr] = true
		}
		access.EntrySourceCIDRs = append([]string{}, cidrs...)
	}
	if body.PrivateLink != nil {
		link := &FakePrivateLink{Enabled: *body.PrivateLink.Enabled}
		if body.PrivateLink.AllowedPrincipals != nil {
			principals := *body.PrivateLink.AllowedPrincipals
			if len(principals) > 20 {
				return clientError(http.StatusBadRequest, "at most 20 allowed principals")
			}
			seen := map[string]bool{}
			for _, principal := range principals {
				if !fakePrincipalPattern.MatchString(principal) {
					return clientError(http.StatusBadRequest, principal+" is not an IAM principal ARN")
				}
				if seen[principal] {
					return clientError(http.StatusBadRequest, principal+" is listed twice")
				}
				seen[principal] = true
			}
			link.AllowedPrincipals = append([]string{}, principals...)
		}
		link.AcceptanceRequired = body.PrivateLink.AcceptanceRequired != nil && *body.PrivateLink.AcceptanceRequired
		if link.Enabled {
			if previous := regionPrivateLink(region); previous != nil && previous.Enabled {
				link.ServiceName, link.ServiceState, link.AvailabilityZoneIDs = previous.ServiceName, previous.ServiceState, previous.AvailabilityZoneIDs
				link.pendingPolls = previous.pendingPolls
			} else {
				link.ServiceName = "com.amazonaws.vpce." + region.CloudRegion + ".vpce-svc-" + region.ID
				link.ServiceState = "Available"
				link.AvailabilityZoneIDs = []string{"euc1-az1", "euc1-az2"}
				link.pendingPolls = f.AccessServicePolls
			}
		}
		access.PrivateLink = link
	}

	if !body.DryRun {
		region.Access = access
	}
	answer := map[string]any{"regionId": region.ID, "dryRun": body.DryRun}
	if access.EntrySourceCIDRs != nil {
		answer["entrySourceCidrs"] = access.EntrySourceCIDRs
	}
	if access.PrivateLink != nil {
		answer["privateLink"] = privateLinkJSON(access.PrivateLink, false)
	}
	return jsonResponse(http.StatusOK, answer)
}

func privateLinkJSON(link *FakePrivateLink, withService bool) map[string]any {
	described := map[string]any{"enabled": link.Enabled}
	if link.AllowedPrincipals != nil {
		described["allowedPrincipals"] = link.AllowedPrincipals
	}
	if link.AcceptanceRequired {
		described["acceptanceRequired"] = true
	}
	if withService && link.Enabled && link.pendingPolls == 0 {
		described["endpointService"] = map[string]any{
			"serviceName":         link.ServiceName,
			"state":               link.ServiceState,
			"availabilityZoneIds": link.AvailabilityZoneIDs,
		}
	}
	return described
}

func (f *CloudFake) deleteRegion(request Request) Response {
	var body struct {
		RegionID string `json:"regionId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	region, ok := f.regions[body.RegionID]
	if !ok {
		return clientError(http.StatusNotFound, "region not found")
	}
	switch {
	case region.Status == "DELETED":
		return jsonResponse(http.StatusOK, f.regionJSON(region))
	case region.Environments > 0:
		return clientError(http.StatusConflict, "the region still has environments")
	case region.Status != "DELETING":
		region.Status = "DELETING"
		region.deletingPolls = f.RegionDeletingPolls
	}
	if region.deletingPolls > 0 {
		region.deletingPolls--
		return clientError(http.StatusConflict, region.ID+" is being deleted")
	}
	region.Status = "DELETED"
	return jsonResponse(http.StatusOK, f.regionJSON(region))
}

// ByokKey returns the registration key that reserved a region id.
func (f *CloudFake) ByokKey(regionID string) *FakeByokKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.byokKeys[regionID]
}

// RegisterByokRegion simulates the BYOC chart registering with the key that reserved regionID, which
// is what creates the region at Restate.
func (f *CloudFake) RegisterByokRegion(regionID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := f.byokKeys[regionID]
	key.Registered = true
	f.regions[regionID] = &FakeByocRegion{
		ID:           regionID,
		Name:         regionID,
		DisplayName:  key.DisplayName,
		Cloud:        key.Cloud,
		CloudRegion:  key.ProviderRegion,
		CloudAccount: "customer-project",
		Status:       "ACTIVE",
	}
}

func (f *CloudFake) createByokRegistrationKey(request Request) Response {
	var body struct {
		Cloud             string `json:"cloud"`
		ProviderRegion    string `json:"providerRegion"`
		RegionDisplayName string `json:"regionDisplayName"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	if (body.Cloud != "gcp" && body.Cloud != "aws" && body.Cloud != "azure") || body.ProviderRegion == "" {
		return clientError(http.StatusBadRequest, "BYOK supports gcp, aws and azure, and the provider region is required")
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	unused := 0
	for _, key := range f.byokKeys {
		if !key.Registered {
			unused++
		}
	}
	if f.ByokKeyLimit > 0 && unused >= f.ByokKeyLimit {
		return clientError(http.StatusTooManyRequests, "the account already holds the most registration keys that no region has used")
	}

	f.byokKeyCounter++
	key := &FakeByokKey{
		Secret:         fmt.Sprintf("rrk_%d.fakesecret%d", f.byokKeyCounter, f.byokKeyCounter),
		RegionID:       fmt.Sprintf("rgn_byok%d", f.byokKeyCounter),
		Cloud:          body.Cloud,
		ProviderRegion: body.ProviderRegion,
		DisplayName:    body.RegionDisplayName,
	}
	f.byokKeys[key.RegionID] = key
	response := map[string]any{
		"registrationKey": key.Secret,
		"regionId":        key.RegionID,
		"expiresAt":       "2026-11-18T16:00:00.000Z",
	}
	if !f.OmitByokImagePull {
		response["imagePull"] = map[string]any{
			"registry":         "registry.fake.restate.cloud",
			"username":         "restate",
			"password":         fmt.Sprintf("key_fakepull%d", f.byokKeyCounter),
			"repositoryPrefix": "registry.fake.restate.cloud/fake-",
		}
	}
	return jsonResponse(http.StatusOK, response)
}

// deleteByokRegion answers as the API describes: 404 for a region that does not exist, which includes
// one whose key no chart has used, and 409 while the region hosts environments.
func (f *CloudFake) deleteByokRegion(request Request) Response {
	var body struct {
		RegionID string `json:"regionId"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	region, ok := f.regions[body.RegionID]
	if !ok || f.byokKeys[body.RegionID] == nil {
		return clientError(http.StatusNotFound, "region not found")
	}
	if region.Status == "DELETED" {
		return jsonResponse(http.StatusOK, map[string]any{"regionId": region.ID, "status": "DELETED"})
	}
	if region.Environments > 0 {
		return clientError(http.StatusConflict, "the account still has environments in the region")
	}
	region.Status = "DELETED"
	return jsonResponse(http.StatusOK, map[string]any{"regionId": region.ID, "status": "DELETED"})
}

func (f *CloudFake) regionJSON(region *FakeByocRegion) map[string]any {
	described := map[string]any{
		"regionId":       region.ID,
		"name":           region.Name,
		"displayName":    region.DisplayName,
		"setup":          "GRANT",
		"cloud":          region.Cloud,
		"cloudRegion":    region.CloudRegion,
		"infrastructure": map[string]any{},
		"grantId":        region.GrantID,
		"status":         region.Status,
		"createdAt":      "2026-11-12T00:02:00.000Z",
	}
	if region.MachineType != "" {
		described["infrastructure"] = map[string]any{"machineType": region.MachineType}
	}
	switch region.Cloud {
	case "aws":
		described["aws"] = map[string]any{"accountId": region.CloudAccount}
	case "gcp":
		described["gcp"] = map[string]any{"projectId": region.CloudAccount}
	case "azure":
		described["azure"] = map[string]any{"subscriptionId": region.CloudAccount}
	}
	if region.Status == "PENDING" {
		described["statusReason"] = "CREATING_INFRASTRUCTURE"
	}
	if region.Access != nil {
		access := map[string]any{}
		if region.Access.EntrySourceCIDRs != nil {
			access["entrySourceCidrs"] = region.Access.EntrySourceCIDRs
		}
		if link := region.Access.PrivateLink; link != nil && (link.Enabled || !f.OmitDisabledPrivateLink) {
			access["privateLink"] = privateLinkJSON(link, true)
		}
		described["access"] = access
	}
	return described
}

// Directory and role-binding state. OrganizationManagementKey gates all of these: an account key or
// an organization's region-grant key has no directory or RBAC access.

type fakeRoleBindingScope struct {
	Kind           string `json:"kind"`
	AccountID      string `json:"accountId"`
	OrganizationID string `json:"organizationId"`
}

type fakeRoleBindingSubject struct {
	Kind    string `json:"kind"`
	UserID  string `json:"userId"`
	GroupID string `json:"groupId"`
}

func (f *CloudFake) requireOrganizationManagementKey() *Response {
	if f.OrganizationManagementKey {
		return nil
	}
	response := clientError(http.StatusForbidden, "this key cannot read the organization directory or manage role bindings")
	return &response
}

func (f *CloudFake) scopeExistsLocked(scope fakeRoleBindingScope) bool {
	switch scope.Kind {
	case "ACCOUNT":
		return scope.AccountID != "" && f.knownAccountIDs[scope.AccountID]
	case "ORGANIZATION":
		return scope.OrganizationID != "" && scope.OrganizationID == f.OrganizationID
	default:
		return false
	}
}

// AllowAccountID lets role-binding requests address another known account, for tests that change a
// provider's default account_id without recreating the fake.
func (f *CloudFake) AllowAccountID(accountID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.knownAccountIDs == nil {
		f.knownAccountIDs = map[string]bool{}
	}
	f.knownAccountIDs[accountID] = true
}

func fakeRoleBindingKey(scope fakeRoleBindingScope, subject fakeRoleBindingSubject) string {
	scopeID := scope.AccountID + scope.OrganizationID
	subjectID := subject.UserID + subject.GroupID
	return strings.Join([]string{scope.Kind, scopeID, subject.Kind, subjectID}, "|")
}

func fakeRoleBindingJSONScope(scope fakeRoleBindingScope) map[string]any {
	switch scope.Kind {
	case "ACCOUNT":
		return map[string]any{"kind": "ACCOUNT", "accountId": scope.AccountID}
	default:
		return map[string]any{"kind": "ORGANIZATION", "organizationId": scope.OrganizationID}
	}
}

func fakeRoleBindingJSONSubject(subject fakeRoleBindingSubject) map[string]any {
	switch subject.Kind {
	case "USER":
		return map[string]any{"kind": "USER", "userId": subject.UserID}
	case "GROUP":
		return map[string]any{"kind": "GROUP", "groupId": subject.GroupID}
	default:
		return map[string]any{"kind": "ORGANIZATION_MEMBERS"}
	}
}

func (f *CloudFake) nextRevisionLocked() string {
	f.revisionCounter++
	return fmt.Sprintf("rev_%d", f.revisionCounter)
}

func (f *CloudFake) revisionForLocked(key string) string {
	if revision, ok := f.bindingRevisions[key]; ok {
		return revision
	}
	revision := f.nextRevisionLocked()
	f.bindingRevisions[key] = revision
	return revision
}

func (f *CloudFake) bindingEntryJSON(binding FakeRoleBinding, scope fakeRoleBindingScope, subject fakeRoleBindingSubject, roles []string, revision string, inherited bool) map[string]any {
	entry := map[string]any{
		"scope":   fakeRoleBindingJSONScope(scope),
		"subject": fakeRoleBindingJSONSubject(subject),
		"roles":   roles,
	}
	if revision != "" {
		entry["revision"] = revision
	}
	if inherited {
		entry["inheritedFrom"] = map[string]any{"kind": "ORGANIZATION", "organizationId": scope.OrganizationID}
	}
	return entry
}

func (f *CloudFake) listOrganizationGroups(request Request) Response {
	_ = request
	f.mu.Lock()
	defer f.mu.Unlock()
	if failed := f.requireOrganizationManagementKey(); failed != nil {
		return *failed
	}
	groups := make([]map[string]any, 0, len(f.OrgGroups))
	for _, group := range f.OrgGroups {
		groups = append(groups, map[string]any{"groupId": group.ID, "name": group.Name, "status": group.Status})
	}
	return jsonResponse(http.StatusOK, map[string]any{"groups": groups})
}

func (f *CloudFake) listOrganizationUsers(request Request) Response {
	_ = request
	f.mu.Lock()
	defer f.mu.Unlock()
	if failed := f.requireOrganizationManagementKey(); failed != nil {
		return *failed
	}
	users := make([]map[string]any, 0, len(f.OrgUsers))
	for _, user := range f.OrgUsers {
		entry := map[string]any{"userId": user.ID}
		if user.Email != "" {
			entry["email"] = user.Email
		}
		users = append(users, entry)
	}
	return jsonResponse(http.StatusOK, map[string]any{"users": users})
}

func (f *CloudFake) listAccounts(request Request) Response {
	_ = request
	f.mu.Lock()
	defer f.mu.Unlock()
	if failed := f.requireOrganizationManagementKey(); failed != nil {
		return *failed
	}
	accounts := make([]map[string]any, 0, max(1, len(f.Accounts)))
	if len(f.Accounts) == 0 {
		accounts = append(accounts, map[string]any{
			"accountId":      f.accountID,
			"name":           "test-account",
			"organizationId": f.OrganizationID,
		})
	} else {
		for _, account := range f.Accounts {
			entry := map[string]any{"accountId": account.ID, "name": account.Name}
			if account.OrganizationID != "" {
				entry["organizationId"] = account.OrganizationID
			}
			if account.OwnershipType != "" {
				entry["ownershipType"] = account.OwnershipType
			}
			if len(account.Roles) > 0 {
				entry["roles"] = account.Roles
			}
			accounts = append(accounts, entry)
		}
	}
	return jsonResponse(http.StatusOK, map[string]any{"accounts": accounts})
}

func (f *CloudFake) listRoleBindings(request Request) Response {
	var body struct {
		Scope   fakeRoleBindingScope    `json:"scope"`
		Subject *fakeRoleBindingSubject `json:"subject"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if failed := f.requireOrganizationManagementKey(); failed != nil {
		return *failed
	}
	if !f.scopeExistsLocked(body.Scope) {
		return clientError(http.StatusNotFound, "the scope does not exist")
	}
	if f.failBindingReads > 0 {
		f.failBindingReads--
		return clientError(http.StatusForbidden, "the role binding could not be read back")
	}

	items := make([]map[string]any, 0)
	if body.Subject != nil {
		subject := *body.Subject
		key := fakeRoleBindingKey(body.Scope, subject)
		revision := f.revisionForLocked(key)
		roles := []string{}
		if binding, ok := f.RoleBindings[key]; ok {
			roles = append([]string{}, binding.Roles...)
			revision = binding.Revision
		}
		items = append(items, f.bindingEntryJSON(FakeRoleBinding{}, body.Scope, subject, roles, revision, false))
	} else {
		keys := make([]string, 0, len(f.RoleBindings))
		for key := range f.RoleBindings {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			binding := f.RoleBindings[key]
			if len(binding.Roles) == 0 {
				continue
			}
			scope := fakeRoleBindingScope{Kind: binding.ScopeKind, AccountID: binding.AccountID, OrganizationID: binding.OrganizationID}
			if scope != body.Scope {
				continue
			}
			subject := fakeRoleBindingSubject{Kind: binding.SubjectKind, UserID: binding.UserID, GroupID: binding.GroupID}
			revision := binding.Revision
			if revision == "" {
				revision = f.revisionForLocked(key)
			}
			items = append(items, f.bindingEntryJSON(*binding, scope, subject, append([]string{}, binding.Roles...), revision, false))
		}
	}

	// An ACCOUNT-scope listing includes an inherited entry for every organization-wide account role
	// binding: it carries the organization scope, no revision and inheritedFrom.
	if body.Scope.Kind == "ACCOUNT" {
		keys := make([]string, 0, len(f.RoleBindings))
		for key := range f.RoleBindings {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			binding := f.RoleBindings[key]
			if binding.ScopeKind != "ORGANIZATION" || binding.OrganizationID != f.OrganizationID || len(binding.Roles) == 0 {
				continue
			}
			subject := fakeRoleBindingSubject{Kind: binding.SubjectKind, UserID: binding.UserID, GroupID: binding.GroupID}
			if body.Subject != nil && !fakeRoleBindingSubjectMatches(subject, *body.Subject) {
				continue
			}
			accountRoles := make([]string, 0, len(binding.Roles))
			for _, role := range binding.Roles {
				if fakeIsAccountRole(role) {
					accountRoles = append(accountRoles, role)
				}
			}
			if len(accountRoles) == 0 {
				continue
			}
			scope := fakeRoleBindingScope{Kind: "ORGANIZATION", OrganizationID: binding.OrganizationID}
			items = append(items, f.bindingEntryJSON(FakeRoleBinding{}, scope, subject, accountRoles, "", true))
		}
	}
	return jsonResponse(http.StatusOK, map[string]any{"items": items})
}

func fakeIsAccountRole(role string) bool {
	return strings.HasPrefix(role, "restate/Account") || (role != "" && !strings.HasPrefix(role, "restate/"))
}

func fakeRoleBindingSubjectMatches(a, b fakeRoleBindingSubject) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case "USER":
		return a.UserID == b.UserID
	case "GROUP":
		return a.GroupID == b.GroupID
	default:
		return true
	}
}

func (f *CloudFake) putRoleBinding(request Request) Response {
	var body struct {
		Scope            fakeRoleBindingScope   `json:"scope"`
		Subject          fakeRoleBindingSubject `json:"subject"`
		Roles            []string               `json:"roles"`
		ExpectedRevision *string                `json:"expectedRevision"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if failed := f.requireOrganizationManagementKey(); failed != nil {
		return *failed
	}
	if !f.scopeExistsLocked(body.Scope) {
		return clientError(http.StatusNotFound, "the scope does not exist")
	}
	if f.ConflictOnPutRoleBinding {
		f.ConflictOnPutRoleBinding = false
		if body.ExpectedRevision == nil || *body.ExpectedRevision == "" {
			return clientError(http.StatusBadRequest, "expectedRevision is required for a conditional PutRoleBinding")
		}
		return clientError(http.StatusConflict, "the role binding changed since expectedRevision was read")
	}
	if body.Subject.Kind == "ORGANIZATION_MEMBERS" && body.Scope.Kind != "ACCOUNT" {
		return clientError(http.StatusBadRequest, "organization membership bindings are valid at ACCOUNT scope only")
	}
	if len(body.Roles) == 0 {
		return clientError(http.StatusBadRequest, "roles must contain at least one role")
	}
	key := fakeRoleBindingKey(body.Scope, body.Subject)
	current := f.revisionForLocked(key)
	if body.ExpectedRevision != nil && *body.ExpectedRevision != current {
		return clientError(http.StatusConflict, "the role binding changed since expectedRevision was read")
	}
	revision := f.nextRevisionLocked()
	binding := &FakeRoleBinding{
		ScopeKind:      body.Scope.Kind,
		AccountID:      body.Scope.AccountID,
		OrganizationID: body.Scope.OrganizationID,
		SubjectKind:    body.Subject.Kind,
		UserID:         body.Subject.UserID,
		GroupID:        body.Subject.GroupID,
		Roles:          append([]string{}, body.Roles...),
		Revision:       revision,
	}
	f.RoleBindings[key] = binding
	f.bindingRevisions[key] = revision
	if f.FailRoleBindingReadAfterPut {
		f.failBindingReads = 1
	}
	entry := f.bindingEntryJSON(*binding, body.Scope, body.Subject, binding.Roles, revision, false)
	return jsonResponse(http.StatusOK, map[string]any{"binding": entry})
}

func (f *CloudFake) deleteRoleBinding(request Request) Response {
	var body struct {
		Scope            fakeRoleBindingScope   `json:"scope"`
		Subject          fakeRoleBindingSubject `json:"subject"`
		ExpectedRevision *string                `json:"expectedRevision"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		return clientError(http.StatusBadRequest, "malformed request body")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if failed := f.requireOrganizationManagementKey(); failed != nil {
		return *failed
	}
	if !f.scopeExistsLocked(body.Scope) {
		return clientError(http.StatusNotFound, "the scope does not exist")
	}
	if f.ConflictOnDeleteRoleBinding {
		f.ConflictOnDeleteRoleBinding = false
		if body.ExpectedRevision == nil || *body.ExpectedRevision == "" {
			return clientError(http.StatusBadRequest, "expectedRevision is required for a conditional DeleteRoleBinding")
		}
		return clientError(http.StatusConflict, "the role binding changed since expectedRevision was read")
	}
	key := fakeRoleBindingKey(body.Scope, body.Subject)
	current := f.revisionForLocked(key)
	if body.ExpectedRevision != nil && *body.ExpectedRevision != current {
		return clientError(http.StatusConflict, "the role binding changed since expectedRevision was read")
	}
	delete(f.RoleBindings, key)
	revision := f.nextRevisionLocked()
	f.bindingRevisions[key] = revision
	return jsonResponse(http.StatusOK, map[string]any{})
}

// SetRoleBinding writes a binding directly, as another administrator would, and advances its
// revision. Pass an empty roles slice to simulate someone clearing the roles outside Terraform.
func (f *CloudFake) SetRoleBinding(scopeKind, accountID, organizationID, subjectKind, userID, groupID string, roles []string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	scope := fakeRoleBindingScope{Kind: scopeKind, AccountID: accountID, OrganizationID: organizationID}
	subject := fakeRoleBindingSubject{Kind: subjectKind, UserID: userID, GroupID: groupID}
	key := fakeRoleBindingKey(scope, subject)
	revision := f.nextRevisionLocked()
	f.bindingRevisions[key] = revision
	if len(roles) == 0 {
		delete(f.RoleBindings, key)
		return revision
	}
	f.RoleBindings[key] = &FakeRoleBinding{
		ScopeKind:      scopeKind,
		AccountID:      accountID,
		OrganizationID: organizationID,
		SubjectKind:    subjectKind,
		UserID:         userID,
		GroupID:        groupID,
		Roles:          append([]string{}, roles...),
		Revision:       revision,
	}
	return revision
}

// DeleteRoleBindingOutOfBand removes a binding as another administrator would, advancing its
// revision so a conditional write from stale state is refused.
func (f *CloudFake) DeleteRoleBindingOutOfBand(scopeKind, accountID, organizationID, subjectKind, userID, groupID string) {
	f.SetRoleBinding(scopeKind, accountID, organizationID, subjectKind, userID, groupID, nil)
}

// RoleBinding returns a binding's state, or nil when it has none.
func (f *CloudFake) RoleBinding(scopeKind, accountID, organizationID, subjectKind, userID, groupID string) *FakeRoleBinding {
	f.mu.Lock()
	defer f.mu.Unlock()
	scope := fakeRoleBindingScope{Kind: scopeKind, AccountID: accountID, OrganizationID: organizationID}
	subject := fakeRoleBindingSubject{Kind: subjectKind, UserID: userID, GroupID: groupID}
	return f.RoleBindings[fakeRoleBindingKey(scope, subject)]
}

func jsonResponse(status int, body map[string]any) Response {
	encoded, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return Response{Status: status, Body: string(encoded)}
}

func clientError(status int, message string) Response {
	return jsonResponse(status, map[string]any{"code": status, "message": message})
}
