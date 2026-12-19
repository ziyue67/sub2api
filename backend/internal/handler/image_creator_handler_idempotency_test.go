package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type imageCreatorIdemStubService struct {
	imageCreatorService
	createCalls   int
	lastInput     service.ImageCreatorCreateTaskInput
	createTask    *service.ImageCreatorTask
	createReplay  bool
	createErr     error
	findCalls     int
	lastFindKey   string
	findTask      *service.ImageCreatorTask
	findFound     bool
	listCalls     int
	lastFindOwner int64
}

func (s *imageCreatorIdemStubService) CreateTaskWithReplay(_ context.Context, _ int64, input service.ImageCreatorCreateTaskInput) (*service.ImageCreatorTask, bool, error) {
	s.createCalls++
	s.lastInput = input
	return s.createTask, s.createReplay, s.createErr
}

func (s *imageCreatorIdemStubService) FindTaskByClientRequestID(_ context.Context, userID int64, key string) (*service.ImageCreatorTask, bool, error) {
	s.findCalls++
	s.lastFindKey = key
	s.lastFindOwner = userID
	if _, err := service.NormalizeImageCreatorClientRequestID(key); err != nil {
		return nil, false, err
	}
	return s.findTask, s.findFound, nil
}

func (s *imageCreatorIdemStubService) ListTasks(context.Context, int64, int) ([]service.ImageCreatorTask, error) {
	s.listCalls++
	return []service.ImageCreatorTask{}, nil
}

func newImageCreatorIdemRouter(svc imageCreatorService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
		c.Next()
	})
	h := &ImageCreatorHandler{svc: svc}
	router.POST("/tasks", h.CreateTask)
	router.GET("/tasks", h.ListTasks)
	return router
}

type imageCreatorIdemEnvelope struct {
	Code    int             `json:"code"`
	Reason  string          `json:"reason"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func decodeImageCreatorIdemEnvelope(t *testing.T, rec *httptest.ResponseRecorder) imageCreatorIdemEnvelope {
	t.Helper()
	var env imageCreatorIdemEnvelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), rec.Body.String())
	return env
}

const imageCreatorIdemBody = `{"api_key_id":7,"prompt":"a lighthouse","size":"1024x1024"}`

func TestImageCreatorHandlerCreateTask_RejectsInvalidIdempotencyKeyBeforeBody(t *testing.T) {
	for _, key := range []string{"short", strings.Repeat("k", 129), "bad key with spaces", "req-1/../../etc"} {
		svc := &imageCreatorIdemStubService{}
		router := newImageCreatorIdemRouter(svc)
		req := httptest.NewRequest(http.MethodPost, "/tasks", strings.NewReader(imageCreatorIdemBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusBadRequest, rec.Code, key)
		require.Equal(t, "IDEMPOTENCY_KEY_INVALID", decodeImageCreatorIdemEnvelope(t, rec).Reason)
		require.Zero(t, svc.createCalls, "an invalid key must never create a task")
	}
}

func TestImageCreatorHandlerCreateTask_PassesKeyAndMarksReplay(t *testing.T) {
	svc := &imageCreatorIdemStubService{
		createTask:   &service.ImageCreatorTask{ID: 11, Status: service.ImageCreatorTaskStatusRunning, ClientRequestID: "req-0001-handler"},
		createReplay: true,
	}
	router := newImageCreatorIdemRouter(svc)
	req := httptest.NewRequest(http.MethodPost, "/tasks", strings.NewReader(imageCreatorIdemBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", " req-0001-handler ")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "req-0001-handler", svc.lastInput.ClientRequestID)
	require.Equal(t, "true", rec.Header().Get("X-Idempotency-Replayed"))
	var task service.ImageCreatorTask
	require.NoError(t, json.Unmarshal(decodeImageCreatorIdemEnvelope(t, rec).Data, &task))
	require.Equal(t, int64(11), task.ID)
	require.Equal(t, "req-0001-handler", task.ClientRequestID)
}

func TestImageCreatorHandlerCreateTask_WithoutKeyKeepsLegacyRequest(t *testing.T) {
	svc := &imageCreatorIdemStubService{createTask: &service.ImageCreatorTask{ID: 12, Status: service.ImageCreatorTaskStatusPending}}
	router := newImageCreatorIdemRouter(svc)
	req := httptest.NewRequest(http.MethodPost, "/tasks", strings.NewReader(imageCreatorIdemBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, svc.createCalls)
	require.Empty(t, svc.lastInput.ClientRequestID)
	require.Empty(t, rec.Header().Get("X-Idempotency-Replayed"))
	require.NotContains(t, string(decodeImageCreatorIdemEnvelope(t, rec).Data), "client_request_id")
}

func TestImageCreatorHandlerCreateTask_ConflictIsExplicit(t *testing.T) {
	svc := &imageCreatorIdemStubService{createErr: service.ErrIdempotencyKeyConflict}
	router := newImageCreatorIdemRouter(svc)
	req := httptest.NewRequest(http.MethodPost, "/tasks", strings.NewReader(imageCreatorIdemBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "req-0002-conflict")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, "IDEMPOTENCY_KEY_CONFLICT", decodeImageCreatorIdemEnvelope(t, rec).Reason)
}

func TestImageCreatorHandlerListTasks_ClientRequestLookup(t *testing.T) {
	svc := &imageCreatorIdemStubService{
		findTask:  &service.ImageCreatorTask{ID: 21, Status: service.ImageCreatorTaskStatusSucceeded, ClientRequestID: "req-0003-lookup"},
		findFound: true,
	}
	router := newImageCreatorIdemRouter(svc)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tasks?client_request_id=req-0003-lookup", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, svc.findCalls)
	require.Zero(t, svc.listCalls, "a keyed lookup must not fall back to the recent-task list")
	require.Equal(t, int64(42), svc.lastFindOwner)
	var list imageCreatorListResponse
	require.NoError(t, json.Unmarshal(decodeImageCreatorIdemEnvelope(t, rec).Data, &list))
	require.Len(t, list.Tasks, 1)
	require.Equal(t, int64(21), list.Tasks[0].ID)

	// Not found is an empty list, distinguishable from an error.
	svc.findTask, svc.findFound = nil, false
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tasks?client_request_id=req-0004-missing", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(decodeImageCreatorIdemEnvelope(t, rec).Data, &list))
	require.Empty(t, list.Tasks)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tasks?client_request_id=bad", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "IDEMPOTENCY_KEY_INVALID", decodeImageCreatorIdemEnvelope(t, rec).Reason)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tasks", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, svc.listCalls)
}
