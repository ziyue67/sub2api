package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

// idemTestRepo models the database contract the service relies on: creations
// are serialized per user (the advisory lock), a (user, client_request_id)
// pair is unique, the active-task limit is enforced inside the same critical
// section, and a failed insert leaves no row behind.
type idemTestRepo struct {
	mu            sync.Mutex
	tasks         []ImageCreatorTask
	nextID        int64
	inserts       int
	insertErr     error
	commitUnknown bool
	refUpdates    int
	// beforeInsert runs inside the critical section, after the duplicate
	// check, to widen race windows in concurrency tests.
	beforeInsert func()
}

func (r *idemTestRepo) CreateTask(_ context.Context, task *ImageCreatorTask, maxActiveTasks int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if task.ClientRequestID != "" {
		for _, existing := range r.tasks {
			if existing.UserID == task.UserID && existing.ClientRequestID == task.ClientRequestID {
				return ErrImageCreatorClientRequestExists
			}
		}
	}
	if r.beforeInsert != nil {
		r.beforeInsert()
	}
	if r.insertErr != nil {
		return r.insertErr
	}
	active := 0
	for _, existing := range r.tasks {
		if existing.UserID == task.UserID && (existing.Status == ImageCreatorTaskStatusPending || existing.Status == ImageCreatorTaskStatusRunning) {
			active++
		}
	}
	if active >= maxActiveTasks {
		return ErrImageCreatorActiveTaskExists
	}
	r.nextID++
	task.ID = r.nextID
	task.CreatedAt = time.Now()
	task.UpdatedAt = task.CreatedAt
	r.tasks = append(r.tasks, *task)
	r.inserts++
	if r.commitUnknown {
		return fmt.Errorf("%w: connection reset", ErrImageCreatorTaskCommitUnknown)
	}
	return nil
}

func (r *idemTestRepo) UpdateTaskReferenceImage(context.Context, int64, string, string, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refUpdates++
	return nil
}

func (r *idemTestRepo) GetTaskByID(_ context.Context, taskID int64) (*ImageCreatorTask, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.tasks {
		if r.tasks[i].ID == taskID {
			task := r.tasks[i]
			return &task, nil
		}
	}
	return nil, ErrImageCreatorTaskNotFound
}

func (r *idemTestRepo) GetTaskForUser(_ context.Context, userID int64, taskID int64) (*ImageCreatorTask, error) {
	task, err := r.GetTaskByID(context.Background(), taskID)
	if err != nil || task.UserID != userID {
		return nil, ErrImageCreatorTaskNotFound
	}
	return task, nil
}

func (r *idemTestRepo) GetTaskForUserByClientRequestID(_ context.Context, userID int64, clientRequestID string) (*ImageCreatorTask, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.tasks {
		if r.tasks[i].UserID == userID && r.tasks[i].ClientRequestID == clientRequestID {
			task := r.tasks[i]
			return &task, nil
		}
	}
	return nil, ErrImageCreatorTaskNotFound
}

func (r *idemTestRepo) ListTasksForUser(context.Context, int64, int) ([]ImageCreatorTask, error) {
	return nil, nil
}
func (r *idemTestRepo) CancelTasksForUser(context.Context, int64, []int64) (int, error) {
	return 0, nil
}
func (r *idemTestRepo) GetImageForUser(context.Context, int64, int64) (*ImageCreatorImage, error) {
	return nil, ErrImageCreatorTaskNotFound
}
func (r *idemTestRepo) ClaimNextPendingTask(context.Context, time.Duration) (*ImageCreatorTask, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.tasks {
		if r.tasks[i].Status == ImageCreatorTaskStatusPending {
			r.tasks[i].Status = ImageCreatorTaskStatusRunning
			task := r.tasks[i]
			return &task, nil
		}
	}
	return nil, nil
}
func (r *idemTestRepo) MarkTaskRunning(context.Context, int64) error           { return nil }
func (r *idemTestRepo) MarkTaskSucceeded(context.Context, int64, string) error { return nil }
func (r *idemTestRepo) MarkTaskFailed(context.Context, int64, string) error    { return nil }
func (r *idemTestRepo) AddImage(context.Context, *ImageCreatorImage) error     { return nil }
func (r *idemTestRepo) ListImagesForUser(context.Context, int64, ImageCreatorImageListFilters) ([]ImageCreatorManagedImage, int, error) {
	return nil, 0, nil
}
func (r *idemTestRepo) ListImagesForUserByIDs(context.Context, int64, []int64) ([]ImageCreatorImage, error) {
	return nil, nil
}
func (r *idemTestRepo) ListPrunableImages(context.Context, int64, int) ([]ImageCreatorImage, error) {
	return nil, nil
}
func (r *idemTestRepo) DeleteImagesByID(context.Context, []int64) error { return nil }
func (r *idemTestRepo) ListExpiredImages(context.Context, time.Time, int) ([]ImageCreatorImage, error) {
	return nil, nil
}
func (r *idemTestRepo) DeleteExpiredTasks(context.Context, time.Time, int) ([]ImageCreatorTask, error) {
	return nil, nil
}
func (r *idemTestRepo) FailStaleRunningTasks(context.Context, time.Duration, string) error {
	return nil
}

