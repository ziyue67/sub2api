package repository

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"testing/fstest"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func newImageCreatorRepoMock(t *testing.T) (*imageCreatorRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return &imageCreatorRepository{sql: db, db: db}, mock
}

func keyedImageCreatorTask() *service.ImageCreatorTask {
	return &service.ImageCreatorTask{
		UserID:                 42,
		APIKeyID:               7,
		Status:                 service.ImageCreatorTaskStatusPending,
		Model:                  "gpt-image-2",
		Prompt:                 "a lighthouse",
		Size:                   "1024x1024",
		Quality:                "high",
		OutputFormat:           "png",
		Background:             "auto",
		Count:                  1,
		ExpiresAt:              time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC),
		ReferenceImagePath:     "/data/42/refs/req-abc-reference.png",
		ReferenceImageMimeType: "image/png",
		ReferenceImageFilename: "ref.png",
		ClientRequestID:        "req-0001-sqlmock",
		RequestFingerprint:     "f0f0",
	}
}

func TestImageCreatorRepoCreateTask_KeyedInsertCarriesReferenceAndKeyInOneStatement(t *testing.T) {
	repo, mock := newImageCreatorRepoMock(t)
	task := keyedImageCreatorTask()
	created := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1\)`).WithArgs(task.UserID).WillReturnResult(sqlmock.NewResult(0, 0))
	// The duplicate check runs under the per-user lock and before the
	// active-limit insert.
	mock.ExpectQuery(`SELECT id FROM image_creator_tasks\s+WHERE user_id = \$1 AND client_request_id = \$2`).
		WithArgs(task.UserID, task.ClientRequestID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`INSERT INTO image_creator_tasks \(\s+user_id, api_key_id, status, model, prompt, size, quality,\s+output_format, background, image_count, expires_at,\s+reference_image_path, reference_image_mime_type, reference_image_filename,\s+client_request_id, request_fingerprint\s+\)`).
		WithArgs(task.UserID, task.APIKeyID, task.Status, task.Model, task.Prompt, task.Size, task.Quality,
			task.OutputFormat, task.Background, task.Count, task.ExpiresAt,
			service.ImageCreatorTaskStatusPending, service.ImageCreatorTaskStatusRunning, 2,
			task.ReferenceImagePath, task.ReferenceImageMimeType, task.ReferenceImageFilename,
			task.ClientRequestID, task.RequestFingerprint).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(91), created, created))
	mock.ExpectCommit()

	require.NoError(t, repo.CreateTask(context.Background(), task, 2))
	require.Equal(t, int64(91), task.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestImageCreatorRepoCreateTask_ExistingKeyUnderLockSkipsInsert(t *testing.T) {
	repo, mock := newImageCreatorRepoMock(t)
	task := keyedImageCreatorTask()

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1\)`).WithArgs(task.UserID).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT id FROM image_creator_tasks`).
		WithArgs(task.UserID, task.ClientRequestID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(90)))
	mock.ExpectRollback()

	err := repo.CreateTask(context.Background(), task, 2)
	require.ErrorIs(t, err, service.ErrImageCreatorClientRequestExists)
	require.Zero(t, task.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestImageCreatorRepoCreateTask_UniqueKeyViolationMapsToClientRequestExists(t *testing.T) {
	repo, mock := newImageCreatorRepoMock(t)
	task := keyedImageCreatorTask()

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1\)`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT id FROM image_creator_tasks`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`INSERT INTO image_creator_tasks`).
		WillReturnError(&pq.Error{Code: "23505", Constraint: imageCreatorClientRequestUniqueConstraint})
	mock.ExpectRollback()

	err := repo.CreateTask(context.Background(), task, 2)
	require.ErrorIs(t, err, service.ErrImageCreatorClientRequestExists)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestImageCreatorRepoCreateTask_CommitFailureIsReportedAsUnknownOutcome(t *testing.T) {
	repo, mock := newImageCreatorRepoMock(t)
	task := keyedImageCreatorTask()
	created := time.Now()

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1\)`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT id FROM image_creator_tasks`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`INSERT INTO image_creator_tasks`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(5), created, created))
	mock.ExpectCommit().WillReturnError(errors.New("connection reset by peer"))

	err := repo.CreateTask(context.Background(), task, 2)
	require.ErrorIs(t, err, service.ErrImageCreatorTaskCommitUnknown)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestImageCreatorRepoCreateTask_UnkeyedRequestKeepsLegacyStatementAndLimitMapping(t *testing.T) {
	repo, mock := newImageCreatorRepoMock(t)
	task := keyedImageCreatorTask()
	task.ClientRequestID = ""
	task.RequestFingerprint = ""
	task.ReferenceImagePath = ""
	task.ReferenceImageMimeType = ""
	task.ReferenceImageFilename = ""

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1\)`).WillReturnResult(sqlmock.NewResult(0, 0))
	// No duplicate lookup without a key; NULL key and fingerprint are stored.
	mock.ExpectQuery(`INSERT INTO image_creator_tasks`).
		WithArgs(task.UserID, task.APIKeyID, task.Status, task.Model, task.Prompt, task.Size, task.Quality,
			task.OutputFormat, task.Background, task.Count, task.ExpiresAt,
			service.ImageCreatorTaskStatusPending, service.ImageCreatorTaskStatusRunning, 1,
			nil, nil, nil, nil, nil).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}))
	mock.ExpectRollback()

	err := repo.CreateTask(context.Background(), task, 1)
	require.ErrorIs(t, err, service.ErrImageCreatorActiveTaskExists)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestImageCreatorRepoGetTaskForUserByClientRequestID_ScopesByOwner(t *testing.T) {
	repo, mock := newImageCreatorRepoMock(t)

	mock.ExpectQuery(`FROM image_creator_tasks\s+WHERE user_id = \$1 AND client_request_id = \$2`).
		WithArgs(int64(42), "req-0002-lookup").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	_, err := repo.GetTaskForUserByClientRequestID(context.Background(), 42, "req-0002-lookup")
	require.ErrorIs(t, err, service.ErrImageCreatorTaskNotFound)

	created := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	columns := []string{"id", "user_id", "api_key_id", "status", "model", "prompt", "size", "quality",
		"output_format", "background", "image_count", "reference_image_path", "reference_image_mime_type",
		"reference_image_filename", "error_message", "started_at", "completed_at", "expires_at", "created_at",
		"updated_at", "client_request_id", "request_fingerprint"}
	mock.ExpectQuery(`FROM image_creator_tasks\s+WHERE user_id = \$1 AND client_request_id = \$2`).
		WithArgs(int64(42), "req-0002-lookup").
		WillReturnRows(sqlmock.NewRows(columns).AddRow(int64(9), int64(42), int64(7), "running", "gpt-image-2", "p", "", "",
			"png", "", 1, nil, nil, nil, nil, created, nil, created.Add(time.Hour), created, created, "req-0002-lookup", "f0f0"))
	mock.ExpectQuery(`FROM image_creator_images`).WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	task, err := repo.GetTaskForUserByClientRequestID(context.Background(), 42, "req-0002-lookup")
	require.NoError(t, err)
	require.Equal(t, int64(9), task.ID)
	require.Equal(t, "req-0002-lookup", task.ClientRequestID)
	require.Equal(t, "f0f0", task.RequestFingerprint)

	_, err = repo.GetTaskForUserByClientRequestID(context.Background(), 0, "req-0002-lookup")
	require.ErrorIs(t, err, service.ErrImageCreatorTaskNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyMigrationsFS_ImageCreatorClientRequestUniqueIndexDropsInvalidIndexBeforeRetry(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	prepareMigrationsBootstrapExpectations(mock)
	mock.ExpectQuery("SELECT checksum FROM schema_migrations WHERE filename = \\$1").
		WithArgs(imageCreatorClientRequestUniqueMigration).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("SELECT EXISTS \\(").
		WithArgs(imageCreatorClientRequestUniqueIndex).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec("DROP INDEX CONCURRENTLY IF EXISTS idx_image_creator_tasks_user_client_request").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_image_creator_tasks_user_client_request").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO schema_migrations \\(filename, checksum\\) VALUES \\(\\$1, \\$2\\)").
		WithArgs(imageCreatorClientRequestUniqueMigration, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("SELECT pg_advisory_unlock\\(\\$1\\)").
		WithArgs(migrationsAdvisoryLockID).
		WillReturnResult(sqlmock.NewResult(0, 1))

	fsys := fstest.MapFS{
		imageCreatorClientRequestUniqueMigration: &fstest.MapFile{
			Data: []byte(`
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_image_creator_tasks_user_client_request
    ON image_creator_tasks (user_id, client_request_id)
    WHERE client_request_id IS NOT NULL;
`),
		},
	}

	require.NoError(t, applyMigrationsFS(context.Background(), db, fsys))
	require.NoError(t, mock.ExpectationsWereMet())
}
