package service

import (
	"net/http"
	"net/http/httptrace"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type streamFlushTiming struct {
	chat   bool
	start  time.Time
	first  *int64
	warmed bool
	delay  time.Duration
}

// WrapChatTiming spans all attempts. A flush is a gateway observation, not an
// acknowledgement by the client, and is never used as model TTFT.
func WrapChatTiming(c *gin.Context, start time.Time) func() {
	restore := WrapOpenAIResponsesHeaderWait(c, true)
	if w, ok := c.Writer.(*openAIHeaderWaitWriter); ok {
		w.timing = &streamFlushTiming{start: start, chat: true}
	}
	return restore
}

func WrapResponsesTiming(c *gin.Context, stream bool, start time.Time) func() {
	restore := WrapOpenAIResponsesHeaderWait(c, stream)
	if stream && c != nil {
		if w, ok := c.Writer.(*openAIHeaderWaitWriter); ok {
			w.timing = &streamFlushTiming{start: start}
		}
	}
	return restore
}

func timingWriter(c *gin.Context) *openAIHeaderWaitWriter {
	if c == nil {
		return nil
	}
	v, _ := c.Get(openAIHeaderWaitWriterKey)
	w, _ := v.(*openAIHeaderWaitWriter)
	if w == nil || w.timing == nil {
		return nil
	}
	return w
}

func streamAllowed(csv, target string) bool {
	for _, part := range strings.Split(csv, ",") {
		if target != "" && strings.TrimSpace(part) == target {
			return true
		}
	}
	return false
}

func (s *OpenAIGatewayService) ConfigureStreamWarmup(c *gin.Context, group *int64, account int64, model string) {
	w := timingWriter(c)
	if w == nil {
		return
	}
	w.timing.delay = 0
	if s == nil || s.cfg == nil || group == nil {
		return
	}
	g := &s.cfg.Gateway
	ms := g.ResponsesWarmupMS
	if w.timing.chat {
		ms = g.ChatWarmupMS
	}
	if !streamAllowed(g.StreamWarmupGroups, strconv.FormatInt(*group, 10)) {
		ms = 0
	}
	if s.settingService != nil && s.settingService.settingRepo != nil && c.Request != nil {
		policy, err := s.settingService.groupWarmup(c.Request.Context(), *group, nil)
		if err != nil || policy.Mode == "off" {
			return
		}
		if policy.Mode == "on" {
			ms = policy.ResponsesMS
			if w.timing.chat {
				ms = policy.ChatMS
			}
			if len(policy.AccountIDs) != 0 && !slices.Contains(policy.AccountIDs, account) {
				return
			}
		}
	}
	if ms < 350 || ms > 30000 ||
		(g.StreamWarmupAccounts != "" && !streamAllowed(g.StreamWarmupAccounts, strconv.FormatInt(account, 10))) ||
		(g.StreamWarmupModels != "" && !streamAllowed(g.StreamWarmupModels, model)) {
		return
	}
	w.timing.delay = time.Duration(ms) * time.Millisecond
}

func RecordStreamFlush(c *gin.Context, result *OpenAIForwardResult) bool {
	w := timingWriter(c)
	if w == nil {
		return false
	}
	if result != nil && result.QueueTiming != nil && w.timing.first != nil {
		result.QueueTiming.GatewayFirstFlushMS = w.timing.first
		result.QueueTiming.StreamPrewarmed = w.timing.warmed
	}
	return w.committed
}

func (s *OpenAIGatewayService) doChatHeaderWait(c *gin.Context, req *http.Request, proxy string, account *Account) (*http.Response, error) {
	req, stop := armStreamWarmup(c, req)
	defer stop()
	return s.doOpenAIUpstream(req, proxy, account)
}

func (s *OpenAIGatewayService) responsesHeaderWait(c *gin.Context, stream bool, req *http.Request) (*http.Request, func()) {
	if !stream {
		return req, func() {}
	}
	w := timingWriter(c)
	if w == nil || w.timing.chat || w.timing.delay == 0 || w.Written() || c.Writer != w {
		return req, s.startOpenAIHeaderWaitKeepalive(c, stream)
	}
	// Read eligibility before the periodic writer is armed. Both timers
	// serialize through the same heartbeat; neither emits a Responses event.
	if existing, _ := c.Get(openAICompactSSEKeepaliveKey); existing != nil {
		return req, func() {}
	}
	if w.writeErr != nil || w.terminalSent || c.Request == nil || req == nil {
		return req, func() {}
	}
	stop := s.startOpenAIHeaderWaitKeepalive(c, stream)
	value, _ := c.Get(openAICompactSSEKeepaliveKey)
	k, _ := value.(*openAICompactSSEKeepalive)
	if k == nil {
		stop()
		return armStreamWarmup(c, req)
	}
	return traceWarmup(c, req, w, k, stop)
}

// Only a successfully written upstream request arms the timer. Stop acquires
// the heartbeat lock before handing the writer back to the forwarding code.
func armStreamWarmup(c *gin.Context, req *http.Request) (*http.Request, func()) {
	w := timingWriter(c)
	if w == nil || w.timing.delay <= 0 || w.timing.first != nil || w.writeErr != nil || w.terminalSent || c.Writer != w || w.Written() || req == nil || c.Request == nil {
		return req, func() {}
	}
	k := &openAICompactSSEKeepalive{writer: w, accounting: openAICompactSSEKeepaliveAccountingFor(c), stop: make(chan struct{})}
	return traceWarmup(c, req, w, k, k.Stop)
}

func traceWarmup(c *gin.Context, req *http.Request, w *openAIHeaderWaitWriter, k *openAICompactSSEKeepalive, stop func()) (*http.Request, func()) {
	delay := w.timing.delay
	ctx := c.Request.Context()
	var mu sync.Mutex
	var timer *time.Timer
	closed := false
	trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		mu.Lock()
		defer mu.Unlock()
		if info.Err != nil || closed || timer != nil {
			return
		}
		timer = time.AfterFunc(delay, func() {
			k.mu.Lock()
			defer k.mu.Unlock()
			if !k.stopped && !k.paused && !k.started && ctx.Err() == nil && k.beatLocked() {
				w.timing.warmed = true
			}
		})
	}}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace)), func() {
		mu.Lock()
		closed = true
		if timer != nil {
			timer.Stop()
		}
		mu.Unlock()
		stop()
	}
}
