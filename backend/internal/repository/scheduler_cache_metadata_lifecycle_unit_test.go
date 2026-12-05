//go:build unit

package repository

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// Inject precisely after planning and before the metadata maintenance/write batch.
type metadataLifecycleHook struct {
	once    sync.Once
	command string
	action  func() error
}

func (h *metadataLifecycleHook) DialHook(next redis.DialHook) redis.DialHook          { return next }
func (h *metadataLifecycleHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook { return next }
func (h *metadataLifecycleHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, cmd := range cmds {
			if cmd.Name() == h.command {
				var err error
				h.once.Do(func() { err = h.action() })
				if err != nil {
					return err
				}
				break
			}
		}
		return next(ctx, cmds)
	}
}

func TestSchedulerMetadataLifecycleClearsTTLWithoutPayloadRewrite(t *testing.T) {
	for _, mode := range []string{"all unchanged", "mixed", "full only"} {
		for _, chunkSize := range []int{1, 8} {
			t.Run(mode+"/chunk="+string(rune('0'+chunkSize)), func(t *testing.T) {
				ctx := context.Background()
				cache, _, recorder := newSchedulerCacheMemoUnit(t, chunkSize)
				steady := memoTestAccount(9801, "steady")
				other := memoTestAccountOn(service.PlatformGemini, 9802, "other")
				accounts := []service.Account{other, steady} // trailing unchanged chunk must also be maintained
				_, err := cache.writeAccountIDs(ctx, accounts)
				require.NoError(t, err)
				metaKey := schedulerAccountMetaKey("9801")
				beforeMeta, err := cache.rdb.Get(ctx, metaKey).Result()
				require.NoError(t, err)
				beforeFull, err := cache.rdb.Get(ctx, schedulerAccountKey("9801")).Result()
				require.NoError(t, err)
				platformBefore := memoRevision(t, cache, memoAnthropicRevisionKey)
				globalBefore := memoRevision(t, cache, schedulerAccountMetaRevisionKey)
				require.NoError(t, cache.rdb.Expire(ctx, metaKey, time.Minute).Err())
				require.NoError(t, cache.rdb.Expire(ctx, schedulerAccountKey("9801"), time.Minute).Err())
				require.NoError(t, cache.rdb.Set(ctx, schedulerLastUsedKey("9801"), "123456", 0).Err())
				switch mode {
				case "mixed":
					accounts[0].Name = "changed"
				case "full only":
					accounts[1].Credentials = map[string]any{"model_mapping": map[string]any{"claude-sonnet": "sonnet-steady"}, "access_token": "rotated-secret"}
				}
				full, meta, err := marshalSchedulerCacheAccount(accounts[1])
				require.NoError(t, err)
				require.Equal(t, beforeMeta, string(meta), "fixture must leave slim metadata unchanged")
				if mode == "full only" {
					require.NotEqual(t, beforeFull, string(full))
				}
				recorder.reset()
				ids, err := cache.writeAccountIDs(ctx, accounts)
				require.NoError(t, err)
				require.Equal(t, []int64{9802, 9801}, ids)
				commands := recorder.recorded()
				require.Contains(t, commands, "persist "+metaKey)
				require.Contains(t, commands, "exists "+metaKey)
				require.NotContains(t, commands, "set "+metaKey)
				require.NotContains(t, commands, "getset "+metaKey)
				if mode != "full only" {
					require.NotContains(t, commands, "set "+schedulerAccountKey("9801"))
				}
				if mode == "all unchanged" {
					for _, command := range commands {
						require.False(t, strings.HasPrefix(command, "set ") || strings.HasPrefix(command, "getset "), command)
					}
				}
				ttl, err := cache.rdb.TTL(ctx, metaKey).Result()
				require.NoError(t, err)
				require.Equal(t, time.Duration(-1), ttl)
				fullTTL, err := cache.rdb.TTL(ctx, schedulerAccountKey("9801")).Result()
				require.NoError(t, err)
				require.Equal(t, time.Duration(-1), fullTTL)
				gotFull, err := cache.rdb.Get(ctx, schedulerAccountKey("9801")).Result()
				require.NoError(t, err)
				require.Equal(t, string(full), gotFull)
				gotMeta, err := cache.rdb.Get(ctx, metaKey).Result()
				require.NoError(t, err)
				require.Equal(t, beforeMeta, gotMeta)
				require.Equal(t, globalBefore, memoRevision(t, cache, schedulerAccountMetaRevisionKey))
				if mode != "full only" {
					require.Equal(t, platformBefore, memoRevision(t, cache, memoAnthropicRevisionKey))
				}
				lastUsed, err := cache.rdb.Get(ctx, schedulerLastUsedKey("9801")).Result()
				require.NoError(t, err)
				require.Equal(t, "123456", lastUsed)
			})
		}
	}
}

