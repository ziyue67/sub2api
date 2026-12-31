package routes

import (
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestUploadProbeMonth(t *testing.T) {
	before := time.Date(2026, 12, 31, 15, 59, 59, 0, time.UTC)
	key, ttl := probeMonth(7, before)
	require.Equal(t, probePrefix+"7:month:202612", key)
	require.Equal(t, time.Minute+time.Second, ttl)
	next, _ := probeMonth(7, before.Add(time.Second))
	require.Equal(t, probePrefix+"7:month:202701", next)
	other, _ := probeMonth(8, before)
	require.NotEqual(t, key, other)
}

func TestUploadProbeTargets(t *testing.T) {
	ep := service.CustomEndpoint{Endpoint: "https://First.example:443/v1", UploadProbe: true}
	other := service.CustomEndpoint{Name: "Second", Endpoint: "https://second.example", UploadProbe: true}
	targets, err := service.UploadTargets([]service.CustomEndpoint{
		{Endpoint: "https://hidden.example", Hidden: true, UploadProbe: true},
		{Endpoint: "https://off.example"}, other, ep,
	}, "")
	require.NoError(t, err)
	require.Equal(t, []service.UploadTarget{
		{Name: "Second", Origin: "https://second.example", Receiver: "https://second.example", Endpoint: other.Endpoint},
		{Origin: "https://first.example", Receiver: "https://first.example", Endpoint: ep.Endpoint},
	}, targets)
	for _, bad := range []string{"https://first.example", "http://other.example", "https://user@other.example", "https://other.example?a=b"} {
		_, err = service.UploadTargets([]service.CustomEndpoint{ep, {Endpoint: bad, UploadProbe: true}}, "")
		require.Error(t, err)
	}
	entries := []service.CustomEndpoint{ep, other}
	for i := 3; i <= service.MaxUploadProbeEndpoints; i++ {
		entries = append(entries, service.CustomEndpoint{Endpoint: fmt.Sprintf("https://%d.example", i), UploadProbe: true})
	}
	targets, err = service.UploadTargets(entries, "")
	require.NoError(t, err)
	require.Len(t, targets, service.MaxUploadProbeEndpoints)
	entries = append(entries, service.CustomEndpoint{Endpoint: "https://9.example", UploadProbe: true})
	_, err = service.UploadTargets(entries, "")
	require.Error(t, err)
	targets, err = service.UploadTargets([]service.CustomEndpoint{{Endpoint: "https://off.example"}}, "")
	require.NoError(t, err)
	require.Empty(t, targets)
}
func TestUploadProbeTicketLifecycle(t *testing.T) {
	mr := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	const site = "https://primary.example"
	const dest = "https://ingress.example"
	issue := func(uid int64) []probeTicket {
		list, err := issueUploadTickets(ctx, db, uid, site, []service.UploadTarget{{Origin: dest, Receiver: dest, Endpoint: dest + "/v1", Name: "Main"}}, probeSmall)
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
	require.Equal(t, dest+"/v1", tokens[0].Endpoint)
	require.Equal(t, "Main", tokens[0].Name)
	require.Empty(t, issue(7))
	large, err := issueUploadTickets(ctx, db, 7, site, []service.UploadTarget{{Origin: dest, Receiver: dest}}, probeLarge)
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
	cdn := service.CustomEndpoint{Name: "CDN", Endpoint: "https://cdn.example/v1", UploadProbe: true, ProbeViaDefault: true}
	_, err = service.UploadTargets([]service.CustomEndpoint{cdn}, "")
	require.Error(t, err)
	targets, err := service.UploadTargets([]service.CustomEndpoint{cdn}, dest+"/v1")
	require.NoError(t, err)
	cdnTickets, err := issueUploadTickets(ctx, db, 11, site, targets, probeSmall)
	require.NoError(t, err)
	require.Equal(t, "https://cdn.example", cdnTickets[0].Origin)
	require.Equal(t, 200, run(cdnTickets[0].Token, site, probeSmall).Code)
	require.Equal(t, 403, run(cdnTickets[0].Token, site, probeSmall).Code)
	cdn.ProbeViaDefault = false
	targets, err = service.UploadTargets([]service.CustomEndpoint{cdn}, dest)
	require.NoError(t, err)
	direct, err := issueUploadTickets(ctx, db, 12, site, targets, probeSmall)
	require.NoError(t, err)
	rejected := run(direct[0].Token, site, probeSmall)
	require.Equal(t, 403, rejected.Code)
	require.Contains(t, rejected.Body.String(), "probe_route_mismatch")
	require.Equal(t, site, rejected.Header().Get("Access-Control-Allow-Origin"))
}
