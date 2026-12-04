package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Each bridge has a single authenticated connection. Compare declared identity
// components separately: a follow-up can omit a thread or first supply one.
type openAIWSBridgeIdentity struct {
	thread, session, lane string
}

func openAIWSBridgeFrameIdentity(c *gin.Context, raw []byte) openAIWSBridgeIdentity {
	return openAIWSBridgeIdentity{
		thread:  resolveOpenAIWSClientThreadID(c, raw),
		session: explicitOpenAIRequestSessionID(c, raw),
		lane:    resolveOpenAIWSExecutionLane(c, raw),
	}
}

func (id openAIWSBridgeIdentity) conflicts(next openAIWSBridgeIdentity) bool {
	return (id.thread != "" && next.thread != "" && next.thread != id.thread) ||
		(id.session != "" && next.session != "" && next.session != id.session) || id.lane != next.lane
}

// This history belongs to one ordinary OAuth bridge turn. Observe only events
// whose client write succeeded; an upstream completion alone is not delivery.
type openAIWSHTTPBridgeOutputHistory struct {
	done       map[int64]json.RawMessage
	output     []json.RawMessage
	responseID string
	completed  bool
	reserve    func(int) bool
	overflow   bool
}

func (h *openAIWSHTTPBridgeOutputHistory) retain(item gjson.Result) bool {
	// Include the stored body, slice/map entries and dedup keys before copying.
	if h.reserve != nil && !h.reserve(2*len(item.Raw)+2*responsesWSBridgeHistoryItemOverhead) {
		h.overflow = true
		h.completed = false
		h.done, h.output = nil, nil
		return false
	}
	return true
}

func (h *openAIWSHTTPBridgeOutputHistory) delivered(message []byte) {
	if h.overflow {
		return
	}
	switch gjson.GetBytes(message, "type").String() {
	case "response.output_item.done":
		index := gjson.GetBytes(message, "output_index")
		item := gjson.GetBytes(message, "item")
		if index.Type != gjson.Number || index.Int() < 0 || index.Float() != float64(index.Int()) || !openAIWSHTTPBridgeCompletedItem(item) {
			return
		}
		if !h.retain(item) {
			return
		}
		if h.done == nil {
			h.done = make(map[int64]json.RawMessage)
		}
		h.done[index.Int()] = json.RawMessage(item.Raw)
	case "response.completed", "response.done":
		response := gjson.GetBytes(message, "response")
		// Older compatible providers omit status on a completed event. Preserve
		// that convention while rejecting every explicit unsuccessful status.
		status := response.Get("status")
		if !utf8.Valid(message) || !openAIEncryptedJSONUnambiguous(message) ||
			response.Get("error").Type != gjson.Null || response.Get("incomplete_details").Type != gjson.Null ||
			(status.Exists() && status.String() != "completed") {
			return
		}
		h.responseID = strings.TrimSpace(gjson.GetBytes(message, "response.id").String())
		if h.responseID == "" {
			return
		}
		h.completed = true
		output := gjson.GetBytes(message, "response.output").Array()
		if len(output) > 0 {
			// The complete terminal array replaces streamed bodies, order and
			// membership. Never append the earlier done items to it.
			for _, item := range output {
				if openAIWSHTTPBridgeCompletedItem(item) {
					if !h.retain(item) {
						return
					}
					h.output = append(h.output, json.RawMessage(item.Raw))
				}
			}
		} else {
			if h.reserve != nil && !h.reserve(len(h.done)*2*responsesWSBridgeHistoryItemOverhead) {
				h.overflow, h.completed = true, false
				h.done, h.output = nil, nil
				return
			}
			indices := make([]int64, 0, len(h.done))
			for index := range h.done {
				indices = append(indices, index)
			}
			slices.Sort(indices)
			for _, index := range indices {
				h.output = append(h.output, h.done[index])
			}
		}
		h.output = deduplicateOpenAIWSHTTPBridgeOutput(h.output)
	}
}

func openAIWSHTTPBridgeCompletedItem(item gjson.Result) bool {
	if !item.IsObject() || strings.TrimSpace(item.Get("type").String()) == "" {
		return false
	}
	// item.done itself completes items whose type has no status field.
	status := item.Get("status").String()
	return status == "" || status == "completed"
}

func deduplicateOpenAIWSHTTPBridgeOutput(items []json.RawMessage) []json.RawMessage {
	seen := make(map[string]struct{}, len(items))
	output := make([]json.RawMessage, 0, len(items))
	for _, raw := range items {
		item := gjson.ParseBytes(raw)
		key := item.Get("id").String()
		if key == "" {
			key = item.Get("type").String() + "\x00" + item.Get("call_id").String()
			if item.Get("call_id").String() == "" {
				key = string(raw)
			}
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		output = append(output, raw)
	}
	return output
}

const (
	ResponsesWSBridgeHistoryLimit        = 64 << 20
	responsesWSBridgeProcessHistoryLimit = 512 << 20
	// Allow for a RawMessage slice entry, collection capacity and dedup bookkeeping.
	responsesWSBridgeHistoryItemOverhead = 64
)

var ErrResponsesWSBridgeHistoryLimit = errors.New("responses websocket bridge replay history unavailable")

func NewResponsesWSBridgeHistoryCloseError() error {
	return NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater,
		"bridge replay history unavailable; reconnect and send full input", ErrResponsesWSBridgeHistoryLimit)
}

type responsesWSBridgeProcessHistory struct {
	bytes     atomic.Int64
	overflows atomic.Uint64
}

var sharedResponsesWSBridgeHistory responsesWSBridgeProcessHistory

