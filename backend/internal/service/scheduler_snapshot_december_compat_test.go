//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestDecemberSnapshotHydrationKeepsPrimaryOnlyConstraintWithoutIsolation(t *testing.T) {
	group := int64(20)
	ctx := WithAPIKeyGroupConstraint(context.Background(), &APIKey{primaryOnlyGroupID: group})
	configs := []*config.Config{nil, &config.Config{RunMode: config.RunModeSimple}, &config.Config{RunMode: config.RunModeStandard}}
	for _, cfg := range configs {
		for _, permitted := range []bool{false, true} {
			membership := int64(10)
			if permitted {
				membership = group
			}
			full := &Account{ID: 1, Status: StatusActive, Schedulable: true, GroupIDs: []int64{membership}, Credentials: map[string]any{"api_key": "full-account"}}
			candidate := &Account{ID: 1, GroupIDs: []int64{group}}
			svc := NewSchedulerSnapshotService(&snapshotHydrationCache{accounts: map[int64]*Account{1: full}}, nil, nil, nil, cfg)
			hydrated, err := svc.hydrateSelectedAccount(ctx, &group, candidate)
			if permitted {
				require.NoError(t, err)
				require.Equal(t, "full-account", hydrated.Credentials["api_key"])
				require.Equal(t, []int64{group}, hydrated.GroupIDs)
			} else {
				require.ErrorIs(t, err, ErrNoAvailableAccounts)
				require.Nil(t, hydrated)
			}
			require.Equal(t, []int64{group}, candidate.GroupIDs, "hydration must not rewrite the selected request identity")
			require.Equal(t, []int64{membership}, full.GroupIDs, "scope checks must not rewrite cached membership")
		}
	}
}

// The local detail reader owns immutable decoded results, like the regional
// reader. Embedding the real store also exercises candidate copy semantics.
type decemberLocalSnapshotDetails struct {
	*LocalSchedulerSnapshotStore
	account *Account
	err     error
}

func (r decemberLocalSnapshotDetails) GetLocalAccounts(ctx context.Context, ids []int64) (map[int64]*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.err != nil {
		return nil, r.err
	}
	out := make(map[int64]*Account)
	for _, id := range ids {
		if r.account != nil && r.account.ID == id {
			copy := r.account.CopySchedulerSnapshot()
			out[id] = &copy
		}
	}
	return out, nil
}

func (r decemberLocalSnapshotDetails) GetLocalGroup(context.Context, int64) (*Group, error) {
	return nil, ErrLocalSchedulerSnapshotUnavailable
}

func TestDecemberSnapshotLocalHydrationCannotFallBackToPrimary(t *testing.T) {
	group := int64(20)
	candidate := &Account{ID: 1, GroupIDs: []int64{group}}
	for _, scenario := range []string{"candidate_only", "detail_miss", "expired", "foreign_membership"} {
		t.Run(scenario, func(t *testing.T) {
			// A usable primary cache must never override the configured local reader.
			primary := &snapshotHydrationCache{accounts: map[int64]*Account{1: {ID: 1, GroupIDs: []int64{group}}}}
			svc := NewSchedulerSnapshotService(primary, nil, nil, nil, nil)
			store := NewLocalSchedulerSnapshotStore(nil)
			switch scenario {
			case "candidate_only":
				svc.SetLocalSnapshotReader(store)
			case "detail_miss":
				svc.SetLocalSnapshotReader(decemberLocalSnapshotDetails{LocalSchedulerSnapshotStore: store})
			case "expired":
				svc.SetLocalSnapshotReader(decemberLocalSnapshotDetails{LocalSchedulerSnapshotStore: store, err: ErrLocalSchedulerSnapshotExpired})
			case "foreign_membership":
				svc.SetLocalSnapshotReader(decemberLocalSnapshotDetails{LocalSchedulerSnapshotStore: store, account: &Account{ID: 1, GroupIDs: []int64{10}}})
			}
			ctx := WithAPIKeyGroupConstraint(context.Background(), &APIKey{primaryOnlyGroupID: group})
			account, err := svc.hydrateSelectedAccount(ctx, &group, candidate)
			require.Error(t, err)
			require.Nil(t, account)
			switch scenario {
			case "candidate_only":
				require.ErrorIs(t, err, ErrLocalSchedulerSnapshotUnavailable)
			case "expired":
				require.ErrorIs(t, err, ErrLocalSchedulerSnapshotExpired)
			case "foreign_membership":
				require.ErrorIs(t, err, ErrNoAvailableAccounts)
			case "detail_miss":
				require.ErrorContains(t, err, "not found during hydration")
			}
		})
	}
}

func TestDecemberSnapshotLocalProjectionAndHydrationCopiesRemainIndependent(t *testing.T) {
	group := int64(20)
	ctx := WithAPIKeyGroupConstraint(context.Background(), &APIKey{primaryOnlyGroupID: group})
	store := NewLocalSchedulerSnapshotStore(nil)
	candidate := &Account{ID: 1, Status: StatusActive, Schedulable: true, GroupIDs: []int64{group}, Credentials: map[string]any{"model_mapping": map[string]any{"client": "upstream"}}}
	foreign := &Account{ID: 2, Status: StatusActive, Schedulable: true, GroupIDs: []int64{10}}
	bucket := SchedulerBucket{Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	require.NoError(t, store.Publish(bucket, 1, time.Now().Add(time.Minute), []*Account{candidate, foreign}))
	full := candidate.CopySchedulerSnapshot()
	full.Credentials["api_key"] = "local-full"
	svc := NewSchedulerSnapshotService(nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple})
	svc.SetLocalSnapshotReader(decemberLocalSnapshotDetails{LocalSchedulerSnapshotStore: store, account: &full})
	accounts, _, err := svc.ListSchedulableAccounts(ctx, &group, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(1), accounts[0].ID)
	accounts[0].GroupIDs[0] = 99
	accounts[0].Credentials["model_mapping"].(map[string]any)["client"] = "poisoned"
	again, _, err := svc.ListSchedulableAccounts(ctx, &group, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Len(t, again, 1)
	require.Equal(t, []int64{group}, again[0].GroupIDs)
	require.Equal(t, "upstream", again[0].GetMappedModel("client"))
	hydrated, err := svc.hydrateSelectedAccount(ctx, &group, &again[0])
	require.NoError(t, err)
	require.Equal(t, "local-full", hydrated.Credentials["api_key"])
	hydrated.GroupIDs[0] = 99
	hydrated.Credentials["api_key"] = "poisoned"
	fresh, err := svc.hydrateSelectedAccount(ctx, &group, candidate)
	require.NoError(t, err)
	require.Equal(t, []int64{group}, fresh.GroupIDs)
	require.Equal(t, "local-full", fresh.Credentials["api_key"])
	require.Equal(t, []int64{group}, candidate.GroupIDs)
	require.Equal(t, "upstream", candidate.GetMappedModel("client"))

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = svc.hydrateSelectedAccount(cancelled, &group, candidate)
	require.ErrorIs(t, err, context.Canceled)
}
