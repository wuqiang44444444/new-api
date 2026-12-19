package model

import (
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func consumptionFixture(t *testing.T) *gorm.DB {
	t.Helper()
	var db *gorm.DB
	var err error
	if os.Getenv("TEST_BILLING_REPORT_DSN") != "" {
		var kind common.DatabaseType
		db, kind, err = chooseDB("TEST_BILLING_REPORT_DSN", false)
		prior := common.MainDatabaseType()
		common.SetMainDatabaseType(kind)
		t.Cleanup(func() { common.SetMainDatabaseType(prior) })
	} else {
		db, err = gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	}
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sql.Close()) })
	return db
}

func TestConsumptionStorage(t *testing.T) {
	db := consumptionFixture(t)
	legacy := db.Migrator().HasTable("billing_report_lines")
	day := time.Date(2026, 12, 31, 0, 0, 0, 0, billingStatementLocation).Unix()
	require.NoError(t, installConsumptionSchema(db, day, day+86400))
	require.NoError(t, installConsumptionSchema(db, day, day+86400))
	require.Equal(t, legacy, db.Migrator().HasTable("billing_report_lines"))
	var version int
	if db.Dialector.Name() == "postgres" {
		require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
		if version >= 120000 {
			require.ErrorIs(t, installConsumptionSchema(db, day, day+86400*40), errConsumptionPartition)
			require.False(t, db.Migrator().HasTable("consumption_details_202702"))
		}
	}
	// Repeated test invocations leave the same empty isolated schema.
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	log := Log{Id: 1, RequestId: "r1", UserId: 7, ChannelId: 2, TokenId: 9, CreatedAt: day + 86399, Type: LogTypeConsume, ModelName: "model", Quota: 22160, PromptTokens: 10000, CompletionTokens: 2000, Other: `{
 "usage_semantic":"openai","cache_tokens":3000,"cache_creation_tokens":1000,
 "cache_creation_tokens_5m":600,"cache_creation_tokens_1h":400,
 "cache_creation_ratio_5m":1.25,"cache_creation_ratio_1h":2,
 "billing_tokens":{"p":6000,"cr":3000,"cc":600,"cc1h":400,"c":2000,"extra":317},
 "matched_tier":"short","admin_info":{"statement_original_quota":27700,"statement_snapshot":{
 "snapshot_version":1,"billing_mode":"token","provider_model":"p","customer_model":"model",
 "quota_per_unit":1000000,"model_ratio":2,"cache_ratio":0.1,"completion_ratio":3,
 "group_ratio":1,"contract_discount":"0.800000","contract_id":18,"contract_version":2,
 "contract_name":"ignored"}}}`}
	r := &UpstreamUsageReceipt{LogID: 1, RequestID: "r1", ChannelID: 2, Identity: "receipt", Usage: UpstreamUsageTokens{InputTokens: 10000, OutputTokens: 2000, CacheReadTokens: 3000, CacheWriteTokens: 1000}, Cache5m: common.GetPointer(int64(600)), Cache1h: common.GetPointer(int64(400)), Cache30m: common.GetPointer(int64(0))}
	f, err := consumptionFromLog(log, 4, r)
	require.NoError(t, err)
	require.NotNil(t, f)
	insert := func(f consumptionFact, want bool) {
		t.Helper()
		added, err := insertConsumption(tx, f)
		require.NoError(t, err)
		assert.Equal(t, want, added)
	}
	f.Address = "https://API.example.com:443/v1/"
	f.Expression = "  p * 0.2  "
	insert(*f, true)
	insert(*f, false)
	f.Line.FinishedAt++
	f.Line.FinalQuota = common.GetPointer(int64(8))
	insert(*f, false)
	f.Key = []any{"sync", 7, 4, "r2"}
	f.Line.SourceID++
	insert(*f, true)
	var rows []consumptionDetail
	require.NoError(t, tx.Order("day").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, common.GetPointer(int64(22160)), rows[0].FinalQuota)
	assert.Equal(t, common.GetPointer(int64(8)), rows[1].FinalQuota)
	assert.Equal(t, "6000", rows[0].Customer.Input.String())
	assert.Equal(t, common.GetPointer(int64(0)), rows[0].Upstream.Write30m)
	assert.Equal(t, common.GetPointer(0.8), rows[0].ContractRatio)
	assert.Equal(t, rows[0].PricingSnapshotID, rows[1].PricingSnapshotID)
	var prices []consumptionPricingSnapshot
	require.NoError(t, tx.Find(&prices).Error)
	require.Len(t, prices, 1)
	assert.Equal(t, f.Expression, prices[0].Expression)
	assert.False(t, prices[0].Current)
}

