package repository

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUploadTimingStoredWithQueue(t *testing.T) {
	t0 := service.QueueTiming{Status: "measured", Upload: &service.UploadRead{EncodedBytes: 200, DecodedBytes: 400, ReadUS: 555}}
	raw, ok := nullQueueTimingJSON(&t0).(string)
	require.True(t, ok)
	var saved storedQueueTiming
	require.NoError(t, json.Unmarshal([]byte(raw), &saved))
	require.Equal(t, t0.Status, saved.Status)
	require.Equal(t, t0.Upload, saved.UploadRead)
	require.NotContains(t, nullQueueTimingJSON(&service.QueueTiming{}), "upload_read")
}
