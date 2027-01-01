package handler

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const testAmbientTabs = "\n<in-app-browser-context source=\"ambient-ui-state\">\nTab 1: https://example.org\n</in-app-browser-context>\n"
const testAutomationRun = "<heartbeat><automation_id>daily</automation_id></heartbeat>"

func TestCodexAmbientHTTPReplay(t *testing.T) {
	tabs := pageContextItem("browser_tabs", testAmbientTabs)
	tabs["internal_chat_message_metadata_passthrough"] = map[string]any{}
	auto := pageContextItem("automation_run", testAutomationRun)
	auto["namespace"] = "codex_app"
	body := pageContextRequest(t,
		map[string]any{"type": "function_call", "call_id": "call_1", "name": "exec", "arguments": "{}"},
		tabs,
		map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "ok"},
		auto,
		map[string]any{"type": "message", "role": "user", "content": "continue"},
	)
	before := bytes.Clone(body)
	got, counts := normalizeCodexAmbientHTTP(body)
	require.Equal(t, codexAmbientCounts{browser: 1, automation: 1}, counts)
	require.Equal(t, before, body)
	require.True(t, json.Valid(got))
	a, b := gjson.GetBytes(body, "input").Array(), gjson.GetBytes(got, "input").Array()
	require.Len(t, b, len(a))
	for _, i := range []int{0, 2, 4} {
		require.Equal(t, a[i].Raw, b[i].Raw)
	}
	for _, i := range []int{1, 3} {
		require.Equal(t, "message", b[i].Get("type").String())
		require.Equal(t, "user", b[i].Get("role").String())
		require.False(t, b[i].Get("call_id").Exists())
		require.Equal(t, "input_text", b[i].Get("content.0.type").String())
		require.Contains(t, b[i].Get("content.0.text").String(), a[i].Get("output").String())
	}
	second, counts := normalizeCodexAmbientHTTP(got)
	require.Equal(t, got, second)
	require.Zero(t, counts)
}

func TestCodexAmbientHTTPRejectsNonAmbient(t *testing.T) {
	for _, tc := range []struct {
		field string
		value any
	}{
		{"type", "custom_tool_call_output"}, {"name", "shell"}, {"namespace", "other"},
		{"call_id", "call_real"}, {"tool_call_id", "tc"}, {"call_id", nil}, {"call_id", 1},
		{"content", nil}, {"role", "user"}, {"output", []string{testAmbientTabs}},
		{"output", "<tabs/>"}, {"output", testAmbientTabs + " trailing"}, {"output", testAmbientTabs + testAmbientTabs},
	} {
		item := pageContextItem("browser_tabs", testAmbientTabs)
		item[tc.field] = tc.value
		in := pageContextRequest(t, item)
		got, counts := normalizeCodexAmbientHTTP(in)
		require.Zero(t, counts, tc.field)
		require.Equal(t, in, got)
	}
	in := pageContextRequest(t, pageContextItem("browser_tabs", testAmbientTabs))
	duplicate := append([]byte("{\"input\":[], "), in[1:]...)
	for _, raw := range [][]byte{duplicate, append(in, 'x'), pageContextRequest(t, pageContextItem("automation_run", "ordinary result"))} {
		got, counts := normalizeCodexAmbientHTTP(raw)
		require.Zero(t, counts)
		require.Equal(t, raw, got)
	}
}

func TestCodexAmbientHTTPStillRejectsOrphan(t *testing.T) {
	in := pageContextRequest(t, pageContextItem("browser_tabs", testAmbientTabs),
		map[string]any{"type": "function_call_output", "name": "ordinary", "output": "value"})
	got, counts := normalizeCodexAmbientHTTP(in)
	require.Equal(t, 1, counts.browser)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	require.False(t, (&OpenAIGatewayHandler{}).validateFunctionCallOutputRequest(c, got, zap.NewNop()))
	require.Equal(t, 400, w.Code)
	require.Contains(t, w.Body.String(), "function_call_output requires call_id")
}
