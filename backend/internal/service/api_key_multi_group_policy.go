package service

import (
	"context"
	"slices"

	"github.com/Wei-Shaw/sub2api/internal/config"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var ErrAPIKeyMultiGroupDisabled = infraerrors.BadRequest("API_KEY_MULTI_GROUP_DISABLED", "This site has disabled API key multi-group binding; select only the primary group")
var ErrAPIKeyPrimaryGroupRequired = infraerrors.Forbidden("API_KEY_PRIMARY_GROUP_REQUIRED", "API key requires a valid primary group while multi-group is disabled")
var ErrAPIKeyGroupPolicyUnavailable = infraerrors.ServiceUnavailable("API_KEY_GROUP_POLICY_UNAVAILABLE", "API key group policy is unavailable")

// APIKeyGroupPolicy is deliberately independent of key cache snapshots.
type APIKeyGroupPolicy interface {
	APIKeyMultiGroupEnabled(context.Context) (bool, error)
}

func (s *APIKeyService) SetGroupPolicy(policy APIKeyGroupPolicy) { s.groupPolicy = policy }

func (s *APIKeyService) multiGroupEnabled(ctx context.Context) (bool, error) {
	if s.groupPolicy == nil {
		return true, nil // legacy constructors; production provider always wires policy
	}
	return s.groupPolicy.APIKeyMultiGroupEnabled(ctx)
}

func (s *APIKeyService) validateGroupSubmission(ctx context.Context, primary *int64, ids []int64) (bool, error) {
	enabled, err := s.multiGroupEnabled(ctx)
	if err != nil {
		return false, err
	}
	if !enabled && (len(ids) > 1 || (primary != nil && len(ids) == 1 && *primary != ids[0])) {
		return false, ErrAPIKeyMultiGroupDisabled
	}
	return enabled, nil
}

// primaryGroupOnly makes a request-local view. Persistent bindings and shared
// auth snapshots retain all groups, so re-enabling policy restores them.
func primaryGroupOnly(key *APIKey) (*APIKey, error) {
	if key == nil || key.GroupID == nil || *key.GroupID <= 0 || key.Group == nil || key.Group.ID != *key.GroupID ||
		(key.primaryOnlyGroupID > 0 && key.primaryOnlyGroupID != *key.GroupID) {
		return nil, ErrAPIKeyPrimaryGroupRequired
	}
	copyKey := *key
	for _, id := range key.ConfiguredGroupIDs() {
		if id > 0 && id != *key.GroupID {
			copyKey.primaryOnlyGroupID = *key.GroupID
			break
		}
	}
	copyKey.GroupIDs = []int64{*key.GroupID}
	// The projection is request-local. Routing and fallback metadata must not
	// reintroduce groups excluded by an existing authorization constraint.
	copyKey.GroupRouting = nil
	copyKey.GroupRoutes = nil
	group := *key.Group
	group.FallbackGroupID = nil
	group.FallbackGroupIDOnInvalidRequest = nil
	copyKey.Group = &group
	return &copyKey, nil
}

// validForkGroupRouting recognizes the fork's existing routing contracts. A
// non-nil but malformed policy cannot act as an exemption from group_ids policy.
func validForkGroupRouting(key *APIKey) (bool, error) {
	if key == nil {
		return false, nil
	}
	if key.GroupRouting != nil {
		_, err := normalizeAPIKeyGroupRouting(key.GroupRouting)
		return err == nil, err
	}
	if len(key.GroupRoutes) > 0 {
		_, err := normalizeAPIKeyGroupRoutes(key.GroupRoutes)
		return err == nil, err
	}
	return false, nil
}

// apiKeyGroupBindingAllows combines configured membership with the authoritative
// enabled-route filter. Unified routing already applies that filter in its IDs.
func apiKeyGroupBindingAllows(key *APIKey, id int64) bool {
	if key == nil || !slices.Contains(key.ConfiguredGroupIDs(), id) {
		return false
	}
	if key.GroupRouting != nil || len(key.GroupRoutes) == 0 {
		return true
	}
	for _, route := range key.GroupRoutes {
		if route.GroupID == id {
			return route.Enabled
		}
	}
	return false
}

// apiKeyGroupPolicyView returns a request-local view and whether it must remain
// primary-only after hydration. Pinning reads this once before changing GroupID.
func (s *APIKeyService) apiKeyGroupPolicyView(ctx context.Context, key *APIKey) (*APIKey, bool, error) {
	forkRouting, err := validForkGroupRouting(key)
	if err != nil {
		return nil, false, err
	}
	var constraint int64
	if key != nil {
		constraint = key.primaryOnlyGroupID
	}
	if contextGroup, restricted := primaryOnlyGroupFromContext(ctx); restricted {
		if constraint > 0 && constraint != contextGroup {
			return nil, false, ErrAPIKeyPrimaryGroupRequired
		}
		constraint = contextGroup
	}
	if constraint > 0 {
		if key == nil || key.GroupID == nil || *key.GroupID != constraint || !apiKeyGroupBindingAllows(key, constraint) {
			return nil, false, ErrAPIKeyPrimaryGroupRequired
		}
		view, err := primaryGroupOnly(key)
		if err != nil {
			return nil, false, err
		}
		view.primaryOnlyGroupID = constraint
		return view, true, nil
	}
	// Regional auth owns its policy snapshot. Valid fork route strategies keep
	// their existing authority independently of the new group_ids site switch.
	if s.localAuth != nil || forkRouting {
		return key, false, nil
	}
	enabled, err := s.multiGroupEnabled(ctx)
	if err != nil {
		return nil, false, err
	}
	if enabled {
		return key, false, nil
	}
	view, err := primaryGroupOnly(key)
	return view, true, err
}

func (s *APIKeyService) applyGroupPolicy(ctx context.Context, key *APIKey) (*APIKey, error) {
	view, _, err := s.apiKeyGroupPolicyView(ctx, key)
	return view, err
}

type apiKeyGroupConstraintKey struct{}
type apiKeyAccountConstraintKey struct{}

func apiKeyAllowsAccountID(ctx context.Context, id int64) bool {
	ids := apiKeyAccountIDs(ctx)
	if len(ids) == 0 {
		return true
	}
	_, found := slices.BinarySearch(ids, id)
	return found
}

func apiKeyAccountIDs(ctx context.Context) []int64 {
	ids, _ := ctx.Value(apiKeyAccountConstraintKey{}).([]int64)
	return ids
}

// PrimaryOnlyGroupID is an authentication identity component for queued and WS
// revalidation. A change requires a new request rather than a stale route.
func (k *APIKey) PrimaryOnlyGroupID() int64 {
	if k == nil {
		return 0
	}
	return k.primaryOnlyGroupID
}

// WithAPIKeyGroupConstraint carries only server-derived authorization state.
// An existing restriction cannot be relaxed by a later request-local key view.
func WithAPIKeyGroupConstraint(ctx context.Context, key *APIKey) context.Context {
	if key == nil {
		return ctx
	}
	if len(key.AllowedAccountIDs) != 0 && len(apiKeyAccountIDs(ctx)) == 0 {
		ids := slices.Clone(key.AllowedAccountIDs)
		slices.Sort(ids)
		ctx = context.WithValue(ctx, apiKeyAccountConstraintKey{}, ids)
	}
	if key.primaryOnlyGroupID <= 0 {
		return ctx
	}
	if _, restricted := primaryOnlyGroupFromContext(ctx); restricted {
		return ctx
	}
	return context.WithValue(ctx, apiKeyGroupConstraintKey{}, key.primaryOnlyGroupID)
}

func primaryOnlyGroupFromContext(ctx context.Context) (int64, bool) {
	id, _ := ctx.Value(apiKeyGroupConstraintKey{}).(int64)
	return id, id > 0
}

func apiKeyAccountScopeRestricted(ctx context.Context) bool {
	_, primaryOnly := primaryOnlyGroupFromContext(ctx)
	return primaryOnly || len(apiKeyAccountIDs(ctx)) != 0
}

func accountAllowedByAPIKeyGroup(ctx context.Context, account *Account) bool {
	if account == nil {
		return !apiKeyAccountScopeRestricted(ctx)
	}
	id, restricted := primaryOnlyGroupFromContext(ctx)
	return (!restricted || slices.Contains(account.GroupIDs, id)) && apiKeyAllowsAccountID(ctx, account.ID)
}

// simpleModeAccountScope preserves platform-wide legacy simple scheduling only
// when the configured pool is shared and the request has no primary-only binding.
func simpleModeAccountScope(ctx context.Context, cfg *config.Config) bool {
	_, restricted := primaryOnlyGroupFromContext(ctx)
	return cfg != nil && cfg.UsesSharedSimpleModePool() && !restricted
}

// Copy before filtering: scheduler/auth cache slices are shared with other keys.
func filterAPIKeyGroupAccounts(ctx context.Context, accounts []Account) []Account {
	if !apiKeyAccountScopeRestricted(ctx) {
		return accounts
	}
	filtered := make([]Account, 0, len(accounts))
	for i := range accounts {
		if accountAllowedByAPIKeyGroup(ctx, &accounts[i]) {
			filtered = append(filtered, accounts[i])
		}
	}
	return filtered
}
