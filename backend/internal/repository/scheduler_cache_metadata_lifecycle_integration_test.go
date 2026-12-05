//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSchedulerMetadataLifecycleUnchangedTTLIntegration(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewSchedulerCache(rdb).(*schedulerCache)
	account := service.Account{ID: 9891, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Name: "persistent", Status: service.StatusActive, Schedulable: true}
	_, err := cache.writeAccountIDs(ctx, []service.Account{account})
	require.NoError(t, err)
	keys := []string{schedulerAccountKey("9891"), schedulerAccountMetaKey("9891")}
	before := make([]string, len(keys))
	for i, key := range keys {
		before[i], err = rdb.Get(ctx, key).Result()
		require.NoError(t, err)
		require.NoError(t, rdb.Expire(ctx, key, time.Minute).Err())
	}
	revisionKey := schedulerAccountMetaRevisionKeyForPlatform(service.PlatformOpenAI)
	revisionBefore, err := rdb.Get(ctx, revisionKey).Result()
	require.NoError(t, err)
	globalBefore, err := rdb.Exists(ctx, schedulerAccountMetaRevisionKey).Result()
	require.NoError(t, err)
	ids, err := cache.writeAccountIDs(ctx, []service.Account{account})
	require.NoError(t, err)
	require.Equal(t, []int64{9891}, ids)
	for i, key := range keys {
		ttl, err := rdb.TTL(ctx, key).Result()
		require.NoError(t, err)
		require.Equal(t, time.Duration(-1), ttl, key)
		payload, err := rdb.Get(ctx, key).Result()
		require.NoError(t, err)
		require.Equal(t, before[i], payload, key)
	}
	revisionAfter, err := rdb.Get(ctx, revisionKey).Result()
	require.NoError(t, err)
	require.Equal(t, revisionBefore, revisionAfter, "TTL-only maintenance must not invalidate metadata snapshots")
	globalAfter, err := rdb.Exists(ctx, schedulerAccountMetaRevisionKey).Result()
	require.NoError(t, err)
	require.Equal(t, globalBefore, globalAfter)
}