// ResponsesWSBridgeHistory accounts for replay history on one client connection.
// Callers on a connection must serialize access. Reservations on other
// connections may run concurrently.
type ResponsesWSBridgeHistory struct {
	bytes int
}

// TryReserve accounts for additional retained replay bytes before copying them.
func (h *ResponsesWSBridgeHistory) TryReserve(size int) bool {
	if size > ResponsesWSBridgeHistoryLimit-h.bytes {
		return false
	}
	for {
		current := sharedResponsesWSBridgeHistory.bytes.Load()
		if int64(size) > responsesWSBridgeProcessHistoryLimit-current {
			return false
		}
		if sharedResponsesWSBridgeHistory.bytes.CompareAndSwap(current, current+int64(size)) {
			h.bytes += size
			return true
		}
	}
}

// Release returns bytes previously reserved by the caller.
func (h *ResponsesWSBridgeHistory) Release(size int) {
	h.bytes -= size
	sharedResponsesWSBridgeHistory.bytes.Add(-int64(size))
}

func (h *ResponsesWSBridgeHistory) LogSize(path string) {
	logOpenAIWSModeDebug("bridge_history_bytes path=%s connection_bytes=%d process_bytes=%d",
		path, h.bytes, sharedResponsesWSBridgeHistory.bytes.Load())
}

// LogReservationFailure records an unsuccessful reservation after any eviction attempts.
func (h *ResponsesWSBridgeHistory) LogReservationFailure(path string, size int) {
	reason := "process"
	if size > ResponsesWSBridgeHistoryLimit-h.bytes {
		reason = "connection"
	}
	h.LogLimit(path, reason)
}

func (h *ResponsesWSBridgeHistory) LogLimit(path, reason string) {
	total := sharedResponsesWSBridgeHistory.overflows.Add(1)
	logOpenAIWSModeWarn("bridge_history_limit path=%s reason=%s connection_bytes=%d process_bytes=%d overflows_total=%d",
		path, reason, h.bytes, sharedResponsesWSBridgeHistory.bytes.Load(), total)
}

// ResponsesWSBridgeReplayInputFits cheaply bounds the size and number of items
// before allocating a replay slice. The normalized items are measured again
// after parsing, since string inputs can grow during conversion.
func ResponsesWSBridgeReplayInputFits(payload []byte, limit int) bool {
	input := gjson.Get(openAIWSPayloadStringView(payload), "input")
	if !input.IsArray() {
		return !input.Exists() || len(input.Raw)+responsesWSBridgeHistoryItemOverhead <= limit
	}
	remaining := limit - len(input.Raw)
	input.ForEach(func(_, _ gjson.Result) bool {
		remaining -= responsesWSBridgeHistoryItemOverhead
		return remaining >= 0
	})
	return remaining >= 0
}

func ResponsesWSBridgeReplayItemsBytes(items []json.RawMessage) int {
	size := len(items) * responsesWSBridgeHistoryItemOverhead
	for _, item := range items {
		size += len(item)
	}
	return size
}

// ResponsesWSBridgeReplayUnionBytes measures two replay sequences that may share
// item bodies. Identical sequences count once; otherwise each sequence pays for
// its own slice entries but a body referenced by both is counted once.
func ResponsesWSBridgeReplayUnionBytes(a, b []json.RawMessage) int {
	if len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0]) {
		return ResponsesWSBridgeReplayItemsBytes(a)
	}
	size := ResponsesWSBridgeReplayItemsBytes(a) + len(b)*responsesWSBridgeHistoryItemOverhead
	// The sequences usually share a leading run of bodies; walk it by index so
	// the lookup set only covers the diverging tail. A body shared outside the
	// tails is counted twice, which over-estimates and stays within budget.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && sameResponsesWSBridgeReplayBody(a[prefix], b[prefix]) {
		prefix++
	}
	seen := make(map[*byte]int, len(a)-prefix)
	for _, item := range a[prefix:] {
		if len(item) > 0 {
			seen[&item[0]] = len(item)
		}
	}
	for _, item := range b[prefix:] {
		if len(item) == 0 {
			continue
		}
		if seenLen, shared := seen[&item[0]]; !shared || seenLen != len(item) {
			size += len(item)
		}
	}
	return size
}

// sameResponsesWSBridgeReplayBody reports whether two items are the same
// retained body, not merely equal bytes.
func sameResponsesWSBridgeReplayBody(a, b json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

// CloneResponsesWSBridgeReplayItems gives replay items their own backing bytes
// so retaining an item cannot keep an entire client frame alive.
func CloneResponsesWSBridgeReplayItems(items []json.RawMessage) []json.RawMessage {
	if len(items) == 0 {
		return nil
	}
	out := make([]json.RawMessage, len(items))
	for i, item := range items {
		out[i] = bytes.Clone(item)
	}
	return out
}

const openAIWSLegacyBridgeHistoryPath = "openai_grok"

type openAIWSLegacyBridgeHistory struct {
	budget *ResponsesWSBridgeHistory
	held   int
}

func (h *openAIWSLegacyBridgeHistory) reserve(size int) bool {
	if !h.budget.TryReserve(size) {
		h.budget.LogReservationFailure(openAIWSLegacyBridgeHistoryPath, size)
		return false
	}
	h.held += size
	return true
}

func (h *openAIWSLegacyBridgeHistory) resize(size int) bool {
	if size > h.held {
		return h.reserve(size - h.held)
	}
	h.budget.Release(h.held - size)
	h.held = size
	return true
}

func (h *openAIWSLegacyBridgeHistory) close() {
	h.resize(0)
	h.budget.LogSize(openAIWSLegacyBridgeHistoryPath)
}
