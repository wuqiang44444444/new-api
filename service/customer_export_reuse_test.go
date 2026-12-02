package service

import (
	"context"
	"encoding/csv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The storage boundary can change a real source row during generation, without
// mocking the revision proof or the submission/worker path being protected.
type changingStatementExportStore struct {
	*stubExportStore
	change func() error
}

func (s *changingStatementExportStore) ExportPutFile(ctx context.Context, key, mime, path string, size int64) error {
	if err := s.stubExportStore.ExportPutFile(ctx, key, mime, path, size); err != nil {
		return err
	}
	return s.change()
}

func TestCustomerStatementExportWorkerReuse(t *testing.T) {
	for _, jobType := range []string{model.CustomerExportJobTypeStatementSummary, model.CustomerExportJobTypeStatementDetails} {
		t.Run(jobType, func(t *testing.T) {
			db := setupVersionServiceTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
			store := setupCustomerExportServiceTest(t)
			require.NoError(t, model.InitBillingStatementSourceTracking())
			const start = int64(1785513600)
			log := model.Log{UserId: 42, TokenId: 7, TokenName: "key", ModelName: "test-model", Type: model.LogTypeConsume, CreatedAt: start + 100, Quota: 100, PromptTokens: 10, RequestId: "req-export", Other: `{"group_ratio":0.5}`}
			require.NoError(t, db.Create(&log).Error)
			publishBillingExportTestDay(t, start)
			request := CustomerExportRequest{JobType: jobType, StartTimestamp: start, EndTimestamp: start + 31*86400, Language: "en"}
			job, err := SubmitCustomerExportJob(42, 42, request)
			require.NoError(t, err)
			active, err := SubmitCustomerExportJob(42, 42, request)
			require.NoError(t, err)
			assert.Equal(t, job.JobID, active.JobID)
			claimed, err := model.ClaimNextQueuedCustomerExportJob("reuse-worker", common.GetTimestamp()+120, 1800)
			require.NoError(t, err)
			pressure := &customerExportPressureTracker{statementPolicy: customerStatementExportPolicy{
				beforeBatch: func(context.Context) error { return nil }, partRows: 50_000,
			}}
			runCustomerExportJob(context.Background(), claimed, "reuse-worker", pressure)
			finished, err := model.GetCustomerExportJob(job.JobID)
			require.NoError(t, err)
			require.Equal(t, model.CustomerExportJobStatusSucceeded, finished.Status)
			require.NotNil(t, finished.DecodeArtifact())
			assert.NotEmpty(t, finished.DecodeArtifact().SourceVersion)
			artifact := finished.DecodeArtifact()
			require.Len(t, artifact.Files, 1)
			csvRows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(store.uploaded[artifact.Files[0].ObjectKey]), customerExportCsvBOM))).ReadAll()
			require.NoError(t, err)
			require.Len(t, csvRows, 2)
			if jobType == model.CustomerExportJobTypeStatementSummary {
				assert.Equal(t, "statement-summary.csv", artifact.Files[0].FileName)
				values := reconciliationTestCells(t, billingUnitPriceColumns(customerSummaryColumns, billingUnitPriceExportFieldVersion), csvRows[1])
				assert.Equal(t, "test-model", values["model"])
				assert.NotContains(t, values, "request_id")
				assert.Empty(t, values["discount_amount"])
				assert.Contains(t, values["notes"], "部分覆盖")
			} else {
				assert.Contains(t, artifact.Files[0].FileName, "-partial.csv")
				values := reconciliationTestCells(t, customerStatementDetailColumnsWithUnitPrice, csvRows[1])
				assert.Equal(t, "req-export", values["request_id"])
				assert.Empty(t, values["final_ratio"])
				assert.Empty(t, values["original_amount"])
			}

			reused, err := SubmitCustomerExportJob(42, 42, request)
			require.NoError(t, err)
			assert.Equal(t, job.JobID, reused.JobID)
			var count int64
			require.NoError(t, db.Model(&model.CustomerExportJob{}).Count(&count).Error)
			assert.EqualValues(t, 1, count)

			require.NoError(t, db.Model(&model.Log{}).Where("id = ?", log.Id).Update("quota", 200).Error)
			stillPublished, err := SubmitCustomerExportJob(42, 42, request)
			require.NoError(t, err)
			assert.Equal(t, job.JobID, stillPublished.JobID)
			// An in-place mutation cannot publish. Restore the fixture's
			// original event and add a late independent funding event.
			require.Error(t, model.BuildBillingReportDay(context.Background(), start, "export-fixture", "runner", nil, nil))
			require.NoError(t, db.Model(&model.Log{}).Where("id = ?", log.Id).Update("quota", 100).Error)
			require.NoError(t, db.Create(&model.Log{UserId: 42, TokenId: 7, ModelName: "test-model", Type: model.LogTypeRefund,
				CreatedAt: start + 110, Quota: 10, RequestId: "late-refund", Other: `{"group_ratio":0.5}`}).Error)
			require.NoError(t, model.BuildBillingReportDay(context.Background(), start, "export-fixture", "runner", nil, nil))
			next, err := SubmitCustomerExportJob(42, 42, request)
			require.NoError(t, err)
			assert.NotEqual(t, job.JobID, next.JobID)
			customerExportStoreOverride = &changingStatementExportStore{store, func() error {
				return db.Model(&model.Log{}).Where("id = ?", log.Id).Update("quota", 300).Error
			}}
			claimed, err = model.ClaimNextQueuedCustomerExportJob("reuse-worker", common.GetTimestamp()+120, 1800)
			require.NoError(t, err)
			runCustomerExportJob(context.Background(), claimed, "reuse-worker", pressure)
			changedDuringGeneration, err := model.GetCustomerExportJob(next.JobID)
			require.NoError(t, err)
			require.Equal(t, model.CustomerExportJobStatusSucceeded, changedDuringGeneration.Status)
			assert.NotEmpty(t, changedDuringGeneration.DecodeArtifact().SourceVersion)
			third, err := SubmitCustomerExportJob(42, 42, request)
			require.NoError(t, err)
			assert.Equal(t, next.JobID, third.JobID, "an unpublished source update cannot invalidate an export bound to a frozen version")
		})
	}
}
