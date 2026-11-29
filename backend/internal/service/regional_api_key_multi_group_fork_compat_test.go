//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/regional"
	"github.com/stretchr/testify/require"
)

func regionalForkCompatRecord(strategy string) RegionalAuthRecord {
	record := authTestRecord()
	key := record.APIKey
	key.GroupIDs = []int64{3, 99}
	key.QuotaUsed = 12.34
	key.RateLimit5h, key.RateLimit1d, key.RateLimit7d = 8, 16, 32
	key.Usage5h, key.Usage1d, key.Usage7d = 4, 6, 7
	key.ModelMapping = map[string]string{"client-model": "upstream-model"}
	fallback := int64(99)
	key.Group.FallbackGroupID = &fallback
	key.Group.FallbackGroupIDOnInvalidRequest = &fallback
	if strategy != "plain" {
		key.GroupRoutes = []domain.APIKeyGroupRoute{
			{GroupID: 3, Priority: 1, Weight: 1, Enabled: true, CooldownSeconds: 60},
			{GroupID: 99, Priority: 2, Weight: 3, Enabled: true, CooldownSeconds: 60},
		}
		if strategy != "legacy" {
			key.GroupRouting = &domain.APIKeyGroupRouting{Strategy: strategy, Failover: true, Routes: append([]domain.APIKeyGroupRoute(nil), key.GroupRoutes...)}
		}
	}
	return record
}

func regionalForkCompatFixture(t *testing.T) (*APIKeyService, func(uint64, []RegionalAuthRecord, *bool)) {
	t.Helper()
	ctx := context.Background()
	lookup := bytes.Repeat([]byte{1}, 32)
	codec, err := regional.NewCodec(map[string][]byte{"test": bytes.Repeat([]byte{2}, 32)})
	require.NoError(t, err)
	replica, err := regional.OpenReplica(filepath.Join(t.TempDir(), "auth"), regional.Config{RegionID: "us", MaxSnapshotAgeSeconds: 60}, regional.SnapshotAuth, codec, RegionalAuthValidator([]int64{2}), true)
	require.NoError(t, err)
	reader, err := NewRegionalAuthReader(replica, lookup)
	require.NoError(t, err)
	// Nil repositories and an erroring primary policy prove local auth uses only
	// the signed document, for ordinary, uncached and regional ingress reads.
	svc := &APIKeyService{localAuth: reader, groupPolicy: &issue1081Policy{err: ErrAPIKeyGroupPolicyUnavailable}}
	publish := func(revision uint64, records []RegionalAuthRecord, enabled *bool) {
		t.Helper()
		payload, err := ExportRegionalAuth(ctx, regionalAuthSourceStub{records: records}, []int64{2}, lookup)
		require.NoError(t, err)
		var doc RegionalAuthDocument
		require.NoError(t, json.Unmarshal(payload, &doc))
		doc.APIKeyMultiGroupEnabled = enabled
		payload, err = json.Marshal(doc)
		require.NoError(t, err)
		for _, field := range []string{`"usage_5h"`, `"usage_1d"`, `"usage_7d"`} {
			require.NotContains(t, string(payload), field, "live rate-limit usage must not be frozen into signed auth")
		}
		now := time.Now()
		require.NoError(t, replica.Publish(ctx, "test", revision, now, now.Add(time.Minute), payload))
	}
	return svc, publish
}

