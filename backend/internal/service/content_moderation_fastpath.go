package service

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
)

const (
	moderationDirectMaxIdleConns        = 256
	moderationDirectMaxIdleConnsPerHost = 128
	moderationProxyMaxIdleConns         = 128
	moderationProxyMaxIdleConnsPerHost  = 64
	moderationIdleConnTimeout           = 90 * time.Second
	maxModerationAPIResponseBytes       = 1 << 20 // 1 MiB

	moderationCleanCacheShards      = 16
	moderationCleanCacheMaxPerShard = 512 // 总上限 8192 条
	defaultModerationCleanCacheTTL  = 5 * time.Minute
)

var (
	defaultModerationHTTPClientOnce sync.Once
	defaultModerationHTTPClientInst *http.Client
)

func sharedModerationDirectHTTPClient() *http.Client {
	defaultModerationHTTPClientOnce.Do(func() {
		var transport http.RoundTripper
		if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
			cloned := base.Clone()
			cloned.MaxIdleConns = moderationDirectMaxIdleConns
			cloned.MaxIdleConnsPerHost = moderationDirectMaxIdleConnsPerHost
			cloned.IdleConnTimeout = moderationIdleConnTimeout
			cloned.ForceAttemptHTTP2 = true
			transport = cloned
		}
		defaultModerationHTTPClientInst = servertiming.InstrumentClient(&http.Client{
			Transport: transport,
		})
	})
	return defaultModerationHTTPClientInst
}

func buildModerationProxyHTTPClient(proxyURL string) (*http.Client, error) {
	client, err := httpclient.GetClient(httpclient.Options{
		ProxyURL:            proxyURL,
		MaxIdleConns:        moderationProxyMaxIdleConns,
		MaxIdleConnsPerHost: moderationProxyMaxIdleConnsPerHost,
	})
	if err != nil {
		return nil, fmt.Errorf("build moderation proxy client: %w", err)
	}
	return client, nil
}

type moderationCleanEntry struct {
	evalDigest [sha256.Size]byte
	expiresAt  int64
}

type moderationCleanShard struct {
	mu      sync.Mutex
	entries map[string]moderationCleanEntry
}

type moderationCleanCache struct {
	shards [moderationCleanCacheShards]moderationCleanShard
}

