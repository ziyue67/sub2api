package service

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// Error and trailer usage are snapshots, never increments. Only inspect
// protocol usage objects, never the contents of messages or tool arguments.
func observeRawErrorUsage(dst *OpenAIUsage, payload string) {
	if !gjson.Valid(payload) {
		return
	}
	for _, path := range []string{"usage", "error.usage", "response.usage"} {
		next, ok := openAIUsageFromGJSON(gjson.Get(payload, path))
		if !ok || !openAIUsageHasTokens(&next) {
			continue
		}
		mergeOpenAIProtectionUsageEvidence(*dst, &next)
		if next.InputTokens > 0 {
			// A revised prompt snapshot owns its cache breakdown. Do not mix
			// old cache counters with a different prompt length.
			if next.InputTokens != dst.InputTokens || next.CacheReadKnown {
				dst.CacheReadInputTokens = next.CacheReadInputTokens
				dst.CacheReadKnown = next.CacheReadKnown
			}
			if next.InputTokens != dst.InputTokens {
				dst.CacheCreationInputTokens = next.CacheCreationInputTokens
				dst.CacheCreation30mInputTokens = next.CacheCreation30mInputTokens
				dst.CacheCreation12hInputTokens = next.CacheCreation12hInputTokens
			}
		}
		mergeOpenAIUsageNonZero(dst, next)
		if dst.cacheReadMediaObserved {
			dst.CacheReadKnown = false
		}
		return
	}
}

// Reuse the sole scanner after the error has been flushed. A hard deadline
// also bounds streams that keep sending heartbeats. The caller owns Body.Close.
func drainRawErrorUsage(pump *anthropicNativeLinePump, dst *OpenAIUsage, limit time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var data []string
	consume := func() bool {
		payload := strings.TrimSpace(strings.Join(data, "\n"))
		data = nil
		if payload == "[DONE]" {
			return true
		}
		if payload != "" {
			observeRawErrorUsage(dst, payload)
		}
		return false
	}
	remaining := 256 << 10
	for n := 0; n < 256 && ctx.Err() == nil; n++ {
		line, err := pump.nextOrClientGone(ctx.Done())
		if err != nil {
			if err == io.EOF {
				consume()
			}
			return
		}
		remaining -= len(line) + 1
		if remaining < 0 {
			return
		}
		if line == "" {
			if consume() {
				return
			}
		} else if payload, ok := extractOpenAISSEDataLine(line); ok {
			data = append(data, payload)
		}
	}
}
