package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type warmupAdminStub struct {
	service.AdminService
	policies map[int64]service.GroupStreamWarmup
}

func (s *warmupAdminStub) GetGroup(_ context.Context, id int64) (*service.Group, error) {
	return &service.Group{ID: id, Platform: map[int64]string{7: "openai", 8: "composite", 9: "anthropic"}[id]}, nil
}

func (s *warmupAdminStub) GroupStreamWarmup(_ context.Context, id int64, p *service.GroupStreamWarmup) (service.GroupStreamWarmup, error) {
	if p != nil {
		s.policies[id] = *p
	}
	return s.policies[id], nil
}

func TestGroupStreamWarmupEndpoint(t *testing.T) {
	s := &warmupAdminStub{policies: map[int64]service.GroupStreamWarmup{8: {Mode: "inherit"}}}
	h := NewGroupHandler(s, nil, nil)
	r := gin.New()
	r.GET("/groups/:id/stream-warmup", h.StreamWarmup)
	r.PUT("/groups/:id/stream-warmup", h.StreamWarmup)
	request := func(method, id, body string, status int) service.GroupStreamWarmup {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/groups/"+id+"/stream-warmup", strings.NewReader(body))
		r.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		var resp struct{ Data service.GroupStreamWarmup }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		return resp.Data
	}
	body := `{"mode":"on","responses_ms":500,"chat_ms":0,"account_ids":[29724]}`
	saved := request("PUT", "7", body, 200)
	require.Equal(t, service.GroupStreamWarmup{Mode: "on", ResponsesMS: 500, AccountIDs: []int64{29724}}, saved)
	request("PUT", "7", `{"mode":"on","responses_ms":120}`, 400)
	require.Equal(t, saved, request("GET", "7", "", 200))
	require.Equal(t, "inherit", request("GET", "8", "", 200).Mode)
	request("PUT", "9", body, 400)
	request("PUT", "0", body, 400)
	require.Len(t, s.policies, 2)
}
