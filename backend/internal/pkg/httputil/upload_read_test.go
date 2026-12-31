package httputil

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadUploadMeasuredOnce(t *testing.T) {
	plain := bytes.Repeat([]byte("abc"), 1024)
	var compressed bytes.Buffer
	w := gzip.NewWriter(&compressed)
	_, err := w.Write(plain)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	size := compressed.Len()
	req := httptest.NewRequest("POST", "/v1/responses", &compressed)
	req = req.WithContext(TrackUpload(req.Context()))
	req.Header.Set("Content-Encoding", "gzip")
	got, err := ReadRequestBodyWithPrealloc(req)
	require.NoError(t, err)
	require.Equal(t, plain, got)
	stats := UploadFromContext(req.Context())
	require.NotNil(t, stats)
	require.Equal(t, int64(size), stats.EncodedBytes)
	require.Equal(t, int64(len(plain)), stats.DecodedBytes)
	require.Equal(t, "gzip", stats.Encoding)
	req.Body = io.NopCloser(bytes.NewReader(plain))
	_, err = ReadRequestBodyWithPrealloc(req)
	require.NoError(t, err)
	require.Same(t, stats, UploadFromContext(req.Context()))
}
