package service

import (
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestChatWarmupWait(t *testing.T) {
	for _, mode := range []string{"fast", "failed write", "warm", "off"} {
		t.Run(mode, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			defer WrapChatTiming(c, time.Now())()
			w := timingWriter(c)
			if mode != "off" {
				w.timing.delay = time.Millisecond
			}
			req, stop := armStreamWarmup(c, c.Request)
			defer stop()
			trace := httptrace.ContextClientTrace(req.Context())
			if mode == "off" {
				if trace != nil {
					t.Fatal("armed by default")
				}
				return
			}
			if mode == "fast" {
				stop()
			}
			info := httptrace.WroteRequestInfo{}
			if mode == "failed write" {
				info.Err = http.ErrBodyNotAllowed
			}
			trace.WroteRequest(info)
			time.Sleep(40 * time.Millisecond)
			stop()
			r := &OpenAIForwardResult{QueueTiming: &QueueTiming{}}
			committed := RecordStreamFlush(c, r)
			if mode != "warm" {
				if committed || rec.Body.Len() > 0 || r.QueueTiming.GatewayFirstFlushMS != nil {
					t.Fatal("unexpected warmup")
				}
				return
			}
			if !committed || !rec.Flushed || !r.QueueTiming.StreamPrewarmed || r.QueueTiming.GatewayFirstFlushMS == nil || r.FirstTokenMs != nil || rec.Body.String() != ": keepalive\n\n" || openAIStreamClientOutputStarted(c, false) {
				t.Fatalf("bad heartbeat: %q", rec.Body.String())
			}
			c.JSON(502, gin.H{"error": gin.H{"message": "upstream failed"}})
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), "data: {\"error\":") || strings.Contains(rec.Body.String(), "response.failed") {
				t.Fatal(rec.Body.String())
			}
		})
	}
}