func TestSchedulerMetadataLifecycleDisappearanceFailsClosed(t *testing.T) {
	for _, key := range []string{schedulerAccountKey("9811"), schedulerAccountMetaKey("9811")} {
		t.Run(key, func(t *testing.T) {
			ctx := context.Background()
			cache, mr, _ := newSchedulerCacheMemoUnit(t, 1)
			account := memoTestAccount(9811, "steady")
			bucket := memoTestBucket(9811)
			memoPublish(t, cache, bucket, account)
			activeBefore, err := cache.rdb.Get(ctx, schedulerBucketKey(schedulerActivePrefix, bucket)).Result()
			require.NoError(t, err)
			globalBefore := memoRevision(t, cache, schedulerAccountMetaRevisionKey)
			cache.rdb.AddHook(&metadataLifecycleHook{command: "persist", action: func() error { mr.Del(key); return nil }})
			token, err := cache.CaptureBucketWriteToken(ctx, bucket)
			require.NoError(t, err)
			err = cache.SetSnapshot(ctx, bucket, token, []service.Account{account})
			require.ErrorContains(t, err, "payload disappeared")
			activeAfter, err := cache.rdb.Get(ctx, schedulerBucketKey(schedulerActivePrefix, bucket)).Result()
			require.NoError(t, err)
			require.Equal(t, activeBefore, activeAfter, "failed maintenance must not activate a snapshot")
			require.False(t, mr.Exists(key), "must not resurrect deleted payload from stale planning data")
			require.Eventually(t, func() bool { return memoRevisionValue(cache, schedulerAccountMetaRevisionKey) != globalBefore }, 2*time.Second, 5*time.Millisecond)
		})
	}
}

func TestSchedulerMetadataLifecycleMaintenanceErrorInvalidates(t *testing.T) {
	ctx := context.Background()
	cache, _, recorder := newSchedulerCacheMemoUnit(t, 1)
	account := memoTestAccount(9821, "steady")
	_, err := cache.writeAccountIDs(ctx, []service.Account{account})
	require.NoError(t, err)
	globalBefore := memoRevision(t, cache, schedulerAccountMetaRevisionKey)
	recorder.reset()
	recorder.setFailPipelineAt(1)
	ids, err := cache.writeAccountIDs(ctx, []service.Account{account})
	require.Error(t, err)
	require.Nil(t, ids)
	recorder.setFailPipelineAt(0)
	require.Eventually(t, func() bool { return memoRevisionValue(cache, schedulerAccountMetaRevisionKey) != globalBefore }, 2*time.Second, 5*time.Millisecond)
}

func TestSchedulerMetadataLifecycleChangedMetadataPreservesWrongType(t *testing.T) {
	ctx := context.Background()
	cache, _, _ := newSchedulerCacheMemoUnit(t, 1)
	account := memoTestAccount(9831, "before")
	_, err := cache.writeAccountIDs(ctx, []service.Account{account})
	require.NoError(t, err)
	other := redis.NewClient(cache.rdb.Options())
	t.Cleanup(func() { _ = other.Close() })
	key := schedulerAccountMetaKey("9831")
	cache.rdb.AddHook(&metadataLifecycleHook{command: "getset", action: func() error {
		if err := other.Del(ctx, key).Err(); err != nil {
			return err
		}
		return other.LPush(ctx, key, "wrongtype").Err()
	}})
	account.Name = "after"
	ids, err := cache.writeAccountIDs(ctx, []service.Account{account})
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "WRONGTYPE"), err)
	require.False(t, errors.Is(err, redis.Nil))
	require.Nil(t, ids)
	require.Eventually(t, func() bool { return memoRevisionValue(cache, schedulerAccountMetaRevisionKey) != "" }, 2*time.Second, 5*time.Millisecond)
}
