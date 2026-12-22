package service

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The object exists, but the worker never acknowledged the PUT.
type interruptedConsumptionStore struct {
	*stubExportStore
	afterFiles int
}

func (s *stubExportStore) ExportCreateFile(ctx context.Context, key, mime, path string, size int64) error {
	if _, ok := s.uploaded[key]; ok {
		return model.ErrConsumptionChanged
	}
	return s.ExportPutFile(ctx, key, mime, path, size)
}
func (s interruptedConsumptionStore) ExportCreateFile(ctx context.Context, key, mime, path string, size int64) error {
	if err := s.stubExportStore.ExportPutFile(ctx, key, mime, path, size); err != nil {
		return err
	}
	if len(s.uploaded) >= s.afterFiles {
		return context.Canceled
	}
	return nil
}

// A published projection with no online logs, prices or legacy reports.
func TestConsumptionDelivery(t *testing.T) {
	ctx := t.Context()
	original := common.SQLitePath
	common.SQLitePath = filepath.Join(t.TempDir(), "export.sqlite")
	t.Cleanup(func() { common.SQLitePath = original })
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "local")
	db, err := gorm.Open(sqlite.Open(common.SQLitePath), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.Migrator().CreateTable(&model.User{}, &model.BillingStatementRetention{}))
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "customer", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}).Error)
	day := int64(1767110400)
	now := day + 86400 + 7*3600
	for _, sql := range []string{
		"CREATE TABLE consumption_opens(day,source,user_id,app_id)",
		"CREATE TABLE consumption_days(day INTEGER, retry_at INTEGER, published_at INTEGER)",
		"CREATE TABLE consumption_exceptions(day,user_id,level,reason)",
		"CREATE TABLE consumption_revisions(day INTEGER,user_id INTEGER,revision INTEGER)",
	} {
		require.NoError(t, db.Exec(sql).Error)
	}
	_, err = model.ConsumptionExportReader(ctx)
	require.ErrorIs(t, err, model.ErrDailyReportResourcePressure)
	ctx, closeSource, err := model.OpenUsageReportSource(ctx)
	require.NoError(t, err)
	t.Cleanup(closeSource)
	r := model.NewConsumptionReader(db, day)
	f := model.ConsumptionFilter{Start: day, End: day + 2*86400, View: "self", Group: "day"}
	_, err = StartConsumptionExport(ctx, r, 7, f, now, "en")
	require.ErrorIs(t, err, model.ErrConsumptionScope)
	require.NoError(t, db.Exec("INSERT INTO consumption_days VALUES(?,0,?)", day, now).Error)
	require.NoError(t, db.Exec("INSERT INTO consumption_revisions VALUES(?,7,1)", day).Error)
	fields := []string{"3 AS channel_id", "5 AS address_id", "1 AS upstream_rows", "0 AS upstream_pending", "1767110400 AS day", "7 AS user_id", "2 AS customer_rows", "1 AS pending", "0 AS missing_amount", "0 AS missing_original", "2 AS charged_images", "2 AS customer_calls", "0 AS customer_missing_usage"}
	fields = append(fields, "0 AS mode_id", "0 AS unit_id")
	for _, k := range model.CustomerConsumptionMetrics(false) {
		if !strings.HasSuffix(k, "_tokens") || k == "task_tokens" {
			continue
		}
		v := "NULL"
		if k == "cache_read_tokens" {
			v = "10"
		}
		if k == "cache_write_1h_tokens" {
			v = "0"
		}
		fields = append(fields, v+" AS customer_"+k)
	}
	for _, k := range model.ConsumptionMetrics() {
		col := strings.Replace(k, "write_", "write", 1)
		value := "NULL"
		switch k {
		case "write_1h":
			value = "0"
		case "read":
			value = "10"
		}
		fields = append(fields, value+" AS customer_"+col)
	}
	require.NoError(t, db.Exec("CREATE VIEW consumption_daily AS SELECT 80 AS final_quota, 100 AS original_quota, NULL AS storage_quota, 0 AS customer_name_id,"+strings.Join(fields, ",")).Error)

	displayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	t.Cleanup(func() { operation_setting.GetGeneralSetting().QuotaDisplayType = displayType })
	require.NoError(t, db.Create(&model.User{Id: 9, Username: "admin", AffCode: "admin", Status: common.UserStatusEnabled, Role: common.RoleAdminUser}).Error)
	t.Run("admin customer billing rank uses the account display name", func(t *testing.T) {
		require.NoError(t, db.Model(&model.User{}).Where("id = ?", 7).Update("display_name", "Customer Studio").Error)
		t.Cleanup(func() {
			assert.NoError(t, db.Model(&model.User{}).Where("id = ?", 7).Update("display_name", "").Error)
		})
		rank := model.ConsumptionFilter{View: "admin", Start: day, End: day + 86400, Group: "rank"}
		_, err := ReadConsumptionReport(ctx, r, 7, rank, now, 1, 25, "")
		require.ErrorIs(t, err, model.ErrConsumptionScope)
		page, err := ReadConsumptionReport(ctx, r, 9, rank, now, 1, 25, "")
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		assert.Equal(t, 7, page.Rows[0].UserID)
		assert.Equal(t, "Customer Studio", page.Rows[0].Customer)
	})
	page, err := ReadConsumptionReport(ctx, r, 7, f, now, 1, 25, "")
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	require.Len(t, page.Rows[0].Charge.Amounts, 1)
	assert.Equal(t, "0.00016", *page.Rows[0].Charge.Amounts[0].Final)
	assert.Equal(t, "USD", page.Rows[0].Charge.Amounts[0].Currency)
	quotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 0
	_, displayErr := ReadConsumptionReport(ctx, r, 7, f, now, 1, 25, "")
	common.QuotaPerUnit = quotaPerUnit
	require.ErrorIs(t, displayErr, ErrConsumptionDisplayUnavailable)
	state, err := StartConsumptionExport(ctx, r, 7, f, now+86400, "en")
	require.NoError(t, err)
	t.Run("export reads while online pool is occupied", func(t *testing.T) {
		held, err := pool.Conn(ctx)
		require.NoError(t, err)
		defer held.Close()
		readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		reader, err := model.ConsumptionExportReader(readCtx)
		require.NoError(t, err)
		result, _, err := reader.Read(readCtx, 7, state.Selection, model.ConsumptionCursor{}, 25, &model.ConsumptionNames{})
		require.NoError(t, err)
		require.Len(t, result.Rows, 1)
		assert.Equal(t, page.Rows[0].Charge.FinalQuota, result.Rows[0].Charge.FinalQuota)
	})
	worker := ConsumptionCSV{reader: r, display: currentConsumptionDisplay()}
	worker.policy = customerStatementExportPolicy{currentRate: func() int { return 800 }, beforeBatch: func(ctx context.Context) error { return ctx.Err() }}
	dir := t.TempDir()
	worker.policy.diskBudget = func(context.Context, string) (int64, error) { return statementScopedPartBytes, nil }
	completed, file, path, err := worker.WritePart(ctx, 7, state, dir)
	require.NoError(t, err)
	assert.True(t, completed.Done)
	assert.Equal(t, common.GetPointer(int64(2)), page.Rows[0].Charge.ChargedImages)
	require.NotEmpty(t, file.Sha256)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "Consumption", rows[1][0])
	assert.NotContains(t, rows[0], "Status")
	for k, v := range map[string]string{"Currency": "USD", "Amount due": "0.00016", "Recorded Write · 1h": "0", "Recorded Cache read tokens": "10", "Recorded Write · 5m": ""} {
		pos := slices.Index(rows[0], k)
		require.NotEqual(t, -1, pos, k)
		assert.Equal(t, v, rows[1][pos], k)
	}
	assert.NotContains(t, rows[0], "Channel")
	for _, lang := range []string{"zh", "en"} {
		key, body, err := PrepareConsumptionMail(ctx, r, 7, model.PersonalUsageReportMail, lang, time.Unix(now, 0))
		require.NoError(t, err)
		assert.Equal(t, usageReportMailKey(model.PersonalUsageReportMail, day, 7), key)
		assert.Contains(t, body.body, " · 0.00016</p>")
		assert.Contains(t, body.body, map[string]string{"en": "Recorded Write · 1h · 0", "zh": "已记录缓存写入 · 1 小时 · 0"}[lang])
		assert.NotContains(t, body.body, "upstream")
	}
	key, _, err := PrepareConsumptionMail(ctx, r, 7, model.PersonalUsageReportMail, "zh", time.Unix(now+86400, 0))
	require.NoError(t, err)
	assert.Empty(t, key)

	t.Setenv("TMPDIR", t.TempDir())
	require.NoError(t, db.Migrator().CreateTable(&model.CustomerExportJob{}, &model.CustomerExportSlot{}))
	require.NoError(t, db.Create(&model.CustomerExportSlot{ID: 1}).Error)
	require.NoError(t, db.Exec("CREATE TABLE consumption_progresses(id INTEGER,first_day INTEGER)").Error)
	require.NoError(t, db.Exec("INSERT INTO consumption_progresses VALUES(1,?)", day).Error)
	t.Run("customer statement generates, downloads and reuses the frozen statement", func(t *testing.T) {
		testCustomerStatementDelivery(t, ctx, db, day, fields, worker.policy)
	})
	t.Run("scheduler scope and sealed download", func(t *testing.T) {
		oldDB, oldStore := model.DB, customerExportStoreOverride
		store := &stubExportStore{uploaded: map[string][]byte{}}
		model.DB, customerExportStoreOverride = db, store
		t.Cleanup(func() { model.DB, customerExportStoreOverride = oldDB, oldStore })
		kind := model.CustomerExportJobTypeConsumption
		filters := model.CustomerExportFilters{QuotaPerUnit: 500000, Currency: "USD", CurrencyRate: 1, Consumption: &state.Selection, StartTimestamp: f.Start, EndTimestamp: f.End, Language: "en", FieldVersion: customerExportFormatVersion(kind)}
		oldFilters := filters
		oldFilters.FieldVersion = consumptionExportWithCoverageVersion
		oldJob, created, err := model.CreateCustomerExportJob(7, 7, kind, oldFilters)
		require.NoError(t, err)
		require.True(t, created)
		claimed, err := model.ClaimConsumptionExport("worker", common.GetTimestamp()+300, 0)
		require.NoError(t, err)
		require.NotNil(t, claimed)
		require.Equal(t, oldJob.JobID, claimed.JobID)
		runCustomerExportJob(ctx, claimed, "worker", &customerExportPressureTracker{statementPolicy: worker.policy})
		oldJob, err = model.GetCustomerExportJob(oldJob.JobID)
		require.NoError(t, err)
		assert.Equal(t, model.CustomerExportJobStatusFailed, oldJob.Status)
		assert.Equal(t, "format_changed", oldJob.ErrorCode)
		assert.Empty(t, store.uploaded)

		job, created, err := model.CreateCustomerExportJob(7, 7, kind, filters)
		require.NoError(t, err)
		require.True(t, created)
		assert.Nil(t, job.ToView().Filters.Consumption)
		claimed, err = model.ClaimConsumptionExport("worker", common.GetTimestamp()+300, 0)
		require.NoError(t, err)
		require.NotNil(t, claimed)
		require.Equal(t, job.JobID, claimed.JobID)
		customerExportStoreOverride = interruptedConsumptionStore{stubExportStore: store, afterFiles: 1}
		_, err = executeConsumptionExport(ctx, claimed, filters, t.TempDir(), worker.policy)
		require.ErrorIs(t, err, ErrCustomerExportStorageUnavailable)
		require.Len(t, store.uploaded, 1)
		claimed, err = model.GetCustomerExportJob(job.JobID)
		require.NoError(t, err)
		assert.Nil(t, claimed.ToView().Artifact)
		require.ErrorIs(t, CheckConsumptionDownload(ctx, 7, claimed), model.ErrConsumptionScope)
		customerExportStoreOverride = store
		pending := claimed.DecodeArtifact().Files[0]
		original := store.uploaded[pending.ObjectKey]
		replaced := append([]byte(nil), original...)
		replaced[0] ^= 1
		store.uploaded[pending.ObjectKey] = replaced
		_, err = executeConsumptionExport(ctx, claimed, filters, t.TempDir(), worker.policy)
		require.ErrorIs(t, err, model.ErrConsumptionChanged)
		assert.Equal(t, replaced, store.uploaded[pending.ObjectKey])
		store.uploaded[pending.ObjectKey] = original
		runCustomerExportJob(ctx, claimed, "worker", &customerExportPressureTracker{statementPolicy: worker.policy})
		result, err := model.GetCustomerExportJob(job.JobID)
		require.NoError(t, err)
		require.Equal(t, model.CustomerExportJobStatusSucceeded, result.Status, result.ErrorCode)
		require.Len(t, store.uploaded, 1)
		require.NoError(t, CheckConsumptionDownload(ctx, 7, result))
		require.ErrorIs(t, CheckConsumptionDownload(ctx, 8, result), model.ErrConsumptionScope)
		a := result.DecodeArtifact()
		require.Len(t, a.Files, 1)
		assert.EqualValues(t, 1, a.LineCount)
		assert.EqualValues(t, 1, a.Files[0].LineCount)
		assert.Equal(t, data, store.uploaded[a.Files[0].ObjectKey])
		store.uploaded[pending.ObjectKey] = replaced
		require.ErrorIs(t, CheckConsumptionDownload(ctx, 7, result), model.ErrConsumptionChanged)
		first := 0
		require.ErrorIs(t, CheckConsumptionDownloadPart(ctx, 8, result, &first), model.ErrConsumptionScope)
		require.ErrorIs(t, CheckConsumptionDownloadPart(ctx, 7, result, &first), model.ErrConsumptionChanged)
		require.ErrorIs(t, deleteExportFile(ctx, store, result.JobID, result.JobType, pending), model.ErrConsumptionChanged)
		assert.Equal(t, replaced, store.uploaded[pending.ObjectKey])
		require.ErrorIs(t, deleteExportFile(ctx, store, "different", result.JobType, pending), model.ErrConsumptionScope)
		store.uploaded[pending.ObjectKey] = original
		require.NoError(t, CheckConsumptionDownloadPart(ctx, 7, result, &first))
		t.Run("already delivered old CSV keeps its original bytes", func(t *testing.T) {
			old := *result
			raw, err := common.Marshal(oldFilters)
			require.NoError(t, err)
			old.Filters = string(raw)
			body := []byte(customerExportCsvBOM + "Record,Date,Status\nCoverage,2025-12-31,published\nConsumption,2025-12-31,\n")
			file := a.Files[0]
			file.Sha256 = fmt.Sprintf("%x", sha256.Sum256(body))
			file.SizeBytes, file.LineCount = int64(len(body)), 2
			file.ObjectKey = CustomerExportObjectNamespace + "/" + old.JobID + "/" + file.Sha256 + "-" + file.FileName
			store.uploaded[file.ObjectKey] = body
			legacy := *a
			legacy.Files, legacy.SizeBytes = []model.CustomerExportArtifactFile{file}, file.SizeBytes
			legacy.SourceVersion = exportFileSeal(&old, &legacy)
			raw, err = common.Marshal(legacy)
			require.NoError(t, err)
			old.Artifact = string(raw)
			require.NoError(t, CheckConsumptionDownload(ctx, 7, &old))
			require.ErrorIs(t, CheckConsumptionDownload(ctx, 8, &old), model.ErrConsumptionScope)
			store.uploaded[file.ObjectKey] = append(append([]byte(nil), body[:len(body)-1]...), ' ')
			require.ErrorIs(t, CheckConsumptionDownload(ctx, 7, &old), model.ErrConsumptionChanged)
		})
		a.Files[0].ObjectKey = "other-object"
		raw, err := common.Marshal(a)
		require.NoError(t, err)
		result.Artifact = string(raw)
		require.ErrorIs(t, CheckConsumptionDownload(ctx, 7, result), model.ErrConsumptionScope)
	})
	t.Run("log jobs enforce log settings", func(t *testing.T) {
		oldDB := model.DB
		model.DB = db
		t.Cleanup(func() { model.DB = oldDB })
		cfg := operation_setting.GetLogSetting()
		prior := *cfg
		t.Cleanup(func() { *cfg = prior })
		cfg.MaxRangeDays = 7
		for _, days := range []int64{1, 8} {
			cfg.UserExportEnabled = days != 1
			_, err := SubmitCustomerExportJob(7, 7, CustomerExportRequest{JobType: model.CustomerExportJobTypeUsageLogs, StartTimestamp: day - days*86400, EndTimestamp: day})
			require.ErrorIs(t, err, model.ErrCustomerExportNotFound)
		}
	})
	denied := errors.New("paused")
	worker.policy.beforeBatch = func(context.Context) error { return denied }
	prior, _, broken, err := worker.WritePart(ctx, 7, state, dir)
	require.ErrorIs(t, err, denied)
	assert.Equal(t, state, prior)
	assert.Empty(t, broken)
	worker.policy.beforeBatch = func(ctx context.Context) error { return ctx.Err() }
	require.NotEmpty(t, page.Version)
	_, err = ReadConsumptionReport(ctx, r, 7, f, now, 2, 50, page.Version)
	require.ErrorIs(t, err, model.ErrConsumptionChanged)
	require.NoError(t, db.Exec("UPDATE consumption_revisions SET revision=2").Error)
	_, err = ReadConsumptionReport(ctx, r, 7, f, now, 2, 25, page.Version)
	require.ErrorIs(t, err, model.ErrConsumptionChanged)
	t.Run("changed report restarts the same export at the first part", func(t *testing.T) {
		oldDB, oldStore := model.DB, customerExportStoreOverride
		model.DB, customerExportStoreOverride = db, &stubExportStore{uploaded: map[string][]byte{}}
		t.Cleanup(func() { model.DB, customerExportStoreOverride = oldDB, oldStore })
		filters := model.CustomerExportFilters{Consumption: &state.Selection, QuotaPerUnit: 500000, Currency: "USD", CurrencyRate: 1, FieldVersion: customerExportFormatVersion(model.CustomerExportJobTypeConsumption), StartTimestamp: f.Start, EndTimestamp: f.End, Language: "en"}
		job, created, err := model.CreateCustomerExportJob(7, 7, model.CustomerExportJobTypeConsumption, filters)
		require.NoError(t, err)
		require.True(t, created)
		for i, status := range []model.CustomerExportJobStatus{model.CustomerExportJobStatusQueued, model.CustomerExportJobStatusSucceeded} {
			current, err := model.ClaimConsumptionExport("worker", common.GetTimestamp()+300, 0)
			require.NoError(t, err)
			require.NotNil(t, current)
			require.Equal(t, job.JobID, current.JobID)
			runCustomerExportJob(ctx, current, "worker", &customerExportPressureTracker{statementPolicy: worker.policy})
			result, err := model.GetCustomerExportJob(job.JobID)
			require.NoError(t, err)
			require.Equal(t, status, result.Status, "pass %d: %s", i, result.ErrorCode)
		}
	})
	_, _, broken, err = worker.WritePart(ctx, 7, state, dir)
	require.ErrorIs(t, err, model.ErrConsumptionChanged)
	assert.Empty(t, broken)

	t.Run("revised upstream export cannot silently switch channel groups", func(t *testing.T) {
		require.NoError(t, db.Migrator().CreateTable(&model.Channel{}, &model.ProviderURLGroupDisplayName{}))
		require.NoError(t, db.Exec("ALTER TABLE consumption_revisions ADD COLUMN upstream_revision INTEGER DEFAULT 0").Error)
		require.NoError(t, db.Create(&model.Channel{Id: 3, Name: "Current channel", BaseURL: common.GetPointer("https://one.example")}).Error)
		require.NoError(t, db.Create(&model.ProviderURLGroupDisplayName{Id: 5, URLKey: "https://one.example/v1"}).Error)
		scope := model.ConsumptionFilter{View: "upstream", Start: day, End: day + 86400, Group: "detail", Host: "one.example"}
		original, err := StartConsumptionExport(ctx, r, 9, scope, now, "en")
		require.NoError(t, err)
		t.Run("upstream details expose model names without customer or charge fields", func(t *testing.T) {
			page, err := ReadConsumptionReport(ctx, r, 9, scope, now, 1, 25, "")
			require.NoError(t, err)
			require.Len(t, page.Rows, 2)
			row := page.Rows[0]
			require.NotNil(t, row.Upstream)
			assert.Equal(t, "sample-model", row.Model)
			assert.Equal(t, "provider-model", row.Upstream.Provider)
			assert.Equal(t, "Current channel", row.Upstream.ChannelName)
			assert.Zero(t, row.UserID)
			assert.Empty(t, row.TokenName)
			assert.Nil(t, row.Charge)
		})
		t.Run("selected upstream and all-customer CSV columns", func(t *testing.T) {
			_, err := SubmitConsumptionDetailExport(ctx, 9, scope, "en", "snapshot", []string{"customer_name"})
			require.ErrorIs(t, err, ErrCustomerExportInvalidRequest)

			readPart := func(state ConsumptionExport, options []string) [][]string {
				t.Helper()
				exporter := worker
				if options != nil {
					exporter.detailColumns = &options
				}
				_, _, path, err := exporter.WritePart(ctx, 9, state, t.TempDir())
				require.NoError(t, err)
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(data), customerExportCsvBOM))).ReadAll()
				require.NoError(t, err)
				return rows
			}
			upstream := readPart(original, []string{})
			require.Len(t, upstream, 3)
			assert.Equal(t, "Upstream usage", upstream[1][0])
			assert.Equal(t, "Upstream usage", upstream[2][0])
			for _, label := range []string{"Status", "Request type", "Customer ID", "Customer", "Charge", "Price expression"} {
				assert.NotContains(t, upstream[0], label)
			}
			for key, value := range map[string]string{
				"Date": "2025-12-31", "Channel": "3", "Domain / IP": "one.example", "Historical address": "https://one.example/v1",
				"Provider model": "provider-model", "Protocol": "openai", "Test traffic": "false", "Usage status": "Recorded",
				"Upstream completion (Unix)": "1767110402", "Upstream calls": "1", "Upstream Input tokens": "234", "Upstream Cache read": "0",
			} {
				pos := slices.Index(upstream[0], key)
				require.NotEqual(t, -1, pos, key)
				assert.Equal(t, value, upstream[1][pos], key)
			}
			withRequestType := readPart(original, []string{"request_type"})
			requestType := slices.Index(withRequestType[0], "Request type")
			require.NotEqual(t, -1, requestType)
			assert.Equal(t, "Regular", withRequestType[1][requestType])

			allScope := model.ConsumptionFilter{View: "admin", Start: day, End: day + 86400, Group: "detail"}
			all, err := StartConsumptionExport(ctx, r, 9, allScope, now, "en")
			require.NoError(t, err)
			defaultCustomers := readPart(all, nil)
			require.Len(t, defaultCustomers, 3)
			assert.NotContains(t, defaultCustomers[0], "Status")
			assert.Equal(t, "Consumption", defaultCustomers[1][0])
			assert.Equal(t, "Consumption", defaultCustomers[2][0])
			customers := readPart(all, []string{"cache_read"})
			require.Len(t, customers, 3)
			assert.Equal(t, []string{"Billing date", "Event time", "Reference", "Model", "Key", "Billing mode", "Unit", "Currency", "Amount due", "Customer ID", "Customer", "Cache read"}, customers[0])
			assert.Equal(t, []string{"0.00016", "7", "historical customer", "10"}, customers[1][8:])
			assert.Equal(t, []string{"0", "7", "historical customer", "0"}, customers[2][8:])

			t.Run("export counts consumption rows across staged and completed checkpoints", func(t *testing.T) {
				oldDB, oldStore := model.DB, customerExportStoreOverride
				store := &stubExportStore{uploaded: map[string][]byte{}}
				model.DB, customerExportStoreOverride = db, store
				t.Cleanup(func() { model.DB, customerExportStoreOverride = oldDB, oldStore })
				allScope.End += 2 * 86400
				preview, err := ReadConsumptionReport(ctx, r, 9, allScope, common.GetTimestamp(), 1, 25, "")
				require.NoError(t, err)
				require.Len(t, preview.Calendar, 3)
				job, err := SubmitConsumptionDetailExport(ctx, 9, allScope, "en", preview.Snapshot, []string{"cache_read"})
				require.NoError(t, err)
				claimed, err := model.ClaimConsumptionExport("detail-worker", common.GetTimestamp()+300, 0)
				require.NoError(t, err)
				require.NotNil(t, claimed)
				require.Equal(t, job.JobID, claimed.JobID)
				policy := worker.policy
				policy.partRows = 1
				filters, err := claimed.DecodeFilters()
				require.NoError(t, err)
				customerExportStoreOverride = interruptedConsumptionStore{stubExportStore: store, afterFiles: 2}
				_, err = executeConsumptionExport(ctx, claimed, filters, t.TempDir(), policy)
				require.ErrorIs(t, err, ErrCustomerExportStorageUnavailable)
				customerExportStoreOverride = store
				claimed, err = model.GetCustomerExportJob(job.JobID)
				require.NoError(t, err)
				checkpoint := claimed.DecodeArtifact()
				require.NotNil(t, checkpoint)
				require.Len(t, checkpoint.Files, 2)
				require.EqualValues(t, 1, checkpoint.LineCount)
				artifact, err := executeConsumptionExport(ctx, claimed, filters, t.TempDir(), policy)
				require.NoError(t, err)
				require.EqualValues(t, 2, artifact.LineCount)

				// Simulate a restart after the last file was checkpointed but before publication.
				claimed, err = model.GetCustomerExportJob(job.JobID)
				require.NoError(t, err)
				runCustomerExportJob(ctx, claimed, "detail-worker", &customerExportPressureTracker{statementPolicy: policy})
				result, err := model.GetCustomerExportJob(job.JobID)
				require.NoError(t, err)
				require.Equal(t, model.CustomerExportJobStatusSucceeded, result.Status, result.ErrorCode)
				artifact = result.DecodeArtifact()
				require.NotNil(t, artifact)
				require.Len(t, artifact.Files, 2)
				for i, file := range artifact.Files {
					body := string(store.uploaded[file.ObjectKey])
					rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, customerExportCsvBOM))).ReadAll()
					require.NoError(t, err)
					require.Len(t, rows, 2)
					assert.Equal(t, []string{"0.00016", "0"}[i], rows[1][8])
					assert.EqualValues(t, 1, file.LineCount)
				}
				assert.EqualValues(t, 2, artifact.LineCount)
				assert.EqualValues(t, 2, result.DecodeProgress().Written)

				// An already delivered export can carry the old erroneous aggregate.
				artifact.LineCount = -4
				progress := result.DecodeProgress()
				progress.Scanned, progress.Matched, progress.Written = -4, -4, -4
				raw, err := common.Marshal(artifact)
				require.NoError(t, err)
				result.Artifact = string(raw)
				raw, err = common.Marshal(progress)
				require.NoError(t, err)
				result.Progress = string(raw)
				view := result.ToView()
				require.NotNil(t, view.Artifact)
				assert.EqualValues(t, 2, view.Artifact.LineCount)
				assert.EqualValues(t, 2, view.Progress.Written)
			})
		})
		t.Run("upstream export downloads count only matching usage records", func(t *testing.T) {
			oldDB, oldStore := model.DB, customerExportStoreOverride
			model.DB = db
			t.Cleanup(func() { model.DB, customerExportStoreOverride = oldDB, oldStore })
			for _, tc := range []struct {
				name string
				rows int
			}{
				{name: "one usage record per part", rows: 2},
				{name: "empty export has only headers"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					store := &stubExportStore{uploaded: map[string][]byte{}}
					customerExportStoreOverride = store
					filter := scope
					filter.End += 86400 // Includes an unpublished date.
					if tc.rows == 0 {
						filter.Host = "no-match.example"
					}
					preview, err := ReadConsumptionReport(ctx, r, 9, filter, common.GetTimestamp(), 1, 25, "")
					require.NoError(t, err)
					require.Len(t, preview.Calendar, 2)
					job, err := SubmitConsumptionDetailExport(ctx, 9, filter, "zh", preview.Snapshot, []string{"request_type"})
					require.NoError(t, err)
					claimed, err := model.ClaimConsumptionExport("upstream-worker", common.GetTimestamp()+300, 0)
					require.NoError(t, err)
					require.NotNil(t, claimed)
					require.Equal(t, job.JobID, claimed.JobID)
					policy := worker.policy
					policy.partRows = 1
					runCustomerExportJob(ctx, claimed, "upstream-worker", &customerExportPressureTracker{statementPolicy: policy})
					result, err := model.GetCustomerExportJob(job.JobID)
					require.NoError(t, err)
					require.Equal(t, model.CustomerExportJobStatusSucceeded, result.Status, result.ErrorCode)
					require.NoError(t, CheckConsumptionDownload(ctx, 9, result))
					artifact := result.DecodeArtifact()
					require.Len(t, artifact.Files, max(1, tc.rows))
					assert.EqualValues(t, tc.rows, artifact.LineCount)
					assert.EqualValues(t, tc.rows, result.DecodeProgress().Written)
					for _, file := range artifact.Files {
						body := strings.TrimPrefix(string(store.uploaded[file.ObjectKey]), customerExportCsvBOM)
						rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
						require.NoError(t, err)
						require.Len(t, rows, 1+min(1, tc.rows))
						assert.Equal(t, "记录", rows[0][0])
						assert.NotContains(t, rows[0], "状态")
						assert.EqualValues(t, len(rows)-1, file.LineCount)
						if tc.rows > 0 {
							assert.Equal(t, "上游用量", rows[1][0])
						}
					}
				})
			}
		})
		t.Run("confirmed detail rejects changed days without selecting newly published dates", func(t *testing.T) {
			oldDB, oldStore := model.DB, customerExportStoreOverride
			store := &stubExportStore{uploaded: map[string][]byte{}}
			model.DB, customerExportStoreOverride = db, store
			t.Cleanup(func() { model.DB, customerExportStoreOverride = oldDB, oldStore })
			secondDay := day + 86400
			for _, view := range []string{"upstream", "admin"} {
				t.Run(view, func(t *testing.T) {
					filter := model.ConsumptionFilter{View: view, Start: day, End: day + 2*86400, Group: "detail"}
					preview, err := ReadConsumptionReport(ctx, r, 9, filter, common.GetTimestamp(), 1, 25, "")
					require.NoError(t, err)
					require.Equal(t, 1, preview.Published)
					job, err := SubmitConsumptionDetailExport(ctx, 9, filter, "en", preview.Snapshot, []string{})
					require.NoError(t, err)
					claimed, err := model.ClaimConsumptionExport("confirmed-worker", common.GetTimestamp()+300, 0)
					require.NoError(t, err)
					require.NotNil(t, claimed)
					require.Equal(t, job.JobID, claimed.JobID)
					require.NoError(t, db.Exec("INSERT INTO consumption_days VALUES(?,0,?)", secondDay, common.GetTimestamp()).Error)
					t.Cleanup(func() { require.NoError(t, db.Exec("DELETE FROM consumption_days WHERE day=?", secondDay).Error) })
					require.NoError(t, db.Exec("UPDATE consumption_revisions SET revision=revision+1 WHERE day=?", day).Error)

					runCustomerExportJob(ctx, claimed, "confirmed-worker", &customerExportPressureTracker{statementPolicy: worker.policy})
					result, err := model.GetCustomerExportJob(job.JobID)
					require.NoError(t, err)
					require.Equal(t, model.CustomerExportJobStatusFailed, result.Status)
					assert.Equal(t, "report_changed", result.ErrorCode)
					assert.Equal(t, job.Filters, result.Filters)
					assert.Empty(t, store.uploaded)
				})
			}
		})
		require.NoError(t, db.Model(&model.Channel{}).Where("id=3").Update("base_url", "https://two.example").Error)
		require.NoError(t, db.Exec("UPDATE consumption_revisions SET upstream_revision=1").Error)
		filters := model.CustomerExportFilters{Consumption: &original.Selection, Language: "en"}
		err = restartConsumptionExport(ctx, &model.CustomerExportJob{UserId: 9}, filters)
		require.ErrorIs(t, err, model.ErrConsumptionChanged)
	})
	t.Run("queued personal mail stops on a new ownership risk", func(t *testing.T) {
		oldDB := model.DB
		model.DB = db
		t.Cleanup(func() { model.DB = oldDB })
		require.NoError(t, db.Model(&model.User{}).Where("id=7").Update("email", "c@example.com").Error)
		episode := model.ResourceAlertEpisode{Resource: model.PersonalUsageReportMail, MailUserID: 7, OpenedAt: day}
		ok, err := resourceMailRecipientAllowed(ctx, episode, "c@example.com")
		require.NoError(t, err)
		assert.True(t, ok)
		require.NoError(t, db.Exec("INSERT INTO consumption_exceptions(day,user_id,level,reason) VALUES(?,7,'range','ownership')", day).Error)
		ok, err = resourceMailRecipientAllowed(ctx, episode, "c@example.com")
		require.NoError(t, err)
		assert.False(t, ok)
	})
}
func TestConsumptionCSVUnpaired(t *testing.T) {
	row := model.ConsumptionRow{Customer: " =formula", Upstream: &model.ConsumptionUpstream{Host: "current.example", Address: "https://previous.example/v1", Usage: model.ConsumptionUsage{Pending: 1}}}
	for _, present := range []bool{false, true} {
		row.Upstream.Present = present
		keys, values := reportLanguage("en").record(row, true, true)
		assert.Equal(t, "current.example", values[slices.Index(keys, "Domain / IP")])
		assert.Equal(t, "https://previous.example/v1", values[slices.Index(keys, "Historical address")])
		assert.NotContains(t, keys, "Customer")
		assert.NotContains(t, keys, "Key")
		assert.NotContains(t, keys, "Amount due")
		assert.NotContains(t, values, "' =formula")
		customerKeys, customerValues := reportLanguage("en").record(row, false, true)
		assert.Equal(t, "' =formula", customerValues[slices.Index(customerKeys, "Customer")])
		assert.Equal(t, "0", values[slices.Index(keys, "Paired")])
		assert.Equal(t, "1", values[slices.Index(keys, "Upstream pending")])
		assert.Equal(t, map[bool]string{false: "", true: "0"}[present], values[slices.Index(keys, "Upstream calls")])
	}
}

