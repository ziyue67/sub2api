//go:build unit

package repository

import (
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRegistrationMailBudget(t *testing.T) {
	r := miniredis.RunT(t)
	now := time.Now()
	r.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: r.Addr()})
	defer client.Close()
	c := &emailCache{rdb: client}
	ctx := context.Background()
	var wg sync.WaitGroup
	var sent atomic.Int32
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := c.ReserveRegistrationMail(ctx, "One@example.com", true)
			if err != nil {
				t.Error(err)
			}
			if ok {
				sent.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), sent.Load())
	for i := 1; i <= 3; i++ {
		r.SetTime(now.Add(time.Duration(i) * time.Minute))
		ok, err := c.ReserveRegistrationMail(ctx, "one@example.com", true)
		require.NoError(t, err)
		require.Equal(t, i < 3, ok)
	}
	r.FastForward(24 * time.Hour)
	ok, err := c.ReserveRegistrationMail(ctx, "one@example.com", true)
	require.NoError(t, err)
	require.True(t, ok)
}
