//go:build integration

package repository

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type imageCreatorIntegrationAPIKeys struct{ userID int64 }

func (k imageCreatorIntegrationAPIKeys) GetByID(_ context.Context, id int64) (*service.APIKey, error) {
	return &service.APIKey{
		ID:     id,
		UserID: k.userID,
		Key:    "sk-integration",
		Status: service.StatusAPIKeyActive,
		Group:  &service.Group{Platform: service.PlatformOpenAI, AllowImageGeneration: true},
	}, nil
}

func TestImageCreatorClientRequestIdempotencyAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	user := mustCreateUser(t, integrationEntClient, &service.User{Email: "image-idem-" + uuid.NewString() + "@test.invalid"})
	key := mustCreateApiKey(t, integrationEntClient, &service.APIKey{UserID: user.ID, Key: "sk-image-idem-" + uuid.NewString(), Name: "image idem"})
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM image_creator_tasks WHERE user_id = $1", user.ID)
	})

	// The migrations produced a valid partial unique index and a key CHECK.
	var valid bool
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT indisvalid FROM pg_index WHERE indexrelid = $1::regclass", imageCreatorClientRequestUniqueIndex).Scan(&valid))
	require.True(t, valid)

	storageDir := t.TempDir()
	repo := NewImageCreatorRepository(integrationDB)
	svc := service.NewImageCreatorServiceWithDeps(repo, imageCreatorIntegrationAPIKeys{userID: user.ID}, nil, service.ImageCreatorServiceOptions{
		StorageDir:           storageDir,
		StorageBackend:       "local",
		DisableAsyncOnCreate: true,
	})
	input := service.ImageCreatorCreateTaskInput{
		APIKeyID:               key.ID,
		Model:                  "gpt-image-2",
		Prompt:                 "integration lighthouse",
		Size:                   "1024x1024",
		Count:                  1,
		OutputFormat:           "png",
		ReferenceImage:         append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 32)...),
		ReferenceImageMimeType: "image/png",
		ClientRequestID:        "it-" + uuid.NewString(),
	}

	// Concurrent same-key submissions create exactly one row and keep one
	// reference file.
	const workers = 16
	ids := make([]int64, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			task, _, err := svc.CreateTaskWithReplay(ctx, user.ID, input)
			errs[i] = err
			if task != nil {
				ids[i] = task.ID
			}
		}(i)
	}
	close(start)
	wg.Wait()
	for i := range ids {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i])
	}
	var rows int
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM image_creator_tasks WHERE user_id = $1 AND client_request_id = $2", user.ID, input.ClientRequestID).Scan(&rows))
	require.Equal(t, 1, rows)
	refs, err := filepath.Glob(filepath.Join(storageDir, strconv.FormatInt(user.ID, 10), "refs", "*"))
	require.NoError(t, err)
	require.Len(t, refs, 1)

	// The persisted row is claimable only with its reference path.
	var refPath string
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT COALESCE(reference_image_path, '') FROM image_creator_tasks WHERE id = $1", ids[0]).Scan(&refPath))
	require.Equal(t, refs[0], refPath)
	_, err = os.Stat(refPath)
	require.NoError(t, err)

	// Lost-response retry returns the original task.
	again, replayed, err := svc.CreateTaskWithReplay(ctx, user.ID, input)
	require.NoError(t, err)
	require.True(t, replayed)
	require.Equal(t, ids[0], again.ID)

	// Same key, different content: explicit conflict.
	changed := input
	changed.Prompt = "integration lighthouse at night"
	_, _, err = svc.CreateTaskWithReplay(ctx, user.ID, changed)
	var appErr *infraerrors.ApplicationError
	require.True(t, errors.As(err, &appErr))
	require.Equal(t, "IDEMPOTENCY_KEY_CONFLICT", appErr.Reason)

	// The key resolves only for its owner.
	other := mustCreateUser(t, integrationEntClient, &service.User{Email: "image-idem-other-" + uuid.NewString() + "@test.invalid"})
	_, found, err := svc.FindTaskByClientRequestID(ctx, other.ID, input.ClientRequestID)
	require.NoError(t, err)
	require.False(t, found)
	task, found, err := svc.FindTaskByClientRequestID(ctx, user.ID, input.ClientRequestID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, ids[0], task.ID)

	// The database itself rejects a duplicate key, an invalid key and allows
	// any number of unkeyed rows.
	insert := `INSERT INTO image_creator_tasks (user_id, api_key_id, status, prompt, expires_at, client_request_id)
		VALUES ($1, $2, 'succeeded', 'direct', $3, $4)`
	expires := time.Now().Add(time.Hour)
	_, err = integrationDB.ExecContext(ctx, insert, user.ID, key.ID, expires, input.ClientRequestID)
	var pgErr *pq.Error
	require.True(t, errors.As(err, &pgErr))
	require.Equal(t, pq.ErrorCode("23505"), pgErr.Code)
	require.Equal(t, imageCreatorClientRequestUniqueConstraint, pgErr.Constraint)
	_, err = integrationDB.ExecContext(ctx, insert, user.ID, key.ID, expires, "bad key")
	require.True(t, errors.As(err, &pgErr))
	require.Equal(t, pq.ErrorCode("23514"), pgErr.Code)
	for i := 0; i < 2; i++ {
		_, err = integrationDB.ExecContext(ctx, insert, user.ID, key.ID, expires, nil)
		require.NoError(t, err)
	}
	// The same key is free for a different user.
	otherKey := mustCreateApiKey(t, integrationEntClient, &service.APIKey{UserID: other.ID, Key: "sk-image-idem-" + uuid.NewString(), Name: "other"})
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM image_creator_tasks WHERE user_id = $1", other.ID)
	})
	_, err = integrationDB.ExecContext(ctx, insert, other.ID, otherKey.ID, expires, input.ClientRequestID)
	require.NoError(t, err)
}

