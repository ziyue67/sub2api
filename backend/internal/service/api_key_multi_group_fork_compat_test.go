//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type forkCompatGroupPolicy struct {
	enabled bool
	reads   int
}

func (p *forkCompatGroupPolicy) APIKeyMultiGroupEnabled(context.Context) (bool, error) {
	p.reads++
	return p.enabled, nil
}

func forkCompatGroupFixture(strategy string) (*APIKeyService, *APIKey, *forkCompatGroupPolicy) {
	fallback := int64(2)
	groups := map[int64]*Group{
		1: {ID: 1, Status: StatusActive, Platform: PlatformOpenAI, RateMultiplier: 1, FallbackGroupID: &fallback, FallbackGroupIDOnInvalidRequest: &fallback},
		2: {ID: 2, Status: StatusActive, Platform: PlatformOpenAI, RateMultiplier: 0.5},
	}
	primary := int64(1)
	key := &APIKey{ID: 41, UserID: 7, User: &User{ID: 7, Balance: 10}, GroupID: &primary, Group: groups[1], QuotaUsed: 12.34, Usage5h: 4}
	routes := []domain.APIKeyGroupRoute{
		{GroupID: 1, Priority: 1, Weight: 1, Enabled: true, CooldownSeconds: 60},
		{GroupID: 2, Priority: 2, Weight: 3, Enabled: true, CooldownSeconds: 60},
	}
	if strategy == "legacy" {
		key.GroupIDs = []int64{1, 2}
		key.GroupRoutes = routes
	} else {
		applyAPIKeyGroupRouting(key, &domain.APIKeyGroupRouting{Strategy: strategy, Failover: true, Routes: routes})
	}
	key.Group = groups[*key.GroupID]
	policy := &forkCompatGroupPolicy{}
	svc := &APIKeyService{
		groupPolicy:       policy,
		groupRepo:         multiGroupRepoStub{groups: groups},
		groupRouter:       multiGroupRouterStub{1: {Available: true}, 2: {Available: true}},
		userGroupRateRepo: multiGroupRateStub{},
	}
	return svc, key, policy
}

func TestMultiGroupForkCompatClosedSwitchKeepsRoutingAndBillingIdentity(t *testing.T) {
	for _, strategy := range []string{APIKeyRoutingLowestRate, APIKeyRoutingPriority, "legacy"} {
		t.Run(strategy, func(t *testing.T) {
			svc, key, policy := forkCompatGroupFixture(strategy)
			ctx := context.Background()
			originalPolicy := cloneAPIKeyGroupRouting(key.GroupRouting)
			originalRoutes := append([]domain.APIKeyGroupRoute(nil), key.GroupRoutes...)
			view, err := svc.applyGroupPolicy(ctx, key)
			require.NoError(t, err)
			require.Same(t, key, view)
			require.Equal(t, []int64{1, 2}, view.ConfiguredGroupIDs())
			selected, err := svc.SelectRequestGroup(ctx, key, nil, "token", nil, func(candidate *APIKey) bool {
				return *candidate.GroupID == 2
			}, false)
			require.NoError(t, err)
			require.Equal(t, int64(2), *selected.GroupID)
			require.Equal(t, float64(0.5), selected.Group.RateMultiplier)
			require.Equal(t, 12.34, selected.QuotaUsed)
			require.Equal(t, float64(4), selected.Usage5h)
			require.NotNil(t, selected.requestGroupRouting)
			require.Zero(t, selected.PrimaryOnlyGroupID())

			pinned, err := svc.PinAPIKeyGroup(ctx, key, 2)
			require.NoError(t, err)
			require.Equal(t, int64(2), *pinned.GroupID)
			require.Equal(t, float64(0.5), pinned.Group.RateMultiplier)
			require.Equal(t, 12.34, pinned.QuotaUsed)
			require.Equal(t, originalPolicy, pinned.GroupRouting)
			require.Equal(t, originalRoutes, pinned.GroupRoutes)
			require.Equal(t, int64(1), *key.GroupID)
			require.Equal(t, originalPolicy, key.GroupRouting)
			require.Equal(t, originalRoutes, key.GroupRoutes)
			require.Zero(t, policy.reads, "the incoming group_ids setting does not govern valid fork routing")
		})
	}
}

