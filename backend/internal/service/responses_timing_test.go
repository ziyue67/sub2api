package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestResponsesWarmupRetryAndFrames(t *testing.T) {
	c, rec, w, signal := newHeaderWaitTest(t, nil)
	defer WrapResponsesTiming(c, true, time.Now())()
	group := int64(42)
	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{StreamKeepaliveInterval: 10, ResponsesWarmupMS: 350, StreamWarmupGroups: "42", StreamWarmupAccounts: "7", StreamWarmupModels: "test"}}}
	svc.ConfigureStreamWarmup(c, &group, 8, "test")
	require.Zero(t, w.timing.delay)
	svc.ConfigureStreamWarmup(c, &group, 7, "test")
	require.Equal(t, 350*time.Millisecond, w.timing.delay)
	up := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		select {
		case <-signal:
			out.WriteHeader(429)
		case <-time.After(3 * time.Second):
			out.WriteHeader(504)
		}
	}))
	defer up.Close()
	req, err := http.NewRequest("POST", up.URL, nil)
	require.NoError(t, err)
	before := OpenAICompactKeepaliveAdjustedWrittenSize(c)
	req, stop := svc.responsesHeaderWait(c, true, req)
	resp, err := up.Client().Do(req)
	stop()
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, 429, resp.StatusCode)
	require.Equal(t, before, OpenAICompactKeepaliveAdjustedWrittenSize(c))
	require.False(t, openAIStreamClientOutputStarted(c, false))
	require.Equal(t, ": keepalive\n\n", rec.Body.String())
	require.True(t, w.committed)
	// The next attempt owns the response identity and event sequence.
	_, stop = svc.responsesHeaderWait(c, true, c.Request)
	stop()
	const events = "event: response.created\ndata: {\"sequence_number\":0,\"response\":{\"id\":\"resp_real\"}}\n\nevent: response.completed\ndata: {\"sequence_number\":1,\"response\":{\"id\":\"resp_real\",\"usage\":{\"output_tokens\":5}}}\n\n"
	_, err = c.Writer.WriteString(events)
	require.NoError(t, err)
	c.Writer.Flush()
	require.Equal(t, ": keepalive\n\n"+events, rec.Body.String())
	require.True(t, openAIStreamClientOutputStarted(c, false))
	ttft := 5200
	result := &OpenAIForwardResult{QueueTiming: &QueueTiming{}, FirstTokenMs: &ttft}
	RecordStreamFlush(c, result)
	require.True(t, result.QueueTiming.StreamPrewarmed)
	require.NotNil(t, result.QueueTiming.GatewayFirstFlushMS)
	require.Equal(t, 5200, *result.FirstTokenMs)
}

func TestResponsesWarmupTerminal(t *testing.T) {
	for _, mode := range []string{"fast", "failed_flush", "late_error", "nonstream"} {
		t.Run(mode, func(t *testing.T) {
			var fail error
			if mode == "failed_flush" {
				fail = errors.New("disconnect")
			}
			c, rec, w, signal := newHeaderWaitTest(t, fail)
			defer WrapResponsesTiming(c, true, time.Now())()
			w.timing.delay = time.Millisecond
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			req, stop := svc.responsesHeaderWait(c, mode != "nonstream", c.Request)
			defer stop()
			trace := httptrace.ContextClientTrace(req.Context())
			if mode == "nonstream" {
				require.Nil(t, trace)
				return
			}
			require.NotNil(t, trace)
			if mode == "fast" {
				stop()
				trace.WroteRequest(httptrace.WroteRequestInfo{})
				c.JSON(429, map[string]string{"error": "fast"})
				require.Equal(t, 429, rec.Code)
				return
			}
			trace.WroteRequest(httptrace.WroteRequestInfo{})
			waitHeaderWaitBeat(t, signal)
			stop()
			if fail != nil {
				require.True(t, OpenAIHeaderWaitDisconnected(c))
				require.Nil(t, w.timing.first)
				return
			}
			c.JSON(503, map[string]any{"error": map[string]string{"message": "upstream unavailable"}})
			require.Contains(t, rec.Body.String(), "event: response.failed")
			require.NotContains(t, rec.Body.String(), "response.created")
		})
	}
}