func TestConsumptionObjectsCreatedConditionally(t *testing.T) {
	seen := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("If-None-Match")
		w.WriteHeader(http.StatusPreconditionFailed)
	}))
	defer server.Close()
	client, err := azblob.NewClientWithNoCredential(server.URL, nil)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "part.csv")
	require.NoError(t, os.WriteFile(path, []byte("a"), 0600))
	s3 := &s3ArtifactStore{}
	s3.config.S3Endpoint = server.URL
	s3.config.S3Bucket = "reports"
	for _, store := range []exportObjectStore{s3, &azureBlobArtifactStore{client: client, container: "reports"}} {
		require.Error(t, store.ExportCreateFile(t.Context(), "part.csv", "text/csv", path, 1))
		select {
		case h := <-seen:
			assert.Equal(t, "*", h)
		default:
			t.Fatal("missing conditional upload")
		}
	}
}

func TestExportStorePrefixIsolation(t *testing.T) {
	var store azureBlobArtifactStore
	store.config.Prefix = "customer"
	before := store.ExportIdentity()
	store.config.Prefix = "/customer/"
	assert.Equal(t, before, store.ExportIdentity())
	store.config.Prefix = "archive"
	assert.NotEqual(t, before, store.ExportIdentity())
}

func TestConsumptionCSVKeepsRecordedCurrencies(t *testing.T) {
	var row model.ConsumptionRow
	require.NoError(t, common.UnmarshalJsonStr(`{"charge":{"amounts":[{"currency":"CNY","final":"0","original":null},{"currency":"USD","final":"0.000000000000000001","original":"1.05"}]}}`, &row))
	keys, values := reportLanguage("en").record(row, false, false)
	for column, want := range map[string]string{
		"Currency":   "CNY; USD",
		"Amount due": "0 CNY; 0.000000000000000001 USD",
		"Amount before discount (defaults to amount due if missing)": "1.05 USD",
	} {
		index := slices.Index(keys, column)
		require.NotEqual(t, -1, index, column)
		assert.Equal(t, want, values[index], column)
	}
}