func (r *idemTestRepo) snapshot() []ImageCreatorTask {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ImageCreatorTask(nil), r.tasks...)
}

type idemTestAPIKeys struct{ userID int64 }

func (k idemTestAPIKeys) GetByID(_ context.Context, id int64) (*APIKey, error) {
	return &APIKey{
		ID:     id,
		UserID: k.userID,
		Key:    "sk-test",
		Status: StatusAPIKeyActive,
		Group:  &Group{Platform: PlatformOpenAI, AllowImageGeneration: true},
	}, nil
}

const idemTestUserID int64 = 42

func newIdemTestService(t *testing.T, repo *idemTestRepo) (*ImageCreatorService, string) {
	t.Helper()
	dir := t.TempDir()
	svc := NewImageCreatorServiceWithDeps(repo, idemTestAPIKeys{userID: idemTestUserID}, nil, ImageCreatorServiceOptions{
		StorageDir:           dir,
		StorageBackend:       imageCreatorStorageBackendLocal,
		DisableAsyncOnCreate: true,
	})
	return svc, dir
}

func idemTestInput(key string) ImageCreatorCreateTaskInput {
	return ImageCreatorCreateTaskInput{
		APIKeyID:        7,
		Model:           "gpt-image-2",
		Prompt:          "a lighthouse at dawn",
		Size:            "1024x1024",
		Quality:         "high",
		Count:           1,
		OutputFormat:    "png",
		ClientRequestID: key,
	}
}

// idemTestPNG is a minimal valid PNG signature payload; only the bytes matter
// for fingerprinting and storage.
func idemTestPNG(seed byte) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{seed}, 64)...)
}

func referenceFiles(t *testing.T, storageDir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(storageDir, fmt.Sprint(idemTestUserID), "refs", "*"))
	require.NoError(t, err)
	return matches
}

func requireAppErrorReason(t *testing.T, err error, status int, reason string) {
	t.Helper()
	require.Error(t, err)
	var appErr *infraerrors.ApplicationError
	require.True(t, errors.As(err, &appErr), "expected application error, got %T: %v", err, err)
	require.Equal(t, reason, appErr.Reason)
	require.EqualValues(t, status, appErr.Code)
}

func TestImageCreatorCreateTask_RetryAfterResponseLostReturnsOriginalTask(t *testing.T) {
	repo := &idemTestRepo{}
	svc, _ := newIdemTestService(t, repo)
	ctx := context.Background()

	first, replayed, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, idemTestInput("req-0001-lost-response"))
	require.NoError(t, err)
	require.False(t, replayed)
	// The client never saw `first` (response lost) and retries with the same key.
	second, replayed, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, idemTestInput("req-0001-lost-response"))
	require.NoError(t, err)
	require.True(t, replayed)
	require.Equal(t, first.ID, second.ID)
	require.Equal(t, "req-0001-lost-response", second.ClientRequestID)
	require.Equal(t, 1, repo.inserts)
}