func TestImageCreatorClientRequestIndexRetryRebuildsInvalidRemnant(t *testing.T) {
	ctx := context.Background()
	var originalOID int64
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT indexrelid FROM pg_index WHERE indexrelid=$1::regclass", imageCreatorClientRequestUniqueIndex).Scan(&originalOID))
	// Reproduce the catalog state an interrupted CREATE UNIQUE INDEX
	// CONCURRENTLY leaves behind in this disposable test database.
	_, err := integrationDB.ExecContext(ctx, "UPDATE pg_index SET indisvalid=false WHERE indexrelid=$1::oid", originalOID)
	require.NoError(t, err)
	invalid, err := indexIsInvalid(ctx, integrationDB, imageCreatorClientRequestUniqueIndex)
	require.NoError(t, err)
	require.True(t, invalid)
	_, err = integrationDB.ExecContext(ctx, "DELETE FROM schema_migrations WHERE filename=$1", imageCreatorClientRequestUniqueMigration)
	require.NoError(t, err)

	migration, err := migrations.FS.ReadFile(imageCreatorClientRequestUniqueMigration)
	require.NoError(t, err)
	require.NoError(t, applyMigrationsFS(ctx, integrationDB, fstest.MapFS{
		imageCreatorClientRequestUniqueMigration: &fstest.MapFile{Data: migration},
	}))

	var rebuiltOID int64
	var valid, unique bool
	var predicate string
	require.NoError(t, integrationDB.QueryRowContext(ctx, `
		SELECT indexrelid, indisvalid, indisunique, pg_get_expr(indpred, indrelid)
		FROM pg_index WHERE indexrelid=$1::regclass`, imageCreatorClientRequestUniqueIndex).Scan(&rebuiltOID, &valid, &unique, &predicate))
	require.True(t, valid, "retry must leave a usable index")
	require.True(t, unique)
	require.Contains(t, predicate, "client_request_id IS NOT NULL")
	require.NotEqual(t, originalOID, rebuiltOID, "IF NOT EXISTS must not keep the invalid remnant")
	var count int
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM schema_migrations WHERE filename=$1", imageCreatorClientRequestUniqueMigration).Scan(&count))
	require.Equal(t, 1, count)
}