func TestConsumptionDetailCSV(t *testing.T) {
	row := model.ConsumptionRow{}
	require.NoError(t, common.UnmarshalJsonStr(`{"charge":{"amounts":[{"currency":"CNY","final":"2.24"}],"expression":"  p * 2  "}}`, &row))
	keys, values := reportLanguage("zh").record(row, false, true)
	assert.Equal(t, "2.24", values[slices.Index(keys, "应付金额")])
	assert.Equal(t, "CNY", values[slices.Index(keys, "币种")])
	assert.Equal(t, row.Charge.Expression, values[slices.Index(keys, "价格表达式")])
	assert.Empty(t, values[slices.Index(keys, "合同折扣")])
	row.Dispatch = "batch"
	row.Charge.ContractRatio = common.GetPointer(0.85)
	keys, values = reportLanguage("zh").record(row, false, true)
	assert.Equal(t, "8.5 折", values[slices.Index(keys, "合同折扣")])
	assert.Equal(t, "0.85", values[slices.Index(keys, "合同倍率")])
	assert.Equal(t, "批量", values[slices.Index(keys, "调用方式")])
	keys, values = reportLanguage("en").record(row, false, true)
	assert.Equal(t, "85% of price", values[slices.Index(keys, "Contract discount")])
	keys, _ = reportLanguage("zh").record(row, false, false)
	assert.NotContains(t, keys, "价格表达式")
	row.Usage = &model.ConsumptionUsage{Values: map[string]json.Number{"prompt_tokens": "1547", "input": "779", "write": "1.6", "cache_read_tokens": "0"}}
	require.NoError(t, common.UnmarshalJsonStr(`[{"currency":"CNY","final":"2.24","storage":"0.07"}]`, &row.Charge.Amounts))
	keys, values = reportLanguage("zh").record(row, false, false)
	assert.Equal(t, "1547", values[slices.Index(keys, "已记录输入 Token")])
	assert.Equal(t, "0", values[slices.Index(keys, "已记录缓存读取 Token")])
	assert.Equal(t, "0.07", values[slices.Index(keys, "其中缓存存储费用")])
	assert.NotContains(t, keys, "计费输入 Token")
	keys, values = reportLanguage("zh").record(row, false, true)
	assert.Equal(t, "1547", values[slices.Index(keys, "已记录输入 Token")])
	assert.Equal(t, "779", values[slices.Index(keys, "计费输入 Token")])
	assert.Equal(t, "1.6", values[slices.Index(keys, "计费缓存写入")])
	assert.NotContains(t, keys, "其中缓存存储费用")
	assert.Empty(t, values[slices.Index(keys, "计费小时（北京时间）")])
	storage := model.ConsumptionRow{
		Dispatch: "storage", FinishedAt: 1797526800,
		Charge: &model.ConsumptionAmounts{},
	}
	require.NoError(t, common.UnmarshalJsonStr(`[{"currency":"CNY","final":"0"}]`, &storage.Charge.Amounts))
	keys, values = reportLanguage("zh").record(storage, false, true)
	assert.Equal(t, "2026-12-18 01:00:00", values[slices.Index(keys, "计费小时（北京时间）")])
	assert.Empty(t, values[slices.Index(keys, "完成时间（Unix）")])
	assert.Equal(t, "0", values[slices.Index(keys, "应付金额")])
	keys, _ = reportLanguage("en").record(storage, true, true)
	assert.NotContains(t, keys, "Billing hour (Beijing time)")
}