func TestImageCreatorCreateTask_RetryAfterFailureBeforeCommitCreatesOneTask(t *testing.T) {
	repo := &idemTestRepo{insertErr: context.Canceled}
	svc, dir := newIdemTestService(t, repo)
	ctx := context.Background()
	input := idemTestInput("req-0002-before-commit")
	input.ReferenceImage = idemTestPNG(1)
	input.ReferenceImageMimeType = "image/png"

	_, _, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, input)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, repo.snapshot(), "a rolled-back submission must not leave a claimable task")
	require.Empty(t, referenceFiles(t, dir), "the reference stored for a rolled-back submission must be removed")

	repo.insertErr = nil
	task, replayed, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, input)
	require.NoError(t, err)
	require.False(t, replayed)
	require.Len(t, repo.snapshot(), 1)
	require.Equal(t, 1, repo.inserts)
	require.Equal(t, task.ID, repo.snapshot()[0].ID)
	require.Len(t, referenceFiles(t, dir), 1)
}

func TestImageCreatorCreateTask_ConcurrentSameKeyCreatesSingleTask(t *testing.T) {
	repo := &idemTestRepo{}
	// Make every request pass the optimistic pre-check before any insert so the
	// critical-section duplicate check is what decides.
	start := make(chan struct{})
	repo.beforeInsert = func() { time.Sleep(5 * time.Millisecond) }
	svc, dir := newIdemTestService(t, repo)
	input := idemTestInput("req-0003-concurrent")
	input.ReferenceImage = idemTestPNG(3)
	input.ReferenceImageMimeType = "image/png"

	const workers = 12
	ids := make([]int64, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			task, _, err := svc.CreateTaskWithReplay(context.Background(), idemTestUserID, input)
			errs[i] = err
			if task != nil {
				ids[i] = task.ID
			}
		}(i)
	}
	close(start)
	wg.Wait()

	for i := 0; i < workers; i++ {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i])
	}
	require.Equal(t, 1, repo.inserts)
	require.Len(t, referenceFiles(t, dir), 1, "losing concurrent requests must remove the reference copies they stored")
	require.Equal(t, repo.snapshot()[0].ReferenceImagePath, referenceFiles(t, dir)[0])
}

func TestImageCreatorCreateTask_SameKeyDifferentContentConflicts(t *testing.T) {
	repo := &idemTestRepo{}
	svc, dir := newIdemTestService(t, repo)
	ctx := context.Background()
	input := idemTestInput("req-0004-conflict")
	input.ReferenceImage = idemTestPNG(4)
	input.ReferenceImageMimeType = "image/png"
	_, _, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, input)
	require.NoError(t, err)

	changedPrompt := input
	changedPrompt.Prompt = "a lighthouse at dusk"
	_, _, err = svc.CreateTaskWithReplay(ctx, idemTestUserID, changedPrompt)
	requireAppErrorReason(t, err, 409, "IDEMPOTENCY_KEY_CONFLICT")

	changedReference := input
	changedReference.ReferenceImage = idemTestPNG(5)
	_, _, err = svc.CreateTaskWithReplay(ctx, idemTestUserID, changedReference)
	requireAppErrorReason(t, err, 409, "IDEMPOTENCY_KEY_CONFLICT")

	require.Equal(t, 1, repo.inserts)
	require.Len(t, referenceFiles(t, dir), 1)

	// Whitespace-only differences normalize to the same request.
	padded := input
	padded.Prompt = "  " + input.Prompt + "\n"
	padded.ReferenceImageFilename = "renamed.png"
	_, replayed, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, padded)
	require.NoError(t, err)
	require.True(t, replayed)
}

func TestImageCreatorCreateTask_KeyIsScopedToUser(t *testing.T) {
	repo := &idemTestRepo{}
	svc, _ := newIdemTestService(t, repo)
	ctx := context.Background()
	_, _, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, idemTestInput("req-0005-shared-key"))
	require.NoError(t, err)

	task, found, err := svc.FindTaskByClientRequestID(ctx, idemTestUserID+1, "req-0005-shared-key")
	require.NoError(t, err)
	require.False(t, found, "another user must not resolve this key")
	require.Nil(t, task)

	task, found, err = svc.FindTaskByClientRequestID(ctx, idemTestUserID, "req-0005-shared-key")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "req-0005-shared-key", task.ClientRequestID)
}

