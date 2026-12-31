package routes

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestUploadProbeTargets(t *testing.T) {
	origins := probeOrigins("primary.example", &service.PublicSettings{
		APIBaseURL: "https://primary.example/v1", CustomEndpoints: `[{"endpoint":"https://primary.example/"},{"endpoint":"http://other.example"},{"endpoint":"https://second.example/"}]`,
	})
	require.Equal(t, []string{"https://primary.example", "https://second.example"}, origins)
}
func TestUploadProbeTicketLifecycle(t *testing.T) {
	mr := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	const site = "https://primary.example"
	const dest = "https://ingress.example"
	issue := func(uid int64) []probeTicket {
		list, err := issueUploadTickets(ctx, db, uid, site, []string{dest}, probeSmall)
		require.NoError(t, err)
		return list
	}
	router := gin.New()
	router.POST("/api/v1/upload-probe", receiveProbe(db))
	run := func(token, origin string, size int) *httptest.ResponseRecorder {
		body := make([]byte, size)
		copy(body, token)
		req := httptest.NewRequest("POST", dest+"/api/v1/upload-probe", bytes.NewReader(body))
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	tokens := issue(7)
	require.Len(t, tokens, 1)
	require.Empty(t, issue(7))
	large, err := issueUploadTickets(ctx, db, 7, site, []string{dest}, probeLarge)
	require.NoError(t, err)
	require.Len(t, large, 1)
	require.Equal(t, 200, run(large[0].Token, site, probeLarge).Code)
	used, err := db.Get(ctx, probePrefix+"7:bytes").Int()
	require.NoError(t, err)
	require.Equal(t, probeSmall+probeLarge, used)
	token := tokens[0].Token
	require.Equal(t, 400, run(token, site, 1).Code)
	rec := run(token, site, probeSmall)
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), `"bytes":262144`)
	require.Equal(t, site, rec.Header().Get("Access-Control-Allow-Origin"))
	require.Equal(t, 403, run(token, site, probeSmall).Code)
	require.Equal(t, 403, run(issue(8)[0].Token, "https://other.example", probeSmall).Code)
	expired := issue(9)[0].Token
	mr.FastForward(5 * time.Minute)
	require.Equal(t, 403, run(expired, site, probeSmall).Code)
	require.NoError(t, mr.Set(probePrefix+"10:bytes", "67108864"))
	require.Empty(t, issue(10))
}
