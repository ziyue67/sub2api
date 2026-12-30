package service

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
	"time"
)

type groupWarmupTestRepo struct {
	SettingRepository
	data map[string]string
}

func (r *groupWarmupTestRepo) GetValue(_ context.Context, k string) (string, error) {
	if v, ok := r.data[k]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}
func (r *groupWarmupTestRepo) Set(_ context.Context, k, v string) error {
	r.data[k] = v
	return nil
}
func TestGroupStreamWarmupHotUpdate(t *testing.T) {
	ctx := context.Background()
	repo := &groupWarmupTestRepo{data: map[string]string{}}
	settings := &SettingService{settingRepo: repo}
	s := &OpenAIGatewayService{cfg: &config.Config{}, settingService: settings}
	s.cfg.Gateway.StreamWarmupGroups = "7"
	s.cfg.Gateway.ResponsesWarmupMS = 800
	check := func(group, account int64, chat bool, ms int) {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		if chat {
			defer WrapChatTiming(c, time.Now())()
		} else {
			defer WrapResponsesTiming(c, true, time.Now())()
		}
		s.ConfigureStreamWarmup(c, &group, account, "test")
		require.Equal(t, time.Duration(ms)*time.Millisecond, timingWriter(c).timing.delay)
	}
	check(7, 3, false, 800)
	check(8, 3, false, 0)
	update := func(id int64, p GroupStreamWarmup) {
		_, err := settings.groupWarmup(ctx, id, &p)
		require.NoError(t, err)
	}
	update(8, GroupStreamWarmup{Mode: "on", ResponsesMS: 500, ChatMS: 750, AccountIDs: []int64{3}})
	check(8, 3, false, 500)
	check(8, 3, true, 750)
	check(8, 4, true, 0)
	check(7, 3, false, 800)
	update(7, GroupStreamWarmup{Mode: "off"})
	check(7, 3, false, 0)
	s.settingService = &SettingService{settingRepo: repo}
	check(7, 3, false, 0)
	check(8, 3, false, 500)
}
func TestGroupStreamWarmupInvalidCache(t *testing.T) {
	settings := &SettingService{settingRepo: &groupWarmupTestRepo{}}
	settings.streamWarmupGroups.Store(int64(7), "invalid")
	_, err := settings.groupWarmup(context.Background(), 7, nil)
	require.Error(t, err)
}

func TestGroupStreamWarmupValidation(t *testing.T) {
	for _, p := range []GroupStreamWarmup{{Mode: "unknown"}, {Mode: "on"}, {Mode: "on", ChatMS: 349}, {Mode: "on", ResponsesMS: 30001}, {Mode: "on", ChatMS: 500, AccountIDs: []int64{2, 2}}} {
		require.False(t, p.Valid())
	}
	require.True(t, GroupStreamWarmup{Mode: "on", ChatMS: 350}.Valid())
	require.True(t, GroupStreamWarmup{Mode: "on", ResponsesMS: 30000}.Valid())
}
