package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type versionedStatementFixture struct {
	*stubExportStore
	statementVersionedStore
}

func (s versionedStatementFixture) openStatementObject(ctx context.Context, key string) (io.ReadCloser, string, error) {
	body, err := s.ExportOpenObject(ctx, key)
	return body, "verified-version", err
}

func (s versionedStatementFixture) headStatementVersion(_ context.Context, file model.CustomerExportArtifactFile) (bool, error) {
	return file.StorageVersion == "verified-version" && int64(len(s.uploaded[file.ObjectKey])) == file.SizeBytes, nil
}

func testCustomerStatementDelivery(t *testing.T, ctx context.Context, db *gorm.DB, day int64, dailyFields []string, policy customerStatementExportPolicy) {
	t.Helper()
	oldDB, oldStore := model.DB, customerExportStoreOverride
	store := &stubExportStore{uploaded: map[string][]byte{}}
	model.DB, customerExportStoreOverride = db, versionedStatementFixture{stubExportStore: store}
	t.Cleanup(func() { model.DB, customerExportStoreOverride = oldDB, oldStore })
	require.NoError(t, db.Migrator().CreateTable(&model.SystemTask{}))
	for _, sql := range []string{
		"CREATE TABLE consumption_pricing_snapshots(id INTEGER, expression TEXT)",
		"CREATE TABLE consumption_identities(id INTEGER, business_key TEXT)",
		"CREATE TABLE consumption_names(id INTEGER, value TEXT)",
		"INSERT INTO consumption_names VALUES(1,'historical customer'),(2,'historical key'),(3,'sample-model'),(4,'token'),(5,'provider-model'),(6,'openai')",
	} {
		require.NoError(t, db.Exec(sql).Error)
	}
	expression := "p * 7,\nc * 5"
	require.NoError(t, db.Exec("INSERT INTO consumption_pricing_snapshots VALUES(1,?)", expression).Error)
	require.NoError(t, db.Exec("INSERT INTO consumption_identities VALUES(1,?), (2,?)", `["sync",1]`, `["sync",2]`).Error)
	fields := strings.Join(dailyFields, ",")
	fields = strings.Replace(fields, "2 AS customer_calls", "1 AS customer_calls", 1)
	query := func(identity, quota, original string, meter string) string {
		counters := strings.Replace(fields, "10 AS customer_cache_read_tokens", meter+" AS customer_cache_read_tokens", 1)
		upstream := []string{"5 AS provider_id", "6 AS protocol_id", "1767110402 AS upstream_finished_at", "0 AS test", "1 AS receipt_included", "1 AS upstream_calls", "0 AS paired_rows", "0 AS upstream_missing_usage"}
		for _, metric := range model.ConsumptionMetrics() {
			value := "NULL"
			if metric == "input" {
				value = "234"
			} else if metric == "read" {
				value = "0"
			}
			upstream = append(upstream, value+" AS upstream_"+strings.Replace(metric, "write_", "write", 1))
		}
		return "SELECT " + identity + " AS identity_id, " + quota + " AS final_quota, " + original +
			" AS original_quota, 0 AS waiting, 0 AS app_id, 8 AS token_id, 1 AS customer_name_id, 2 AS token_name_id," +
			"3 AS model_id,0 AS contract_id,0 AS contract_version,NULL AS group_ratio,NULL AS contract_ratio," +
			"1767110401 AS finished_at,1 AS pricing_snapshot_id," + counters + "," + strings.Join(upstream, ",")
	}
	require.NoError(t, db.Exec("CREATE VIEW consumption_details AS "+query("1", "80", "100", "10")+" UNION ALL "+query("2", "0", "0", "0")).Error)

	r := model.ScheduledConsumptionReader()
	filter := model.ConsumptionFilter{Start: day, End: day + 2*86400, View: "self", Group: "total"}
	preview, err := ReadConsumptionReport(ctx, r, 7, filter, common.GetTimestamp(), 1, 25, "")
	require.NoError(t, err)
	require.Len(t, preview.Rows, 1)
	require.NotNil(t, preview.Rows[0].Usage)
	options := model.CustomerStatementOptions{
		Coverage: "published", DetailColumns: []string{"price_expression", "cache_read", "cache_write_1h"},
		SummaryColumns: []string{"cache_read"},
	}
	_, err = SubmitCustomerStatement(ctx, 7, filter, "en", preview.Snapshot, model.CustomerStatementOptions{})
	require.ErrorIs(t, err, ErrCustomerExportInvalidRequest)
	job, err := SubmitCustomerStatement(ctx, 7, filter, "en", preview.Snapshot, options)
	require.NoError(t, err)
	require.Equal(t, model.CustomerExportJobStatusQueued, job.Status)
	// A newly published day after submission cannot enter the accepted selection.
	require.NoError(t, db.Exec("INSERT INTO consumption_days VALUES(?,0,?)", day+86400, common.GetTimestamp()).Error)
	claimed, err := model.ClaimConsumptionExport("statement-worker", common.GetTimestamp()+300, 0)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, job.JobID, claimed.JobID)
	policy.partRows = 1
	policy.diskBudget = func(context.Context, string) (int64, error) { return 3 * statementScopedPartBytes, nil }
	runCustomerExportJob(ctx, claimed, "statement-worker", &customerExportPressureTracker{statementPolicy: policy})
	result, err := model.GetCustomerExportJob(job.JobID)
	require.NoError(t, err)
	require.Equal(t, model.CustomerExportJobStatusSucceeded, result.Status, result.ErrorCode)
	artifact := result.DecodeArtifact()
	require.Len(t, artifact.Files, 3)
	require.Equal(t, int64(2), artifact.LineCount)
	require.Len(t, result.ToView().Report.StatementScope.Calendar, 2)
	// A statement with 18 bounded parts exceeds the old 512 MiB job limit,
	// but can still pass the new manifest check without reading their bodies.
	large := *artifact
	large.Files = slices.Clone(artifact.Files[:1])
	large.SizeBytes = large.Files[0].SizeBytes
	for i := 1; i <= 18; i++ {
		file := artifact.Files[1]
		file.FileName = fmt.Sprintf("details-part-%03d.csv.gz", i)
		file.ObjectKey = CustomerExportObjectNamespace + "/" + result.JobID + "/" + file.Sha256 + "-" + file.FileName
		file.SizeBytes = statementScopedPartBytes
		large.SizeBytes += file.SizeBytes
		large.Files = append(large.Files, file)
	}
	largeJob := *result
	large.SourceVersion = exportFileSeal(&largeJob, &large)
	raw, err := common.Marshal(large)
	require.NoError(t, err)
	largeJob.Artifact = string(raw)
	largeFilters, err := largeJob.DecodeFilters()
	require.NoError(t, err)
	require.Greater(t, large.SizeBytes, int64(customerExportTotalBytes))
	require.NoError(t, checkCustomerStatementArtifact(ctx, 7, &largeJob, &large, largeFilters))

	parseCSV := func(body []byte) [][]string {
		t.Helper()
		rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(body, []byte(customerExportCsvBOM)))).ReadAll()
		require.NoError(t, err)
		return rows
	}
	summary := parseCSV(store.uploaded[artifact.Files[0].ObjectKey])
	require.Len(t, summary, 3)
	assert.Equal(t, []string{"Level", "Customer ID", "Customer", "Start date", "End date", "Billing date", "Currency", "Amount due", "Rows", "Calls", "Missing charge rows", "Cache read"}, summary[0])
	assert.Equal(t, []string{"Period total", "7", "customer", model.ConsumptionDateText(day), model.ConsumptionDateText(day + 86400), "", "USD", "0.00016", "2", "2", "0", "10"}, summary[1])
	assert.Equal(t, model.ConsumptionDateText(day), summary[2][5])
	var detailRows int64
	for i, file := range artifact.Files[1:] {
		require.Equal(t, fmt.Sprintf("details-part-%03d.csv.gz", i+1), file.FileName)
		gz, err := gzip.NewReader(bytes.NewReader(store.uploaded[file.ObjectKey]))
		require.NoError(t, err)
		rows, err := csv.NewReader(gz).ReadAll()
		require.NoError(t, err)
		require.NoError(t, gz.Close())
		require.Len(t, rows, 2)
		detailRows += int64(len(rows) - 1)
		assert.Equal(t, []string{customerExportCsvBOM + "Billing date", "Event time", "Reference", "Model", "Key", "Billing mode", "Unit", "Currency", "Amount due", "Cache read", "Cache write 1h", "Price expression"}, rows[0])
		assert.Equal(t, model.ConsumptionDateText(day), rows[1][0])
		assert.Equal(t, "2025-12-31T00:00:01+08:00", rows[1][1])
		assert.NotEmpty(t, rows[1][2])
		assert.Equal(t, []string{"sample-model", "historical key"}, rows[1][3:5])
		assert.Equal(t, []string{"0.00016", "0"}[i], rows[1][8])
		assert.Equal(t, []string{"10", "0"}[i], rows[1][9])
		assert.Equal(t, "0", rows[1][10])
		assert.Equal(t, expression, rows[1][11])
	}
	assert.Equal(t, preview.Rows[0].Usage.Rows, detailRows)
	_, err = CustomerStatementDownloadFile(ctx, 8, result, 1)
	require.ErrorIs(t, err, model.ErrConsumptionScope)
	_, err = CustomerStatementDownloadFile(ctx, 7, result, 3)
	require.ErrorIs(t, err, model.ErrConsumptionScope)
	file, err := CustomerStatementDownloadFile(ctx, 7, result, 1)
	require.NoError(t, err)
	require.Equal(t, artifact.Files[1], file)
	require.NoError(t, db.Exec("DELETE FROM consumption_days WHERE day=?", day+86400).Error)
	slices.Reverse(options.DetailColumns)
	reused, err := SubmitCustomerStatement(ctx, 7, filter, "en", preview.Snapshot, options)
	require.NoError(t, err)
	assert.Equal(t, job.JobID, reused.JobID)
	assert.Equal(t, result.ExpiresAt, reused.ExpiresAt)
	assert.Len(t, store.uploaded, 3)

	options.DetailColumns = []string{}
	next, err := SubmitCustomerStatement(ctx, 7, filter, "en", preview.Snapshot, options)
	require.NoError(t, err)
	require.NotEqual(t, result.JobID, next.JobID)
	claimed, err = model.ClaimConsumptionExport("statement-worker", common.GetTimestamp()+300, 0)
	require.NoError(t, err)
	require.Equal(t, next.JobID, claimed.JobID)
	filters, err := claimed.DecodeFilters()
	require.NoError(t, err)
	second, err := executeConsumptionExport(ctx, claimed, filters, t.TempDir(), policy)
	require.NoError(t, err)
	// Invalidate the date after generation but before committing success.
	require.NoError(t, db.Exec("UPDATE consumption_revisions SET revision=revision+1 WHERE day=?", day).Error)
	err = model.FinishCustomerStatementExport(claimed, "statement-worker", second, filters.Consumption)
	require.ErrorIs(t, err, model.ErrConsumptionChanged)
	require.NoError(t, model.FinishCustomerExportJob(next.JobID, "statement-worker", model.CustomerExportJobStatusFailed, "report_changed", "", nil))
	require.NoError(t, db.Exec("UPDATE consumption_revisions SET revision=revision-1 WHERE day=?", day).Error)
	// Simulate a previously delivered job on a store without immutable versions.
	for i := range artifact.Files {
		artifact.Files[i].StorageVersion = ""
	}
	artifact.SourceVersion = exportFileSeal(result, artifact)
	raw, err = common.Marshal(artifact)
	require.NoError(t, err)
	require.NoError(t, db.Model(result).Update("artifact", string(raw)).Error)
	result.Artifact = string(raw)
	customerExportStoreOverride = store
	options.DetailColumns = []string{"price_expression", "cache_read", "cache_write_1h"}
	regenerated, err := SubmitCustomerStatement(ctx, 7, filter, "en", preview.Snapshot, options)
	require.NoError(t, err)
	require.NotEqual(t, result.JobID, regenerated.JobID)
	_, err = CustomerStatementDownloadFile(ctx, 7, result, 1)
	require.NoError(t, err)
	store.uploaded[file.ObjectKey] = []byte("corrupt part")
	_, err = CustomerStatementDownloadFile(ctx, 7, result, 1)
	require.ErrorIs(t, err, model.ErrConsumptionChanged)
	_, err = CustomerStatementDownloadFile(ctx, 7, result, 0)
	require.NoError(t, err)
	ok, err := model.FailCustomerExportJobById(regenerated.JobID, "fixture_done", "")
	require.NoError(t, err)
	require.True(t, ok)
}
