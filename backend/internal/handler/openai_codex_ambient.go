package handler

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
)

type codexAmbientCounts struct {
	browser, automation int
}

// A native Codex ExternalMessage can be accepted by this gateway but refused by
// another Responses gateway. Lower only explicitly framed ambient input; never
// infer a tool call ID from the item's own ID.
func normalizeCodexAmbientHTTP(body []byte) ([]byte, codexAmbientCounts) {
	var counts codexAmbientCounts
	if !mayContainCodexCallOutputCandidate(body, "browser_tabs", "automation_run") {
		return body, counts
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, counts
	}
	var buf []byte
	offset := 0
	ok := true
	input.ForEach(func(_, item gjson.Result) bool {
		name, output := codexAmbientEnvelope(item)
		if name == "" {
			return true
		}
		if offset == 0 {
			if !hasUniqueJSONMembers(body) {
				return false
			}
			buf = make([]byte, 0, len(body)+128)
		}
		end := item.Index + len(item.Raw)
		if item.Index < offset || end > len(body) || string(body[item.Index:end]) != item.Raw {
			ok = false
			return false
		}
		// Splice just this item. Other tool history, file inputs and numeric
		// literals must survive byte-for-byte, including on a retry.
		buf = append(buf, body[offset:item.Index]...)
		offset = end
		if name == "browser_tabs" {
			counts.browser++
		} else {
			counts.automation++
		}
		text := "<external_" + name + ">" + output + "</external_" + name + ">"
		message, _ := json.Marshal(map[string]any{
			"type": "message", "role": "user",
			"content": []map[string]string{{"type": "input_text", "text": text}},
		})
		buf = append(buf, message...)
		return true
	})
	if !ok || offset == 0 {
		return body, codexAmbientCounts{}
	}
	return append(buf, body[offset:]...), counts
}

func codexAmbientEnvelope(item gjson.Result) (string, string) {
	if item.Get("type").String() != "function_call_output" || item.Get("role").Exists() || item.Get("content").Exists() {
		return "", ""
	}
	for _, key := range []string{"call_id", "tool_call_id"} {
		if id := item.Get(key); id.Exists() && (id.Type != gjson.String || strings.TrimSpace(id.String()) != "") {
			return "", ""
		}
	}
	name, ns := item.Get("name").String(), item.Get("namespace").String()
	raw := item.Get("output")
	if raw.Type != gjson.String {
		return "", ""
	}
	output := raw.String()
	switch name {
	case "browser_tabs":
		const open = "<in-app-browser-context source=\"ambient-ui-state\">"
		const closeTag = "</in-app-browser-context>"
		inner, start := strings.CutPrefix(strings.TrimSpace(output), open)
		inner, end := strings.CutSuffix(inner, closeTag)
		if ns == "agent" && start && end && strings.TrimSpace(inner) != "" &&
			!strings.Contains(inner, closeTag) && !strings.Contains(inner, "<in-app-browser-context") {
			return name, output
		}
	case "automation_run":
		if (ns == "agent" || ns == "codex_app") && (validCodexAutomationBootstrap(output) || validCodexAutomationHeartbeat(output)) {
			return name, output
		}
	}
	return "", ""
}
