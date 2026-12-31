package routes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	probeSmall  = 256 << 10
	probeLarge  = 4 << 20
	probePrefix = "upload-probe:v1:"
)

type probeTicket struct {
	Origin   string `json:"origin"`
	Token    string `json:"token"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
}

type uploadProbePolicy interface {
	HasProbeRecharge(context.Context, int64) (bool, error)
	VerifyProbeCaptcha(context.Context, service.CaptchaProof, string, string, bool) error
}

func probeMonth(uid int64, now time.Time) (string, time.Duration) {
	local := now.In(time.FixedZone("UTC+8", 8*3600))
	next := time.Date(local.Year(), local.Month()+1, 1, 0, 0, 0, 0, local.Location())
	return fmt.Sprintf("%s%d:month:%s", probePrefix, uid, local.Format("200601")), next.Sub(local) + time.Minute
}

// Issue short-lived, single-use tickets. Raw uploads never carry panel credentials.
func RegisterUploadProbe(v1 *gin.RouterGroup, auth middleware.JWTAuthMiddleware, cfg *service.SettingService, limiter *middleware.PanelRateLimiter, db *redis.Client, policy uploadProbePolicy) {
	if cfg == nil || db == nil {
		return
	}
	v1.GET("/user/upload-probe/policy", gin.HandlerFunc(auth), middleware.BackendModeUserGuard(cfg), limiter.Global(), func(c *gin.Context) {
		subject, ok := middleware.GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 {
			c.AbortWithStatus(401)
			return
		}
		ctx := c.Request.Context()
		paid, err := policy.HasProbeRecharge(ctx, subject.UserID)
		if err != nil {
			c.AbortWithStatus(503)
			return
		}
		key, _ := probeMonth(subject.UserID, time.Now())
		used, err := db.Exists(ctx, key).Result()
		if err != nil {
			c.AbortWithStatus(503)
			return
		}
		c.Header("Cache-Control", "no-store")
		response.Success(c, gin.H{"recharged": paid, "exhausted": !paid && used > 0})
	})
	v1.POST("/user/upload-probe/tickets", gin.HandlerFunc(auth), middleware.BackendModeUserGuard(cfg), limiter.Global(), func(c *gin.Context) {
		subject, ok := middleware.GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		from := c.GetHeader("Origin")
		if from != "https://"+strings.ToLower(c.Request.Host) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		var req struct {
			Bytes     int    `json:"bytes"`
			Turnstile string `json:"turnstile_token"`
			Ticket    string `json:"tencent_captcha_ticket"`
			Randstr   string `json:"tencent_captcha_randstr"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		if c.ShouldBindJSON(&req) != nil || (req.Bytes != probeSmall && req.Bytes != probeLarge) {
			response.BadRequest(c, "Invalid probe size")
			return
		}
		settings, err := cfg.GetPublicSettings(c.Request.Context())
		if err != nil || settings == nil {
			c.AbortWithStatus(503)
			return
		}
		var endpoints []service.CustomEndpoint
		if json.Unmarshal([]byte(settings.CustomEndpoints), &endpoints) != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		targets, err := service.UploadTargets(endpoints, settings.APIBaseURL)
		if err != nil || len(targets) == 0 {
			response.BadRequest(c, "No upload endpoints configured")
			return
		}
		ctx := c.Request.Context()
		paid, err := policy.HasProbeRecharge(ctx, subject.UserID)
		if err != nil {
			c.AbortWithStatus(503)
			return
		}
		if !paid {
			if req.Bytes != probeSmall {
				response.Error(c, 403, "Recharge required for large probe")
				return
			}
			key, _ := probeMonth(subject.UserID, time.Now())
			used, err := db.Exists(ctx, key).Result()
			if err != nil {
				c.AbortWithStatus(503)
				return
			}
			if used > 0 {
				response.Error(c, 429, "Monthly upload probe used")
				return
			}
		}
		if settings.UploadProbeCaptcha || settings.CaptchaScenes != "" {
			proof := service.CaptchaProof{TurnstileToken: req.Turnstile, TencentTicket: req.Ticket, TencentRandstr: req.Randstr}
			if err := policy.VerifyProbeCaptcha(ctx, proof, ip.GetClientIP(c), c.GetHeader("X-Captcha-Proof"), settings.UploadProbeCaptcha); err != nil {
				response.Error(c, 403, "Upload probe verification failed")
				return
			}
		}
		tickets, err := issueUploadTickets(ctx, db, subject.UserID, from, targets, req.Bytes)
		if err != nil {
			c.AbortWithStatus(503)
			return
		}
		if len(tickets) == 0 {
			response.Error(c, 429, "Upload test quota reached")
			return
		}
		if !paid {
			key, ttl := probeMonth(subject.UserID, time.Now())
			granted, err := db.SetNX(ctx, key, 1, ttl).Result()
			if err != nil {
				c.AbortWithStatus(503)
				return
			}
			if !granted {
				response.Error(c, 429, "Monthly upload probe used")
				return
			}
		}
		c.Header("Cache-Control", "no-store")
		response.Success(c, tickets)
	})
	v1.POST("/upload-probe", receiveProbe(db))
}

