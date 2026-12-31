package httputil

import (
	"context"
	"sync/atomic"
	"time"
)

// UploadRead measures the application body reader, not the TCP link or CDN.
type UploadRead struct {
	EncodedBytes int64  `json:"encoded_bytes"`
	DecodedBytes int64  `json:"decoded_bytes"`
	Encoding     string `json:"encoding"`
	ReadUS       int64  `json:"read_us"`
}

type uploadReadKey struct{}

func TrackUpload(ctx context.Context) context.Context {
	return context.WithValue(ctx, uploadReadKey{}, new(atomic.Pointer[UploadRead]))
}

func UploadFromContext(ctx context.Context) *UploadRead {
	if ctx == nil {
		return nil
	}
	slot, _ := ctx.Value(uploadReadKey{}).(*atomic.Pointer[UploadRead])
	if slot == nil {
		return nil
	}
	return slot.Load()
}

func recordUpload(ctx context.Context, encoded, decoded int, encoding string, elapsed time.Duration) {
	slot, _ := ctx.Value(uploadReadKey{}).(*atomic.Pointer[UploadRead])
	if slot == nil || slot.Load() != nil {
		return
	}
	if encoding == "" {
		encoding = "identity"
	}
	slot.CompareAndSwap(nil, &UploadRead{EncodedBytes: int64(encoded), DecodedBytes: int64(decoded), Encoding: encoding, ReadUS: elapsed.Microseconds()})
}