func TestMultiGroupForkCompatClosedSwitchKeepsFailoverFilters(t *testing.T) {
	svc, key, _ := forkCompatGroupFixture(APIKeyRoutingLowestRate)
	ctx := context.Background()
	selected, err := svc.SelectRequestGroup(ctx, key, []string{"gpt-5"}, "token", nil, nil, false)
	require.NoError(t, err)
	require.Equal(t, int64(2), *selected.GroupID)
	switched, err := svc.ApplyNextGroupRoute(ctx, selected, map[int64]struct{}{2: {}})
	require.NoError(t, err)
	require.True(t, switched)
	require.Equal(t, int64(1), *selected.GroupID)
	require.Equal(t, float64(1), selected.Group.RateMultiplier)
	require.Equal(t, 12.34, selected.QuotaUsed, "failover must not debit the key")

	svc.userGroupRateRepo = multiGroupRateStub{denied: map[int64][]string{2: {"gpt-5"}}}
	selected, err = svc.SelectRequestGroup(ctx, key, []string{"gpt-5"}, "token", nil, nil, false)
	require.NoError(t, err)
	require.Equal(t, int64(1), *selected.GroupID)
	switched, err = svc.ApplyNextGroupRoute(ctx, selected, map[int64]struct{}{1: {}})
	require.NoError(t, err)
	require.False(t, switched, "the setting exemption cannot bypass model restrictions on retry")
}

func TestMultiGroupForkCompatMalformedPoliciesCannotClaimExemption(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*APIKey)
	}{
		{"empty_object", func(key *APIKey) { key.GroupRouting = &domain.APIKeyGroupRouting{} }},
		{"empty_routes", func(key *APIKey) { key.GroupRouting.Routes = nil }},
		{"unknown_strategy", func(key *APIKey) { key.GroupRouting.Strategy = "unknown" }},
		{"duplicate_group", func(key *APIKey) { key.GroupRouting.Routes[1].GroupID = 1 }},
		{"invalid_weight", func(key *APIKey) { key.GroupRouting.Routes[0].Weight = 0 }},
		{"invalid_cooldown", func(key *APIKey) { key.GroupRouting.Routes[0].CooldownSeconds = 86401 }},
		{"legacy_duplicate", func(key *APIKey) {
			key.GroupRouting = nil
			key.GroupRoutes[1].GroupID = 1
		}},
		{"legacy_invalid_weight", func(key *APIKey) {
			key.GroupRouting = nil
			key.GroupRoutes[0].Weight = 0
		}},
		{"legacy_negative_cooldown", func(key *APIKey) {
			key.GroupRouting = nil
			key.GroupRoutes[0].CooldownSeconds = -1
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, enabled := range []bool{false, true} {
				svc, key, policy := forkCompatGroupFixture(APIKeyRoutingLowestRate)
				policy.enabled = enabled
				tc.mutate(key)
				_, err := svc.applyGroupPolicy(context.Background(), key)
				require.ErrorIs(t, err, ErrAPIKeyGroupRouteInvalid)
				_, err = svc.PinAPIKeyGroup(context.Background(), key, 1)
				require.ErrorIs(t, err, ErrAPIKeyGroupRouteInvalid)
				_, err = svc.SelectRequestGroup(context.Background(), key, nil, "token", nil, nil, false)
				require.ErrorIs(t, err, ErrAPIKeyGroupRouteInvalid)
			}
		})
	}
}

func TestMultiGroupForkCompatStillChecksEnabledRoutesAndGroupPermission(t *testing.T) {
	for _, strategy := range []string{APIKeyRoutingLowestRate, "legacy"} {
		for _, scenario := range []string{"revoked", "inactive", "route_disabled"} {
			t.Run(strategy+"/"+scenario, func(t *testing.T) {
				svc, key, _ := forkCompatGroupFixture(strategy)
				group := svc.groupRepo.(multiGroupRepoStub).groups[2]
				switch scenario {
				case "revoked":
					group.IsExclusive = true
				case "inactive":
					group.Status = StatusDisabled
				case "route_disabled":
					key.GroupRoutes[1].Enabled = false
					if key.GroupRouting != nil {
						key.GroupRouting.Routes[1].Enabled = false
					}
				}
				_, err := svc.PinAPIKeyGroup(context.Background(), key, 2)
				if scenario == "route_disabled" {
					require.Equal(t, "API_KEY_GROUP_CHANGED", infraerrors.Reason(err))
				} else {
					require.ErrorIs(t, err, ErrGroupNotAllowed)
				}
				selected, err := svc.SelectRequestGroup(context.Background(), key, nil, "token", nil, nil, false)
				require.NoError(t, err)
				require.Equal(t, int64(1), *selected.GroupID)
			})
		}
	}
}