func TestRegionalMultiGroupForkCompatValidRoutesUseSignedPolicyAndKeepIdentity(t *testing.T) {
	closed, open := false, true
	for _, strategy := range []string{APIKeyRoutingLowestRate, APIKeyRoutingPriority, "legacy"} {
		for _, state := range []struct {
			name    string
			enabled *bool
		}{{"closed", &closed}, {"open", &open}, {"legacy_document", nil}} {
			t.Run(strategy+"/"+state.name, func(t *testing.T) {
				svc, publish := regionalForkCompatFixture(t)
				record := regionalForkCompatRecord(strategy)
				publish(1, []RegionalAuthRecord{record}, state.enabled)
				ctx := context.Background()
				for _, lookup := range []func(context.Context, string) (*APIKey, error){svc.GetByKey, svc.GetByKeyUncached, svc.GetRegionalByKey} {
					key, err := lookup(ctx, record.APIKey.Key)
					require.NoError(t, err)
					require.Equal(t, []int64{3, 99}, key.ConfiguredGroupIDs())
					require.Equal(t, int64(3), *key.GroupID)
					require.Equal(t, int64(3), key.Group.ID)
					require.Equal(t, 12.34, key.QuotaUsed)
					require.Equal(t, float64(8), key.RateLimit5h)
					require.Equal(t, float64(16), key.RateLimit1d)
					require.Equal(t, float64(32), key.RateLimit7d)
					// Auth snapshots carry limits; live usage is read at check time.
					require.Zero(t, key.Usage5h)
					require.Zero(t, key.Usage1d)
					require.Zero(t, key.Usage7d)
					require.Zero(t, key.PrimaryOnlyGroupID())
					require.Equal(t, record.APIKey.GroupRouting, key.GroupRouting)
					require.Equal(t, record.APIKey.GroupRoutes, key.GroupRoutes)
					require.Equal(t, []string{"forbidden-model"}, key.User.UserGroupDeniedModels)
					require.Equal(t, record.APIKey.Group.FallbackGroupID, key.Group.FallbackGroupID)
					key.GroupRoutes[0].Enabled = false
					if key.GroupRouting != nil {
						key.GroupRouting.Routes[0].Enabled = false
					}
					key.User.AllowedGroups = nil
					key.Group.Status = StatusDisabled
					key.ModelMapping["client-model"] = "changed"
				}
				fresh, err := svc.GetRegionalByKey(ctx, record.APIKey.Key)
				require.NoError(t, err)
				require.True(t, fresh.GroupRoutes[0].Enabled)
				require.Equal(t, "upstream-model", fresh.ModelMapping["client-model"])
				require.Equal(t, []int64{3}, fresh.User.AllowedGroups)
				require.True(t, record.APIKey.GroupRoutes[0].Enabled)
				require.Equal(t, int64(3), *record.APIKey.GroupID)
			})
		}
	}
}

func TestRegionalMultiGroupForkCompatPlainBindingsFollowDocumentAndStayConstrained(t *testing.T) {
	svc, publish := regionalForkCompatFixture(t)
	record := regionalForkCompatRecord("plain")
	closed, open := false, true
	ctx := context.Background()
	publish(1, []RegionalAuthRecord{record}, &closed)
	restricted, err := svc.GetByKey(ctx, record.APIKey.Key)
	require.NoError(t, err)
	require.Equal(t, []int64{3}, restricted.ConfiguredGroupIDs())
	require.Equal(t, int64(3), restricted.PrimaryOnlyGroupID())
	require.Nil(t, restricted.Group.FallbackGroupID)
	require.Nil(t, restricted.Group.FallbackGroupIDOnInvalidRequest)
	requestContext := WithAPIKeyGroupConstraint(ctx, restricted)
	for i, enabled := range []*bool{&open, nil} {
		publish(uint64(i+2), []RegionalAuthRecord{record}, enabled)
		fresh, err := svc.GetByKeyUncached(ctx, record.APIKey.Key)
		require.NoError(t, err)
		require.Equal(t, []int64{3, 99}, fresh.ConfiguredGroupIDs())
		require.Zero(t, fresh.PrimaryOnlyGroupID())
		stillRestricted, err := svc.GetRegionalByKey(requestContext, record.APIKey.Key)
		require.NoError(t, err)
		require.Equal(t, []int64{3}, stillRestricted.ConfiguredGroupIDs())
		require.Equal(t, int64(3), stillRestricted.PrimaryOnlyGroupID())
		require.Nil(t, stillRestricted.Group.FallbackGroupID)
	}
	require.Equal(t, []int64{3, 99}, record.APIKey.GroupIDs)
	require.NotNil(t, record.APIKey.Group.FallbackGroupID)
	publish(4, nil, &open)
	_, err = svc.GetRegionalByKey(requestContext, record.APIKey.Key)
	require.ErrorIs(t, err, ErrAPIKeyNotFound, "a request constraint cannot resurrect a removed credential")
}

