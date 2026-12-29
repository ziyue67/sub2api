package service

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRawChatErrorUsage(t *testing.T) {
	const failure = "event: error\ndata: {\"error\":{\"message\":\"failed\"}}\n\n"
	const tail = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":17,\"completion_tokens\":2}}\n\n"
	const done = "data: [DONE]\n\n"
	for _, tc := range []struct {
		name, body    string
		input, output int
	}{
		{"input only", "data: {\"error\":{},\"usage\":{\"prompt_tokens\":42,\"completion_tokens\":0}}\n\n", 42, 0},
		{"nested", "event: error\ndata: {\"error\":{\"usage\":{\"input_tokens\":8}}}\n\n", 8, 0},
		{"trailer", failure + tail + tail + done, 17, 2},
		{"partial", tail + failure + "data: {\"usage\":{\"completion_tokens\":7}}\n\n", 17, 7},
		{"late EOF", failure + strings.TrimSpace(tail), 17, 2},
		{"done stops", failure + done + tail, 0, 0},
		{"empty", tail + "data: {\"usage\":{}}\n\n" + failure + "data: {\"usage\":{\"prompt_tokens\":0}}\n\n", 17, 2},
		{"invalid", failure + "data: {\"usage\":{\"prompt_tokens\":22}", 0, 0},
		{"multi", failure + "data: {\"usage\":\ndata: {\"input_tokens\":9}}\n\n", 9, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, interval := range []int{0, 10} {
				svc := &OpenAIGatewayService{cfg: &config.Config{}}
				svc.cfg.Gateway.StreamDataIntervalTimeout = interval
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
				resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tc.body))}
				result, err := svc.streamRawChatCompletions(c, resp, &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "m", "m", "m", nil, nil, time.Now(), 1)
				require.EqualError(t, err, "upstream response failed")
				require.NotNil(t, result)
				require.Equal(t, tc.input, result.Usage.InputTokens)
				require.Equal(t, tc.output, result.Usage.OutputTokens)
				require.True(t, w.Flushed)
				require.NotContains(t, w.Body.String(), "[DONE]")
				if strings.HasPrefix(tc.body, failure) {
					require.NotContains(t, w.Body.String(), "usage")
				}
			}
		})
	}
}

func TestRawChatErrorUsageDeadline(t *testing.T) {
	r, w := io.Pipe()
	defer func() { require.NoError(t, r.Close()) }()
	defer func() { require.NoError(t, w.Close()) }()
	pump := newAnthropicNativeLinePump(bufio.NewScanner(r), 0)
	defer pump.stop()
	start := time.Now()
	u := OpenAIUsage{InputTokens: 9}
	drainRawErrorUsage(pump, &u, 25*time.Millisecond)
	require.Less(t, time.Since(start), time.Second)
	require.Equal(t, 9, u.InputTokens)
}