func TestImageCreatorCreateTask_WithoutKeyKeepsLegacyBehavior(t *testing.T) {
	repo := &idemTestRepo{}
	svc, _ := newIdemTestService(t, repo)
	ctx := context.Background()

	first, replayed, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, idemTestInput(""))
	require.NoError(t, err)
	require.False(t, replayed)
	second, err := svc.CreateTask(ctx, idemTestUserID, idemTestInput(""))
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID)
	require.Equal(t, 2, repo.inserts)
	for _, task := range repo.snapshot() {
		require.Empty(t, task.ClientRequestID)
		require.Empty(t, task.RequestFingerprint)
	}

	// The active-task limit still applies to unkeyed submissions.
	_, err = svc.CreateTask(ctx, idemTestUserID, idemTestInput(""))
	requireAppErrorReason(t, err, 429, "IMAGE_CREATOR_TASK_LIMIT_EXCEEDED")
}

func TestImageCreatorCreateTask_ReplayBypassesActiveLimit(t *testing.T) {
	repo := &idemTestRepo{}
	svc, _ := newIdemTestService(t, repo)
	ctx := context.Background()
	first, _, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, idemTestInput("req-0006-limit-a"))
	require.NoError(t, err)
	_, _, err = svc.CreateTaskWithReplay(ctx, idemTestUserID, idemTestInput("req-0006-limit-b"))
	require.NoError(t, err)

	// The user is now at the default active limit (2); retrying the first
	// submission must return it rather than a limit error.
	again, replayed, err := svc.CreateTaskWithReplay(ctx, idemTestUserID, idemTestInput("req-0006-limit-a"))
	require.NoError(t, err)
	require.True(t, replayed)
	require.Equal(t, first.ID, again.ID)
	require.Equal(t, 2, repo.inserts)
}

func TestImageCreatorCreateTask_RejectsInvalidKeys(t *testing.T) {
	repo := &idemTestRepo{}
	svc, _ := newIdemTestService(t, repo)
	for _, key := range []string{
		"short",                  // below the 8 character minimum
		strings.Repeat("a", 129), // above the 128 character maximum
		"req 0007 with spaces",   // space
		"req-0007-ünïcode",       // non-ASCII
		"req-0007/../escape",     // slash
		"req-0007?query=1",       // query characters
		"req-0007\x00nul",        // control character
	} {
		_, _, err := svc.CreateTaskWithReplay(context.Background(), idemTestUserID, idemTestInput(key))
		requireAppErrorReason(t, err, 400, "IDEMPOTENCY_KEY_INVALID")
		_, _, err = svc.FindTaskByClientRequestID(context.Background(), idemTestUserID, key)
		requireAppErrorReason(t, err, 400, "IDEMPOTENCY_KEY_INVALID")
	}
	require.Zero(t, repo.inserts)

	for _, key := range []string{"12345678", strings.Repeat("a", 128), "550e8400-e29b-41d4-a716-446655440000", "studio:req_1.v2"} {
		got, err := NormalizeImageCreatorClientRequestID("  " + key + " ")
		require.NoError(t, err)
		require.Equal(t, key, got)
	}
	got, err := NormalizeImageCreatorClientRequestID("   ")
	require.NoError(t, err)
	require.Empty(t, got, "a blank header means no key")
}