func TestRegionalMultiGroupForkCompatContextConstraintPrecedesRoutingAndSetting(t *testing.T) {
	closed, open := false, true
	for _, strategy := range []string{APIKeyRoutingLowestRate, "legacy"} {
		for _, enabled := range []*bool{&closed, &open, nil} {
			svc, publish := regionalForkCompatFixture(t)
			record := regionalForkCompatRecord(strategy)
			publish(1, []RegionalAuthRecord{record}, enabled)
			ctx := WithAPIKeyGroupConstraint(context.Background(), &APIKey{primaryOnlyGroupID: 3})
			key, err := svc.GetRegionalByKey(ctx, record.APIKey.Key)
			require.NoError(t, err)
			require.Equal(t, []int64{3}, key.ConfiguredGroupIDs())
			require.Equal(t, int64(3), key.PrimaryOnlyGroupID())
			require.Equal(t, int64(3), *key.GroupID)
			require.Equal(t, 12.34, key.QuotaUsed)
			require.Nil(t, key.GroupRouting)
			require.Empty(t, key.GroupRoutes)
			require.Nil(t, key.Group.FallbackGroupID)
			require.Nil(t, key.Group.FallbackGroupIDOnInvalidRequest)
			require.False(t, accountAllowedByAPIKeyGroup(ctx, &Account{GroupIDs: []int64{99}}))
			mismatch := WithAPIKeyGroupConstraint(context.Background(), &APIKey{primaryOnlyGroupID: 99})
			_, err = svc.GetRegionalByKey(mismatch, record.APIKey.Key)
			require.ErrorIs(t, err, ErrAPIKeyNotFound, "reject instead of changing the current billing identity")
			fresh, err := svc.GetRegionalByKey(context.Background(), record.APIKey.Key)
			require.NoError(t, err)
			require.Equal(t, []int64{3, 99}, fresh.ConfiguredGroupIDs())
		}
	}
}

func TestRegionalMultiGroupForkCompatRejectsMalformedRoutingWithEitherPolicy(t *testing.T) {
	closed, open := false, true
	for _, tc := range []struct {
		name   string
		mutate func(*APIKey)
	}{
		{"empty_pointer", func(k *APIKey) { k.GroupRouting = &domain.APIKeyGroupRouting{} }},
		{"empty_routes", func(k *APIKey) { k.GroupRouting.Routes = nil }},
		{"bad_strategy", func(k *APIKey) { k.GroupRouting.Strategy = "unknown" }},
		{"duplicate_group", func(k *APIKey) { k.GroupRouting.Routes[1].GroupID = 3 }},
		{"invalid_weight", func(k *APIKey) { k.GroupRouting.Routes[0].Weight = 0 }},
		{"legacy_invalid_route", func(k *APIKey) {
			k.GroupRouting = nil
			k.GroupRoutes[0].CooldownSeconds = -1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, enabled := range []*bool{&closed, &open, nil} {
				svc, publish := regionalForkCompatFixture(t)
				record := regionalForkCompatRecord(APIKeyRoutingLowestRate)
				tc.mutate(record.APIKey)
				publish(1, []RegionalAuthRecord{record}, enabled)
				_, err := svc.GetRegionalByKey(context.Background(), record.APIKey.Key)
				require.ErrorIs(t, err, ErrAPIKeyNotFound)
			}
		})
	}
}

func TestRegionalMultiGroupForkCompatCannotReviveDisabledOrUnauthorizedBillingGroup(t *testing.T) {
	closed, open := false, true
	for _, strategy := range []string{APIKeyRoutingLowestRate, "legacy"} {
		for _, scenario := range []string{"disabled_route", "unbound_current_group", "revoked_membership", "inactive_group", "missing_group", "missing_subscription"} {
			t.Run(strategy+"/"+scenario, func(t *testing.T) {
				for _, enabled := range []*bool{&closed, &open, nil} {
					svc, publish := regionalForkCompatFixture(t)
					record := regionalForkCompatRecord(strategy)
					switch scenario {
					case "disabled_route":
						record.APIKey.GroupRoutes[0].Enabled = false
						if record.APIKey.GroupRouting != nil {
							record.APIKey.GroupRouting.Routes[0].Enabled = false
						}
					case "unbound_current_group":
						record.APIKey.GroupIDs = []int64{99}
						record.APIKey.GroupRoutes = record.APIKey.GroupRoutes[1:]
						if record.APIKey.GroupRouting != nil {
							record.APIKey.GroupRouting.Routes = record.APIKey.GroupRouting.Routes[1:]
						}
					case "revoked_membership":
						record.APIKey.User.AllowedGroups = nil
					case "inactive_group":
						record.APIKey.Group.Status = StatusDisabled
					case "missing_group":
						record.APIKey.Group = nil
					case "missing_subscription":
						record.APIKey.Group.SubscriptionType = SubscriptionTypeSubscription
					}
					publish(1, []RegionalAuthRecord{record}, enabled)
					for _, ctx := range []context.Context{
						context.Background(),
						WithAPIKeyGroupConstraint(context.Background(), &APIKey{primaryOnlyGroupID: 3}),
					} {
						_, err := svc.GetRegionalByKey(ctx, record.APIKey.Key)
						require.ErrorIs(t, err, ErrAPIKeyNotFound)
					}
					require.Equal(t, int64(3), *record.APIKey.GroupID, "denial must not pick an alternative billing group")
				}
			})
		}
	}
}