func TestMultiGroupForkCompatExistingConstraintSurvivesRoutingAndSwitch(t *testing.T) {
	for _, strategy := range []string{APIKeyRoutingLowestRate, "legacy"} {
		for _, source := range []string{"key", "context", "both"} {
			for _, enabled := range []bool{false, true} {
				t.Run(strategy+"/"+source+map[bool]string{true: "/enabled", false: "/disabled"}[enabled], func(t *testing.T) {
					svc, key, policy := forkCompatGroupFixture(strategy)
					policy.enabled = enabled
					ctx := context.Background()
					if source != "context" {
						key.primaryOnlyGroupID = 1
					}
					if source != "key" {
						ctx = WithAPIKeyGroupConstraint(ctx, &APIKey{primaryOnlyGroupID: 1})
					}
					view, err := svc.applyGroupPolicy(ctx, key)
					require.NoError(t, err)
					require.Equal(t, []int64{1}, view.ConfiguredGroupIDs())
					require.Equal(t, int64(1), view.PrimaryOnlyGroupID())
					require.Nil(t, view.GroupRouting)
					require.Empty(t, view.GroupRoutes)
					require.Nil(t, view.Group.FallbackGroupID)
					require.Nil(t, view.Group.FallbackGroupIDOnInvalidRequest)
					_, err = svc.PinAPIKeyGroup(ctx, key, 2)
					require.Equal(t, "API_KEY_GROUP_CHANGED", infraerrors.Reason(err))
					pinned, err := svc.PinAPIKeyGroup(ctx, key, 1)
					require.NoError(t, err)
					require.Equal(t, int64(1), *pinned.GroupID)
					require.Equal(t, int64(1), pinned.PrimaryOnlyGroupID())
					require.Nil(t, pinned.Group.FallbackGroupID)
					require.Nil(t, pinned.Group.FallbackGroupIDOnInvalidRequest)
					restricted := WithAPIKeyGroupConstraint(ctx, pinned)
					require.False(t, accountAllowedByAPIKeyGroup(restricted, &Account{GroupIDs: []int64{2}}))
					require.True(t, accountAllowedByAPIKeyGroup(restricted, &Account{GroupIDs: []int64{1}}))
					require.Equal(t, []int64{1, 2}, key.ConfiguredGroupIDs())
					require.NotNil(t, key.Group.FallbackGroupID, "cached group metadata is not projected")
					if strategy != "legacy" {
						require.NotNil(t, key.GroupRouting)
					}
					require.Zero(t, policy.reads, "existing authorization cannot be relaxed by a setting change")
				})
			}
		}
	}
}

func TestMultiGroupForkCompatRejectsConflictingOrStaleBillingIdentity(t *testing.T) {
	for _, scenario := range []string{"conflicting_constraints", "key_identity_changed", "context_identity_changed", "disabled_primary"} {
		t.Run(scenario, func(t *testing.T) {
			svc, key, _ := forkCompatGroupFixture(APIKeyRoutingLowestRate)
			ctx := context.Background()
			key.primaryOnlyGroupID = 1
			switch scenario {
			case "conflicting_constraints":
				ctx = WithAPIKeyGroupConstraint(ctx, &APIKey{primaryOnlyGroupID: 2})
			case "key_identity_changed":
				key.GroupID = &key.GroupRouting.Routes[1].GroupID
				key.Group = svc.groupRepo.(multiGroupRepoStub).groups[2]
			case "context_identity_changed":
				key.primaryOnlyGroupID = 0
				ctx = WithAPIKeyGroupConstraint(ctx, &APIKey{primaryOnlyGroupID: 2})
			case "disabled_primary":
				key.GroupRouting.Routes[0].Enabled = false
			}
			_, err := svc.applyGroupPolicy(ctx, key)
			require.ErrorIs(t, err, ErrAPIKeyPrimaryGroupRequired)
			_, err = svc.PinAPIKeyGroup(ctx, key, 1)
			require.ErrorIs(t, err, ErrAPIKeyPrimaryGroupRequired)
			if scenario == "key_identity_changed" {
				require.Equal(t, int64(2), *key.GroupID, "reject instead of silently rebinding billing")
			}
		})
	}
}

