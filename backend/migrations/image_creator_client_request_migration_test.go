package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestImageCreatorClientRequestColumnsMigration(t *testing.T) {
	content, err := FS.ReadFile("432_image_creator_task_client_request_id.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS client_request_id VARCHAR(128)")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS request_fingerprint VARCHAR(64)")
	require.Contains(t, sql, "CHECK (client_request_id IS NULL OR client_request_id ~ '^[A-Za-z0-9._:-]{8,128}$')")
	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY", "concurrent index builds belong in a _notx migration")
}

func TestImageCreatorClientRequestUniqueIndexMigration(t *testing.T) {
	content, err := FS.ReadFile("433_image_creator_task_client_request_unique_notx.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_image_creator_tasks_user_client_request")
	require.Contains(t, sql, "ON image_creator_tasks (user_id, client_request_id)")
	// Unkeyed legacy submissions must stay unconstrained.
	require.Contains(t, sql, "WHERE client_request_id IS NOT NULL")
}