var reserveProbe = redis.NewScript(`
local n=tonumber(redis.call('GET', KEYS[1]) or '0')
if n+tonumber(ARGV[1])>67108864 then return 0 end
redis.call('INCRBY',KEYS[1],ARGV[1])
if n==0 then redis.call('EXPIRE',KEYS[1],3600) end
return 1`)

func issueUploadTickets(ctx context.Context, db *redis.Client, uid int64, from string, origins []service.UploadTarget, size int) ([]probeTicket, error) {
	key := fmt.Sprintf("%s%d", probePrefix, uid)
	// A quick test can be followed by a large one, sharing the same byte budget.
	ok, err := db.SetNX(ctx, fmt.Sprintf("%s:cooldown:%d", key, size), 1, 10*time.Second).Result()
	if !ok || err != nil {
		return nil, err
	}
	allowed, err := reserveProbe.Run(ctx, db, []string{key + ":bytes"}, size*len(origins)).Int()
	if err != nil || allowed != 1 {
		return nil, err
	}
	tickets := make([]probeTicket, 0, len(origins))
	for _, target := range origins {
		origin := target.Origin
		var buf [32]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return nil, err
		}
		t := probeTicket{Origin: origin, Token: hex.EncodeToString(buf[:]), Name: target.Name, Endpoint: target.Endpoint}
		if err := db.Set(ctx, probePrefix+t.Token, fmt.Sprintf("%s|%s|%d", from, target.Receiver, size), 4*time.Minute).Err(); err != nil {
			return nil, err
		}
		tickets = append(tickets, t)
	}
	return tickets, nil
}

func receiveProbe(db *redis.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		req := c.Request
		if req.ContentLength != probeSmall && req.ContentLength != probeLarge || req.Header.Get("Content-Encoding") != "" {
			c.AbortWithStatus(400)
			return
		}
		if c.ContentType() != "text/plain" || req.Header.Get("Origin") == "" {
			c.AbortWithStatus(403)
			return
		}
		rc := http.NewResponseController(c.Writer)
		if rc.SetReadDeadline(time.Now().Add(50*time.Second)) == nil {
			defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
		}
		body := http.MaxBytesReader(c.Writer, req.Body, req.ContentLength)
		start := time.Now()
		var prefix [64]byte
		if _, err := io.ReadFull(body, prefix[:]); err != nil {
			c.AbortWithStatus(400)
			return
		}
		if _, err := hex.DecodeString(string(prefix[:])); err != nil {
			c.AbortWithStatus(403)
			return
		}
		val, err := db.GetDel(req.Context(), probePrefix+string(prefix[:])).Result()
		if err != nil && err != redis.Nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		from := req.Header.Get("Origin")
		if err != nil || !strings.HasPrefix(val, from+"|") {
			c.AbortWithStatus(403)
			return
		}
		// Return readable errors only to the origin authorized on this ticket.
		c.Header("Cache-Control", "no-store")
		c.Header("Access-Control-Allow-Origin", from)
		c.Writer.Header().Del("Access-Control-Allow-Credentials")
		c.Writer.Header().Add("Vary", "Origin")
		host := strings.TrimSuffix(strings.ToLower(req.Host), ":443")
		if val != fmt.Sprintf("%s|https://%s|%d", from, host, req.ContentLength) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "probe_route_mismatch"})
			return
		}
		n, err := io.Copy(io.Discard, body)
		if err != nil || n+64 != req.ContentLength {
			c.AbortWithStatus(400)
			return
		}
		c.JSON(200, gin.H{"bytes": req.ContentLength, "receive_us": time.Since(start).Microseconds()})
	}
}