func TestImageCreatorCreateTask_ReferenceImageIsPartOfTheInsertedRow(t *testing.T) {
	repo := &idemTestRepo{}
	svc, dir := newIdemTestService(t, repo)
	input := idemTestInput("req-0008-reference")
	input.ReferenceImage = idemTestPNG(8)
	input.ReferenceImageMimeType = "image/png"
	input.ReferenceImageFilename = "ref.png"

	task, _, err := svc.CreateTaskWithReplay(context.Background(), idemTestUserID, input)
	require.NoError(t, err)
	rows := repo.snapshot()
	require.Len(t, rows, 1)
	insertedWithPath := rows[0].ReferenceImagePath
	require.NotEmpty(t, insertedWithPath, "the row must be claimable only together with its reference")
	require.Equal(t, task.ReferenceImagePath, insertedWithPath)
	require.Zero(t, repo.refUpdates, "no follow-up reference UPDATE may be needed")
	data, err := os.ReadFile(insertedWithPath)
	require.NoError(t, err)
	require.Equal(t, input.ReferenceImage, data)

	// A worker claiming the task sees the reference path.
	claimed, err := repo.ClaimNextPendingTask(context.Background(), time.Minute)
	require.NoError(t, err)
	require.Equal(t, insertedWithPath, claimed.ReferenceImagePath)

	// Same-key retries never store another reference copy.
	for i := 0; i < 3; i++ {
		_, replayed, err := svc.CreateTaskWithReplay(context.Background(), idemTestUserID, input)
		require.NoError(t, err)
		require.True(t, replayed)
	}
	require.Len(t, referenceFiles(t, dir), 1)
}

func TestImageCreatorCreateTask_ReferenceStorageFailureLeavesNoTask(t *testing.T) {
	repo := &idemTestRepo{}
	svc, dir := newIdemTestService(t, repo)
	// Occupy the refs directory path with a regular file so the reference
	// cannot be stored.
	userDir := filepath.Join(dir, fmt.Sprint(idemTestUserID))
	require.NoError(t, os.MkdirAll(userDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(userDir, "refs"), []byte("x"), 0o600))
	input := idemTestInput("req-0009-storage-failure")
	input.ReferenceImage = idemTestPNG(9)
	input.ReferenceImageMimeType = "image/png"

	_, _, err := svc.CreateTaskWithReplay(context.Background(), idemTestUserID, input)
	require.Error(t, err)
	require.Empty(t, repo.snapshot(), "a task must never exist without the reference it was submitted with")
	claimed, err := repo.ClaimNextPendingTask(context.Background(), time.Minute)
	require.NoError(t, err)
	require.Nil(t, claimed)

	// Once storage recovers the same key creates exactly one task.
	require.NoError(t, os.Remove(filepath.Join(userDir, "refs")))
	task, replayed, err := svc.CreateTaskWithReplay(context.Background(), idemTestUserID, input)
	require.NoError(t, err)
	require.False(t, replayed)
	require.NotEmpty(t, task.ReferenceImagePath)
	require.Equal(t, 1, repo.inserts)
}

func TestImageCreatorCreateTask_InsertFailureRemovesStoredReference(t *testing.T) {
	repo := &idemTestRepo{insertErr: errors.New("db unavailable")}
	svc, dir := newIdemTestService(t, repo)
	input := idemTestInput("")
	input.ReferenceImage = idemTestPNG(10)
	input.ReferenceImageMimeType = "image/png"

	_, err := svc.CreateTask(context.Background(), idemTestUserID, input)
	require.Error(t, err)
	require.Empty(t, repo.snapshot())
	require.Empty(t, referenceFiles(t, dir))
}

func TestImageCreatorCreateTask_CommitUnknownKeepsReferenceForPossiblyCommittedRow(t *testing.T) {
	repo := &idemTestRepo{commitUnknown: true}
	svc, dir := newIdemTestService(t, repo)
	input := idemTestInput("req-0011-commit-unknown")
	input.ReferenceImage = idemTestPNG(11)
	input.ReferenceImageMimeType = "image/png"

	_, _, err := svc.CreateTaskWithReplay(context.Background(), idemTestUserID, input)
	require.ErrorIs(t, err, ErrImageCreatorTaskCommitUnknown)
	files := referenceFiles(t, dir)
	require.Len(t, files, 1, "the row may be durable, so its reference must not be deleted")

	// The row was in fact committed; the retry recovers it instead of
	// creating a second task, and the reference is still readable.
	repo.commitUnknown = false
	task, replayed, err := svc.CreateTaskWithReplay(context.Background(), idemTestUserID, input)
	require.NoError(t, err)
	require.True(t, replayed)
	require.Equal(t, files[0], task.ReferenceImagePath)
	require.Equal(t, 1, repo.inserts)
}