// computeModerationEvalDigest is shared by clean decisions and in-flight work.
// Length prefixes avoid delimiter collisions; float bits preserve adjacent thresholds.
// Credentials enter only this hash and must never be formatted into diagnostic output.
func computeModerationEvalDigest(cfg *ContentModerationConfig) [sha256.Size]byte {
	if cfg == nil {
		return [sha256.Size]byte{}
	}
	h := sha256.New()
	writeUint := func(value uint64) {
		var encoded [8]byte
		binary.BigEndian.PutUint64(encoded[:], value)
		_, _ = h.Write(encoded[:])
	}
	writeString := func(value string) {
		writeUint(uint64(len(value)))
		_, _ = io.WriteString(h, value)
	}
	writeString("moderation-evaluation-v2")
	writeString(moderationEngine(cfg.Engine))
	writeString(cfg.BaseURL)
	writeString(cfg.Model)
	if cfg.ProxyID == nil {
		writeUint(0)
	} else {
		writeUint(1)
		writeUint(uint64(*cfg.ProxyID))
	}
	writeUint(uint64(cfg.TimeoutMS))
	writeUint(uint64(cfg.RetryCount))
	keys := cfg.apiKeys()
	writeUint(uint64(len(keys)))
	for _, key := range keys {
		writeString(key)
		writeString(cfg.keyBaseURL(key))
	}
	// Include the explicit route map too, even when a currently inactive key owns it.
	routeKeys := make([]string, 0, len(cfg.APIKeyBaseURLs))
	for key := range cfg.APIKeyBaseURLs {
		routeKeys = append(routeKeys, key)
	}
	sort.Strings(routeKeys)
	writeUint(uint64(len(routeKeys)))
	for _, key := range routeKeys {
		writeString(key)
		writeString(cfg.APIKeyBaseURLs[key])
	}
	thresholdKeys := make([]string, 0, len(cfg.Thresholds))
	for key := range cfg.Thresholds {
		thresholdKeys = append(thresholdKeys, key)
	}
	sort.Strings(thresholdKeys)
	writeUint(uint64(len(thresholdKeys)))
	for _, key := range thresholdKeys {
		writeString(key)
		writeUint(math.Float64bits(cfg.Thresholds[key]))
	}
	categoryKeys := make([]string, 0, len(cfg.CategorySettings))
	for key := range cfg.CategorySettings {
		categoryKeys = append(categoryKeys, key)
	}
	sort.Strings(categoryKeys)
	writeUint(uint64(len(categoryKeys)))
	for _, key := range categoryKeys {
		writeString(key)
		if cfg.CategorySettings[key].Enabled {
			writeUint(1)
		} else {
			writeUint(0)
		}
	}
	if moderationEngine(cfg.Engine) == ContentModerationEngineTypeSafe {
		writeString(TypeSafeModerationRulesVersion)
		writeString(string(prebuiltTypeSafeQuestionsJSON))
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func moderationCleanShardIndex(hashText string) uint32 {
	h := fnv.New32a()
	_, _ = io.WriteString(h, hashText)
	return h.Sum32() % moderationCleanCacheShards
}

func (s *ContentModerationService) getOrInitCleanCache() *moderationCleanCache {
	if cache := s.cleanCache.Load(); cache != nil {
		return cache
	}
	created := &moderationCleanCache{}
	if s.cleanCache.CompareAndSwap(nil, created) {
		return created
	}
	return s.cleanCache.Load()
}

func (s *ContentModerationService) lookupCleanInputCache(hashText string, evalDigest [sha256.Size]byte) bool {
	if s == nil || hashText == "" {
		return false
	}
	cache := s.cleanCache.Load()
	if cache == nil {
		return false
	}
	now := time.Now().UnixNano()
	shard := &cache.shards[moderationCleanShardIndex(hashText)]
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if len(shard.entries) == 0 {
		return false
	}
	entry, ok := shard.entries[hashText]
	if !ok {
		return false
	}
	if entry.evalDigest != evalDigest || now >= entry.expiresAt {
		delete(shard.entries, hashText)
		return false
	}
	return true
}

func (s *ContentModerationService) storeCleanInputCache(hashText string, evalDigest [sha256.Size]byte) {
	if s == nil || hashText == "" {
		return
	}
	ttl := defaultModerationCleanCacheTTL
	if s.cleanCacheTTL > 0 {
		ttl = s.cleanCacheTTL
	}
	now := time.Now()
	nowNano := now.UnixNano()
	expiresAt := now.Add(ttl).UnixNano()

	cache := s.getOrInitCleanCache()
	shard := &cache.shards[moderationCleanShardIndex(hashText)]
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if shard.entries == nil {
		shard.entries = make(map[string]moderationCleanEntry, 32)
	}
	if len(shard.entries) >= moderationCleanCacheMaxPerShard {
		var oldestKey string
		var oldestExp int64
		for k, v := range shard.entries {
			if v.expiresAt <= nowNano || v.evalDigest != evalDigest {
				delete(shard.entries, k)
				continue
			}
			if oldestKey == "" || v.expiresAt < oldestExp {
				oldestKey = k
				oldestExp = v.expiresAt
			}
		}
		if len(shard.entries) >= moderationCleanCacheMaxPerShard && oldestKey != "" {
			delete(shard.entries, oldestKey)
		}
	}
	shard.entries[hashText] = moderationCleanEntry{
		evalDigest: evalDigest,
		expiresAt:  expiresAt,
	}
}

func hasMutableExternalModerationImage(images []string) bool {
	for _, img := range images {
		trimmed := strings.TrimSpace(img)
		if trimmed == "" {
			continue
		}
		if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "data:") {
			continue
		}
		return true
	}
	return false
}

func zeroCopyModerationInputHash(in ContentModerationInput) string {
	h := sha256.New()
	_, _ = io.WriteString(h, "text:")
	_, _ = io.WriteString(h, in.Text)
	if len(in.Images) > 0 {
		imgHasher := sha256.New()
		var imgSum [sha256.Size]byte
		var hexBuf [sha256.Size * 2]byte
		for _, image := range in.Images {
			imgHasher.Reset()
			_, _ = io.WriteString(imgHasher, image)
			imgHasher.Sum(imgSum[:0])
			hex.Encode(hexBuf[:], imgSum[:])
			_, _ = io.WriteString(h, "\nimage:")
			_, _ = h.Write(hexBuf[:])
		}
	}
	var totalSum [sha256.Size]byte
	h.Sum(totalSum[:0])
	return hex.EncodeToString(totalSum[:])
}