func TestMultiGroupForkCompatDisabledPrimaryCannotBeRestoredByConstraint(t *testing.T) {
	for _, strategy := range []string{APIKeyRoutingLowestRate, "legacy"} {
		for _, source := range []string{"key", "context"} {
			for _, enabled := range []bool{false, true} {
				t.Run(strategy+"/"+source+map[bool]string{true: "/enabled", false: "/disabled"}[enabled], func(t *testing.T) {
					svc, key, policy := forkCompatGroupFixture(strategy)
					policy.enabled = enabled
					key.GroupRoutes[0].Enabled = false
					if key.GroupRouting != nil {
						key.GroupRouting.Routes[0].Enabled = false
					}
					ctx := context.Background()
					if source == "key" {
						key.primaryOnlyGroupID = 1
					} else {
						ctx = WithAPIKeyGroupConstraint(ctx, &APIKey{primaryOnlyGroupID: 1})
					}
					_, err := svc.applyGroupPolicy(ctx, key)
					require.ErrorIs(t, err, ErrAPIKeyPrimaryGroupRequired)
					_, err = svc.PinAPIKeyGroup(ctx, key, 1)
					require.ErrorIs(t, err, ErrAPIKeyPrimaryGroupRequired)
					_, err = svc.SelectRequestGroup(ctx, key, nil, "token", nil, nil, false)
					require.ErrorIs(t, err, ErrAPIKeyPrimaryGroupRequired)
					require.Equal(t, int64(1), *key.GroupID)
					require.False(t, key.GroupRoutes[0].Enabled)
					require.NotNil(t, key.Group.FallbackGroupID, "rejection must not mutate the shared group")
					require.Zero(t, policy.reads)
				})
			}
		}
	}
}

func TestMultiGroupForkCompatPlainGroupIDsStillFollowSitePolicy(t *testing.T) {
	svc, key, policy := forkCompatGroupFixture("legacy")
	key.GroupRoutes = nil
	ctx := context.Background()
	view, err := svc.applyGroupPolicy(ctx, key)
	require.NoError(t, err)
	require.Equal(t, []int64{1}, view.ConfiguredGroupIDs())
	require.Equal(t, int64(1), view.PrimaryOnlyGroupID())
	require.Equal(t, []int64{1, 2}, key.GroupIDs)
	_, err = svc.validateGroupSubmission(ctx, key.GroupID, []int64{1, 2})
	require.ErrorIs(t, err, ErrAPIKeyMultiGroupDisabled)
	_, err = svc.PinAPIKeyGroup(ctx, key, 2)
	require.Equal(t, "API_KEY_GROUP_CHANGED", infraerrors.Reason(err))
	pinned, err := svc.PinAPIKeyGroup(ctx, key, 1)
	require.NoError(t, err)
	require.Nil(t, pinned.Group.FallbackGroupID)
	policy.enabled = true
	fresh, err := svc.applyGroupPolicy(ctx, key)
	require.NoError(t, err)
	require.Equal(t, []int64{1, 2}, fresh.ConfiguredGroupIDs())
	stillRestricted, err := svc.applyGroupPolicy(ctx, view)
	require.NoError(t, err)
	require.Equal(t, []int64{1}, stillRestricted.ConfiguredGroupIDs())
	require.Equal(t, int64(1), stillRestricted.PrimaryOnlyGroupID())
}

func TestMultiGroupForkCompatPinReadsPlainGroupPolicyOnce(t *testing.T) {
	svc, key, _ := forkCompatGroupFixture("legacy")
	key.GroupRoutes = nil
	policy := &issue1081ChangingPolicy{}
	svc.SetGroupPolicy(policy)
	pinned, err := svc.PinAPIKeyGroup(context.Background(), key, 2)
	require.NoError(t, err)
	require.Equal(t, int64(2), *pinned.GroupID)
	require.Zero(t, pinned.PrimaryOnlyGroupID())
	require.Equal(t, 1, policy.reads)
	_, err = svc.PinAPIKeyGroup(context.Background(), key, 2)
	require.Equal(t, "API_KEY_GROUP_CHANGED", infraerrors.Reason(err))
	require.Equal(t, 2, policy.reads)
}
