package handler

import (
	"context"
	"sync"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

// User capacity waits must keep the same ingress reader as Key queue waits.
// A canceled pending turn cannot submit generation after its slot becomes free.
func TestOpenAIResponsesWebSocket_UserWaitConsumesPendingCancel(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	url, upstreamMessages := newOpenAIWSUserSlotTestServer(t, func(int32) bool {
		once.Do(func() { close(started) })
		return false
	})
	conn := dialOpenAIWSUserSlotTestClient(t, url)
	writeOpenAIWSUserSlotTestMessage(t, conn, `{"type":"response.create","model":"gpt-5.1","input":[{"role":"user","content":"first"}]}`)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("user admission did not start")
	}
	writeOpenAIWSUserSlotTestMessage(t, conn, `{"type":"response.cancel"}`)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, err := conn.Read(ctx)
	require.Equal(t, coderws.StatusNormalClosure, coderws.CloseStatus(err), "got %v", err)
	require.ErrorContains(t, err, "pending response canceled")
	require.Zero(t, upstreamMessages.Load(), "cancellation during the user wait must precede generation")
}
