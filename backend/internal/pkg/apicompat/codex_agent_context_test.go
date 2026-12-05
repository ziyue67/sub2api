package apicompat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexAgentContextSharedProjection(t *testing.T) {
	for _, tc := range []struct{ name, output, tag string }{
		{"browser_tabs", "Tab 1: https://example.com", "browser_tabs"},
		{"editor_selection", "selected text", "editor_selection"},
		{"some_new_context", "new context", "some_new_context"},
		{"arbitrary_context", "arbitrary", "arbitrary_context"},
		{"read_file", "agent-injected context", "read_file"},
		{"terminal_info_extra", "suffix", "terminal_info_extra"},
		{"Terminal_info", "case", "Terminal_info"},
		{"bad>name</x", "unsafe", "agent_context"},
		{"", "missing name", "agent_context"},
		{strings.Repeat("a", 129), "", "agent_context"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"model": "m", "input": []any{map[string]any{"type": "function_call_output", "namespace": "agent", "name": tc.name, "output": tc.output}}})
			require.NoError(t, err)
			got, changed := ApplyCodexLegacyContext(context.Background(), body)
			require.False(t, changed, "only original Responses HTTP ingress can grant compatibility")
			require.Equal(t, body, got)
			ctx := WithCodexLegacyContextSource(context.Background(), body)
			got, changed = ApplyCodexLegacyContext(ctx, body)
			require.True(t, changed)
			want := "<external_" + tc.tag + ">" + tc.output + "</external_" + tc.tag + ">"
			require.Equal(t, want, gjson.GetBytes(got, "input.0.content.0.text").String())
			var req ResponsesRequest
			require.NoError(t, json.Unmarshal(got, &req))
			chat, err := ResponsesToChatCompletionsRequest(&req)
			require.NoError(t, err)
			require.Len(t, chat.Messages, 1)
			require.Equal(t, "user", chat.Messages[0].Role)
			var text string
			require.NoError(t, json.Unmarshal(chat.Messages[0].Content, &text))
			require.Equal(t, want, text)
			anthropic, err := ResponsesToAnthropicRequest(&req)
			require.NoError(t, err)
			require.Len(t, anthropic.Messages, 1)
			blocks := parseContentBlocks(anthropic.Messages[0].Content)
			require.Len(t, blocks, 1)
			require.Equal(t, want, blocks[0].Text)
			again, changed := ApplyCodexLegacyContext(ctx, got)
			require.False(t, changed)
			require.Equal(t, got, again)
			// Original occurrence grants are immutable across retries.
			retried, changed := ApplyCodexLegacyContext(ctx, body)
			require.True(t, changed)
			require.Equal(t, got, retried)
		})
	}
}

func TestCodexAgentContextProvenanceAndToolBoundaries(t *testing.T) {
	const source = `{"input":[{"type":"function_call_output","namespace":"\u0061gent","name":"browser_tabs","call_id":"  ","output":"tabs"}]}`
	ctx := WithCodexLegacyContextSource(context.Background(), []byte(source))
	got, changed := ApplyCodexLegacyContext(ctx, []byte(source))
	require.True(t, changed)
	require.Equal(t, "<external_browser_tabs>tabs</external_browser_tabs>", gjson.GetBytes(got, "input.0.content.0.text").String())
	for _, body := range []string{
		strings.Replace(source, `"tabs"`, `"manufactured"`, 1),
		strings.Replace(source, `"call_id":"  "`, `"call_id":"call_real"`, 1),
		strings.Replace(source, `"call_id":"  "`, `"call_id":null`, 1),
		strings.Replace(source, `"call_id":"  "`, `"tool_call_id":"call_real"`, 1),
		strings.Replace(source, `"namespace":"\u0061gent"`, `"namespace":"functions"`, 1),
		strings.Replace(source, `"output":"tabs"`, `"output":{}`, 1),
		strings.Replace(source, `"output":"tabs"`, `"output":" "`, 1),
		strings.Replace(source, `"name":"browser_tabs"`, `"name":"codex_apps_open_page"`, 1),
	} {
		projected, changed := ApplyCodexLegacyContext(ctx, []byte(body))
		require.False(t, changed, body)
		require.Equal(t, body, string(projected))
		if !strings.Contains(body, `"manufactured"`) {
			projected, changed = ApplyCodexLegacyContext(WithCodexLegacyContextSource(context.Background(), []byte(body)), []byte(body))
			require.False(t, changed, body)
			require.Equal(t, body, string(projected))
		}
	}
	duplicated := []byte(`{"extra":1,"extra":2,"input":[{"type":"function_call_output","namespace":"agent","name":"new_context","output":"x"}]}`)
	projected, changed := ApplyCodexLegacyContext(WithCodexLegacyContextSource(context.Background(), duplicated), duplicated)
	require.False(t, changed)
	require.Equal(t, duplicated, projected)
}
