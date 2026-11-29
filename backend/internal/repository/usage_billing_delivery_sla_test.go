//go:build unit

package repository

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type usageBillingSLAPayloadCapture struct {
	raw string
}

func (c *usageBillingSLAPayloadCapture) Match(value driver.Value) bool {
	raw, ok := value.(string)
	if ok {
		c.raw = raw
	}
	return ok
}

func TestUsageBillingDeliveryStageReplayPreservesSLAExclusion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		excluded bool
		legacy   bool
		want     bool
	}{
		{name: "excluded", excluded: true, want: true},
		{name: "included", excluded: false, want: false},
		{name: "legacy_missing_sidecar", excluded: true, legacy: true, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			ctx := context.Background()
			cmd := service.UsageBillingCommand{RequestID: "sla-" + tc.name, APIKeyID: 2, UserID: 1, AccountID: 3}
			cmd.Normalize()
			frozenCommand := cmd
			frozenProcurement := service.ProcurementCostSnapshot{
				Version: 1, AccountType: service.AccountTypeAPIKey, Provider: "staged-provider", TargetPlatform: "openai", Basis: "token",
			}
			usage := service.UsageLog{
				RequestID: cmd.RequestID, APIKeyID: cmd.APIKeyID, UserID: cmd.UserID, AccountID: cmd.AccountID,
				Model: "staged-model", CreatedAt: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC),
				SLAExcluded: tc.excluded, ProcurementCostSnapshot: &frozenProcurement,
			}
			publicJSON, err := json.Marshal(usage)
			require.NoError(t, err)
			require.NotContains(t, string(publicJSON), "sla_excluded")
			require.NotContains(t, string(publicJSON), "SLAExcluded")
			commandJSON, err := json.Marshal(cmd)
			require.NoError(t, err)

			// Capture the payload written by the real stage method; a separate
			// repository below has only these persisted bytes after a restart.
			capture := &usageBillingSLAPayloadCapture{}
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO usage_billing_events").
				WithArgs(cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint, capture, usage.CreatedAt).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT schema_version=1 AND request_fingerprint").
				WithArgs(cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint, string(commandJSON)).
				WillReturnRows(sqlmock.NewRows([]string{"same"}).AddRow(true))
			mock.ExpectCommit()
			created, err := (&usageBillingRepository{db: db}).StageUsageBillingForReceipt(ctx, &cmd, &usage)
			require.NoError(t, err)
			require.True(t, created)

			var envelope map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(capture.raw), &envelope))
			require.Contains(t, envelope, "sla_excluded")
			var stagedExclusion bool
			require.NoError(t, json.Unmarshal(envelope["sla_excluded"], &stagedExclusion))
			require.Equal(t, tc.excluded, stagedExclusion)
			var publicUsage map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(envelope["usage"], &publicUsage))
			require.NotContains(t, publicUsage, "sla_excluded")
			require.NotContains(t, publicUsage, "SLAExcluded")
			payload := []byte(capture.raw)
			if tc.legacy {
				// Pre-sidecar journals serialized only UsageBillingEvent; the
				// excluded flag was absent and must keep its historical false.
				delete(envelope, "sla_excluded")
				payload, err = json.Marshal(envelope)
				require.NoError(t, err)
			}

			// Later in-memory observations cannot replace the staged snapshot.
			usage.SLAExcluded = !tc.excluded
			usage.Model = "later-model"
			usage.ProcurementCostSnapshot = &service.ProcurementCostSnapshot{Version: 99, Provider: "later-provider"}
			key := service.UsageBillingEventKey{RequestID: cmd.RequestID, APIKeyID: cmd.APIKeyID}

			// Exercise the real batch row reader as well as single replay. A
			// different decoder here would silently lose true exclusions again.
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT e.request_id,e.api_key_id,e.schema_version").
				WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
				WillReturnRows(sqlmock.NewRows([]string{"request_id", "api_key_id", "schema_version", "payload", "state", "result", "request_fingerprint"}).
					AddRow(key.RequestID, key.APIKeyID, 1, payload, "pending", nil, cmd.RequestFingerprint))
			mock.ExpectRollback()
			batchTx, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = batchTx.Rollback() }()
			batchRows, err := readStagedBillingRows(ctx, batchTx, "1", []service.UsageBillingEventKey{key})
			require.NoError(t, err)
			require.Contains(t, batchRows, key)
			require.Equal(t, tc.want, batchRows[key].recovered.Event.Usage.SLAExcluded)
			require.Equal(t, frozenCommand, batchRows[key].recovered.Event.Command)
			require.Equal(t, &frozenProcurement, batchRows[key].recovered.Event.Usage.ProcurementCostSnapshot)
			require.NoError(t, batchTx.Rollback())

			mock.ExpectQuery("SELECT COALESCE").WithArgs(key.RequestID, key.APIKeyID).
				WillReturnRows(sqlmock.NewRows([]string{"owner"}).AddRow("1"))
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT schema_version,payload,state,result,request_fingerprint").
				WithArgs(key.RequestID, key.APIKeyID).
				WillReturnRows(sqlmock.NewRows([]string{"schema_version", "payload", "state", "result", "request_fingerprint"}).
					AddRow(1, payload, "pending", nil, cmd.RequestFingerprint))
			mock.ExpectQuery("INSERT INTO usage_billing_dedup").WithArgs(key.RequestID, key.APIKeyID, cmd.RequestFingerprint).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
			mock.ExpectQuery("SELECT request_fingerprint.*FROM usage_billing_dedup_archive").WithArgs(key.RequestID, key.APIKeyID).
				WillReturnRows(sqlmock.NewRows([]string{"request_fingerprint"}))
			mock.ExpectQuery("SELECT EXISTS.*FROM usage_logs").WithArgs(key.RequestID, key.APIKeyID).
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			insertArgs := make([]driver.Value, len(usageLogInsertArgTypes))
			for i := range insertArgs {
				insertArgs[i] = sqlmock.AnyArg()
			}
			insertArgs[usageInsertColumnIndex(t, "sla_excluded")] = tc.want
			mock.ExpectExec("INSERT INTO usage_logs").WithArgs(insertArgs...).WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectExec("UPDATE usage_billing_events SET state='applied'").
				WithArgs(key.RequestID, key.APIKeyID, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			fresh := &usageBillingRepository{db: db}
			recovered, err := fresh.ApplyStagedUsageBilling(ctx, key)
			require.NoError(t, err)
			require.True(t, recovered.Result.Applied)
			require.True(t, recovered.Settled)
			require.True(t, recovered.NeedsCache)
			require.Equal(t, tc.want, recovered.Event.Usage.SLAExcluded)
			require.Equal(t, "staged-model", recovered.Event.Usage.Model)
			require.Equal(t, frozenCommand, recovered.Event.Command)
			require.Equal(t, &frozenProcurement, recovered.Event.Usage.ProcurementCostSnapshot)

			// A completed receipt must restore the same metadata without a
			// second canonical INSERT or a second settlement claim.
			mock.ExpectExec("UPDATE usage_billing_events SET state='complete'").WithArgs(key.RequestID, key.APIKeyID).
				WillReturnResult(sqlmock.NewResult(0, 1))
			require.NoError(t, fresh.AcknowledgeUsageBillingCache(ctx, key))
			mock.ExpectQuery("SELECT COALESCE").WithArgs(key.RequestID, key.APIKeyID).
				WillReturnRows(sqlmock.NewRows([]string{"owner"}).AddRow("1"))
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT schema_version,payload,state,result,request_fingerprint").
				WithArgs(key.RequestID, key.APIKeyID).
				WillReturnRows(sqlmock.NewRows([]string{"schema_version", "payload", "state", "result", "request_fingerprint"}).
					AddRow(1, payload, "complete", `{"Applied":true}`, cmd.RequestFingerprint))
			mock.ExpectRollback()
			replay, err := (&usageBillingRepository{db: db}).ApplyStagedUsageBilling(ctx, key)
			require.NoError(t, err)
			require.False(t, replay.Result.Applied)
			require.True(t, replay.Settled)
			require.False(t, replay.NeedsCache)
			require.Equal(t, tc.want, replay.Event.Usage.SLAExcluded)
			require.Equal(t, frozenCommand, replay.Event.Command)
			require.Equal(t, &frozenProcurement, replay.Event.Usage.ProcurementCostSnapshot)
			require.NoError(t, mock.ExpectationsWereMet(), "replay must retain the staged SLA flag and settle only once")
		})
	}
}