func TestConsumptionRetainsLegacyObjects(t *testing.T) {
	if os.Getenv("TEST_BILLING_REPORT_DSN") != "" {
		t.Skip("SQLite legacy startup fixture")
	}
	db, _, _ := setupBillingReportTest(t)
	for _, name := range []string{"billing_statement_months", "billing_review_guards"} {
		require.NoError(t, db.Exec("CREATE TABLE "+name+" (id INTEGER PRIMARY KEY)").Error)
		require.NoError(t, db.Exec("INSERT INTO "+name+" (id) VALUES (1)").Error)
	}
	require.NoError(t, migrateCustomerExportDB())
	job := CustomerExportJob{JobID: "retired", UserId: 7, JobType: retiredStatementVersionJobType, SlotId: 1, Artifact: "retained"}
	require.NoError(t, db.Create(&job).Error)
	require.NoError(t, db.Model(&CustomerExportSlot{}).Where("id=?", 1).Update("job_id", job.JobID).Error)
	require.NoError(t, migrateBillingEvidenceDB())
	require.NoError(t, prepareConsumptionSchema(db, 1609430400, 1609430400, true))
	require.NoError(t, migrateCustomerExportDB())
	for _, name := range []string{"billing_statement_months", "billing_review_guards"} {
		var count int64
		require.NoError(t, db.Table(name).Where("id=?", 1).Count(&count).Error)
		assert.EqualValues(t, 1, count)
	}
	require.NoError(t, db.Exec("CREATE TABLE daily_report_stages (comparison_rows bigint)").Error)
	require.NoError(t, prepareConsumptionSchema(db, 1609430400, 1609430400, true))
	require.True(t, db.Migrator().HasColumn("daily_report_stages", "comparison_rows"))
	var saved CustomerExportJob
	require.NoError(t, db.Where("job_id=?", job.JobID).Take(&saved).Error)
	assert.Equal(t, "retained", saved.Artifact)
	var slot CustomerExportSlot
	require.NoError(t, db.Take(&slot, 1).Error)
	assert.Equal(t, job.JobID, slot.JobID)
	var runnable []CustomerExportJob
	require.NoError(t, runnableCustomerExports(db).Where("job_id=?", job.JobID).Find(&runnable).Error)
	assert.Empty(t, runnable)
}

func TestConsumptionPartialSchemaStops(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, db.Migrator().CreateTable(&consumptionIdentity{}))
	require.NoError(t, db.Create(&consumptionIdentity{Day: 100, BusinessKey: "legacy", Digest: "a"}).Error)
	require.ErrorIs(t, installConsumptionSchema(db, 100, 200), errConsumptionPartition)
	assert.False(t, db.Migrator().HasTable(&consumptionDetail{}))
	var saved consumptionIdentity
	require.NoError(t, db.Take(&saved).Error)
	assert.Equal(t, "legacy", saved.BusinessKey)
}

// P1 storage fixtures use the same transaction body as the worker.
func insertConsumption(tx *gorm.DB, f consumptionFact) (bool, error) {
	source := consumptionLogs
	for source <= consumptionHours && !consumptionSourceMatches(source, f.Key[0]) {
		source++
	}
	c := consumptionChanges{day: consumptionDate(f.Line.FinishedAt), source: source}
	if err := c.write(tx, []consumptionFact{f}); err != nil {
		return false, err
	}
	if len(c.exceptions) > 0 {
		return false, errConsumptionConflict
	}
	return len(c.groups) > 0, nil
}

func TestConsumptionSchemaRejectsMissingColumn(t *testing.T) {
	t.Setenv("TEST_BILLING_REPORT_DSN", "")
	db := consumptionFixture(t)
	day := consumptionDate(time.Now().Unix())
	require.NoError(t, prepareConsumptionSchema(db, day, day, true))
	require.NoError(t, prepareConsumptionSchema(db, day, day, true))
	require.NoError(t, db.Exec("ALTER TABLE consumption_revisions DROP COLUMN upstream_revision").Error)
	require.ErrorIs(t, prepareConsumptionSchema(db, day, day, true), errConsumptionPartition)
}
