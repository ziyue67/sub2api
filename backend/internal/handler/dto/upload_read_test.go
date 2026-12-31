package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUploadReadVisibleOnlyToAdmin(t *testing.T) {
	l := &service.UsageLog{QueueTiming: &service.QueueTiming{Status: "measured", Upload: &service.UploadRead{EncodedBytes: 1433, DecodedBytes: 5000, Encoding: "gzip", ReadUS: 2000}}}
	for _, view := range []any{UsageLogFromService(l), UsageLogFromServiceObserver(l), l.QueueTiming} {
		data, err := json.Marshal(view)
		require.NoError(t, err)
		require.NotContains(t, string(data), "encoded_bytes")
	}
	data, err := json.Marshal(UsageLogFromServiceAdmin(l))
	require.NoError(t, err)
	require.Contains(t, string(data), `"encoded_bytes":1433`)
}
