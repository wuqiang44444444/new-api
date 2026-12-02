package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func imageStatementRefundFixture(t *testing.T, mode string, occurredAt int64) (*model.Task, model.TaskBillingDelivery) {
	t.Helper()
	const hold = 7508
	task := newWorkerImageTask(7, hold)
	task.PrivateData.TokenId = task.AppID
	task.Properties.OriginModelName = "image-" + mode
	task.Status, task.BillingState = model.TaskStatusFailure, model.TaskBillingStateSettled
	task.SubmitTime, task.FinishTime = occurredAt-2, occurredAt-1
	initial := billingexpr.NewCalculation().Finish(hold)
	expression := `tier("fixed", fixed(0.15015015015015015))`
	if mode != model.BillingReconciliationModeUnknown {
		initial.BillingUnit = billingexpr.BillingUnitRequest
	}
	if mode == model.BillingReconciliationModePerImage {
		initial.ImageCount = common.GetPointer(1)
		initial.FixedPrice = common.GetPointer(0.15015015015015015)
		expression += "*image_count"
	}
	initial.OriginalQuota = common.GetPointer(75075)
	snapshot := tieredTestSnapshot(expression, hold)
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		GroupRatio: 1, InitialCalculation: initial, TieredSnapshot: snapshot,
		ContractFact: &hosttypes.ContractBillingFact{ContractId: 2, ContractVersion: 13, RatioUnits: 10_000_000},
	}
	task.PrivateData.AsyncBilling = &model.TaskAsyncBillingContext{State: model.TaskBillingStateSettled, TargetQuota: common.GetPointer(0)}
	target, clamp, err := frozenImageTaskViolationFee(task)
	require.NoError(t, err)
	require.Nil(t, clamp)
	require.Zero(t, target)
	task.Quota = target
	return task, model.TaskBillingDelivery{Event: "complete", BeforeQuota: hold, AfterQuota: target, CreatedAt: occurredAt, DeliveredAt: occurredAt + 1}
}

func TestImageFullRefundStatementLog(t *testing.T) {
	for _, mode := range []string{model.BillingReconciliationModePerImage, model.BillingReconciliationModePerCall, model.BillingReconciliationModeUnknown} {
		t.Run(mode, func(t *testing.T) {
			task, delivery := imageStatementRefundFixture(t, mode, 1100)
			delivery.DeliveredAt = 0
			log, err := BuildTaskBillingDeliveryLog(task, delivery)
			require.NoError(t, err)
			require.Equal(t, model.LogTypeConsume, log.Type)
			require.Zero(t, log.Quota)
			row := model.CustomerBillingLogRow(log)
			assert.True(t, row.ImageTaskFullyRefunded)
			assert.True(t, row.OriginalExact)
			assert.Equal(t, "0", row.RecordedOriginal)
			assert.Equal(t, mode, row.BillingMode)
			assert.EqualValues(t, 1, row.RequestCount)
			require.NotNil(t, row.ImagePrecharge)
			assert.Equal(t, delivery.BeforeQuota, row.ImagePrecharge.Quota)
			if mode == model.BillingReconciliationModePerImage {
				require.NotNil(t, row.BillableImageCount)
				assert.Zero(t, *row.BillableImageCount)
				require.NotNil(t, row.ImagePrecharge.ImageCount)
				assert.Equal(t, 1, *row.ImagePrecharge.ImageCount)
				require.NotNil(t, row.ImagePrecharge.UnitPriceUSD)
				assert.Equal(t, 0.15015015015015015, *row.ImagePrecharge.UnitPriceUSD)
			} else {
				assert.Nil(t, row.BillableImageCount)
				assert.Nil(t, row.ImagePrecharge.ImageCount)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		change func(*model.Task, *model.TaskBillingDelivery)
	}{
		{"free success", func(task *model.Task, event *model.TaskBillingDelivery) {
			task.Status = model.TaskStatusSuccess
			task.PrivateData.ImageTask.FreeModel = true
			event.BeforeQuota = 0
			zeroTaskCalculation(task, "free")
		}},
		{"violation fee", func(task *model.Task, event *model.TaskBillingDelivery) {
			task.PrivateData.ImageTask.ViolationFeePolicy = &model.TaskImageViolationFeePolicy{Enabled: true, BaseAmount: 0.01}
			task.PrivateData.ImageTask.ViolationMarker = true
			event.AfterQuota = 5000
			task.Quota = event.AfterQuota
			setTaskCalculation(task, billingexpr.NewCalculation().Finish(event.AfterQuota), "violation_fee")
		}},
		{"zero violation fee", func(task *model.Task, _ *model.TaskBillingDelivery) {
			task.PrivateData.AsyncBilling.CalculationSource = "violation_fee"
		}},
		{"partial release", func(_ *model.Task, event *model.TaskBillingDelivery) { event.AfterQuota = 1 }},
		{"refund operand mismatch", func(task *model.Task, _ *model.TaskBillingDelivery) {
			task.PrivateData.AsyncBilling.Calculation.Steps[0].Inputs[0] = "14"
		}},
		{"saturated settlement", func(task *model.Task, _ *model.TaskBillingDelivery) {
			task.PrivateData.AsyncBilling.QuotaClamp = &common.QuotaClamp{}
		}},
		{"no terminal proof", func(task *model.Task, _ *model.TaskBillingDelivery) {
			task.PrivateData.AsyncBilling.Calculation = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, delivery := imageStatementRefundFixture(t, model.BillingReconciliationModePerImage, 1100)
			tc.change(task, &delivery)
			log, err := BuildTaskBillingDeliveryLog(task, delivery)
			require.NoError(t, err)
			row := model.CustomerBillingLogRow(log)
			assert.False(t, row.ImageTaskFullyRefunded)
			assert.Nil(t, row.ImagePrecharge)
			assert.Empty(t, row.RecordedOriginal)
			assert.EqualValues(t, delivery.AfterQuota, row.Quota)
		})
	}
}

func TestImageFullRefundRecoversFrozenNativeMeter(t *testing.T) {
	for _, tt := range []struct {
		name     string
		usePrice bool
		n        float64
		mode     string
	}{
		{"fixed per image", true, 2, model.BillingReconciliationModePerImage},
		{"token", false, 0, model.BillingReconciliationModeToken},
		{"fixed with missing quantity", true, 0, model.BillingReconciliationModeUnknown},
		{"fixed with invalid quantity", true, 1.5, model.BillingReconciliationModeUnknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			task, delivery := imageStatementRefundFixture(t, model.BillingReconciliationModeUnknown, 1100)
			// Native reservations have a quota conversion without a serialized meter.
			task.PrivateData.BillingContext = &model.TaskBillingContext{
				InitialCalculation: billingexpr.NewCalculation().Finish(delivery.BeforeQuota),
				PerCallBilling:     tt.usePrice, ModelRatio: 2, ModelPrice: 0.01,
				OtherRatios: map[string]float64{"n": tt.n},
			}
			task.PrivateData.ImageTask.NativeRequest = &model.TaskNativeImageRequest{}
			task.PrivateData.ImageTask.Price = &hosttypes.PriceData{UsePrice: tt.usePrice, ModelRatio: 2, ModelPrice: 0.01}
			log, err := BuildTaskBillingDeliveryLog(task, delivery)
			require.NoError(t, err)
			row := model.CustomerBillingLogRow(log)
			assert.Equal(t, "0", row.RecordedOriginal)
			assert.Equal(t, tt.mode, row.BillingMode)
			require.NotNil(t, row.ImagePrecharge)
			if tt.mode == model.BillingReconciliationModePerImage {
				assert.Equal(t, common.GetPointer(2), row.ImagePrecharge.ImageCount)
				assert.Equal(t, common.GetPointer(0.01), row.ImagePrecharge.UnitPriceUSD)
			} else {
				assert.Nil(t, row.ImagePrecharge.ImageCount)
				assert.Nil(t, row.ImagePrecharge.UnitPriceUSD)
			}
		})
	}
}

func TestImageFullRefundRecoversUntieredTokenExpression(t *testing.T) {
	task, delivery := imageStatementRefundFixture(t, model.BillingReconciliationModeUnknown, 1100)
	snapshot := tieredTestSnapshot("p * 2", delivery.BeforeQuota)
	snapshot.EstimatedBillingUnit = billingexpr.BillingUnitToken
	task.PrivateData.BillingContext.TieredSnapshot = snapshot
	log, err := BuildTaskBillingDeliveryLog(task, delivery)
	require.NoError(t, err)
	row := model.CustomerBillingLogRow(log)
	assert.True(t, row.ImageTaskFullyRefunded)
	assert.Equal(t, "0", row.RecordedOriginal)
	assert.Equal(t, model.BillingReconciliationModeToken, row.BillingMode)
}

func TestImageFullRefundReplayRejectsConflictingSourceEvidence(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	prepareDailyReportExportTest(t)
	ctx := t.Context()
	now := time.Now().In(model.UsageAnalyticsZone())
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -2)
	start, end := day.Unix(), day.AddDate(0, 0, 1).Unix()-1
	cases := []string{"recorded-zero", "saturated", "auxiliary", "violation", "group-mismatch", "malformed-admin-info", "nonzero-original", "auxiliary-settlement"}
	for i, evidence := range cases {
		task, delivery := imageStatementRefundFixture(t, model.BillingReconciliationModePerImage, start+int64(i)+10)
		if evidence == "auxiliary-settlement" {
			task.Status = model.TaskStatusSuccess
			task.PrivateData.BillingContext.ContractFact.RatioUnits = 100_000_000
			calculation := billingexpr.NewCalculation()
			basis := task.PrivateData.BillingContext.TieredSnapshot.QuotaPerUnit
			calculation.Add("quota_conversion", "quota", 1, 1_000_000/basis, basis, 1_000_000)
			calculation.Add("group_ratio", "quota", 1, 1, 1)
			calculation.Add("contract_ratio", "quota", 0.1, 1, 0.1)
			calculation.Add("round", "quota", 0, 0.1)
			setTaskCalculation(task, calculation.Finish(0), "settlement")
		}
		require.NoError(t, db.Create(task).Error)
		delivery.TaskRowID = task.ID
		require.NoError(t, db.Create(&delivery).Error)
		log, err := BuildTaskBillingDeliveryLog(task, delivery)
		require.NoError(t, err)
		log.CreatedAt = delivery.CreatedAt
		log.RequestId = fmt.Sprintf("task-billing:%d:complete", task.ID)
		var metadata map[string]any
		require.NoError(t, common.UnmarshalJsonStr(log.Other, &metadata))
		admin, ok := metadata["admin_info"].(map[string]any)
		require.True(t, ok)
		delete(admin, model.StatementImageRefundModeLogKey)
		delete(admin, model.StatementImagePrechargeLogKey)
		if evidence != "recorded-zero" {
			delete(admin, model.StatementOriginalQuotaLogKey)
		}
		switch evidence {
		case "saturated":
			admin["quota_saturation"] = map[string]any{"kind": "overflow"}
		case "auxiliary", "auxiliary-settlement":
			metadata["fee_quota"] = 1
		case "violation":
			metadata["violation_fee"] = true
		case "group-mismatch":
			log.Group = "another-group"
		case "malformed-admin-info":
			metadata["admin_info"] = "broken"
		case "nonzero-original":
			admin[model.StatementOriginalQuotaLogKey] = 75075
		}
		raw, err := common.Marshal(metadata)
		require.NoError(t, err)
		log.Other = string(raw)
		require.NoError(t, db.Create(log).Error)
	}
	require.NoError(t, model.BuildBillingReportDay(ctx, start, "export-fixture", "runner", nil, nil))
	pinned, _, err := model.ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	rows, _, err := model.ReadBillingReportCustomerExportBatch(pinned, 7, model.CustomerExportFilters{StartTimestamp: start, EndTimestamp: end + 1}, 0, 100)
	require.NoError(t, err)
	require.Len(t, rows, len(cases))
	assert.True(t, rows[0].ImageTaskFullyRefunded)
	last := rows[len(rows)-1]
	for _, row := range rows[1 : len(rows)-1] {
		assert.False(t, row.ImageTaskFullyRefunded)
		assert.Empty(t, row.RecordedOriginal)
		assert.Contains(t, row.EstimateReasons, "invalid_facts")
	}
	diagnostics, err := model.BillingReportDiagnosticLines(ctx, start, 0)
	require.NoError(t, err)
	require.Len(t, diagnostics, len(cases)-2)
	for _, diagnostic := range diagnostics {
		assert.Equal(t, model.BillingOriginalReplayUnverified, diagnostic.ReplayIssue)
		assert.Empty(t, diagnostic.CurrentOriginal)
	}
	assert.False(t, last.ImageTaskFullyRefunded)
	require.NotNil(t, last.ContractSettlement)
	assert.EqualValues(t, 1, last.ContractSettlement.ExpectedQuota)
	assert.Zero(t, last.ContractSettlement.ActualQuota)
	page, err := model.GetLogCursorPage(ctx, 7, model.LogFilter{StartTimestamp: start, EndTimestamp: end}, "start", 1, 20, 0, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, page.DetailRefs, len(cases))
	for i, ref := range page.DetailRefs {
		detail, err := model.GetLogCursorDetail(ctx, 7, ref)
		require.NoError(t, err)
		row := model.CustomerBillingLogRow(detail)
		if page.Items[i].CreatedAt == start+10 {
			assert.True(t, row.ImageTaskFullyRefunded)
			assert.Equal(t, "0", row.RecordedOriginal)
			assert.Equal(t, common.GetPointer(int64(0)), row.BillableImageCount)
			require.NotNil(t, row.ImagePrecharge)
			assert.Equal(t, 7508, row.ImagePrecharge.Quota)
		} else if page.Items[i].CreatedAt < start+10+int64(len(cases)-1) {
			assert.False(t, row.ImageTaskFullyRefunded)
			assert.Empty(t, row.RecordedOriginal)
			assert.Contains(t, row.EstimateReasons, model.BillingEstimateInvalidFacts)
			assert.Nil(t, row.ImagePrecharge)
		}
	}
}

func TestImageFullRefundRebuildPublishesSameVersion(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.Token{}))
	prepareDailyReportExportTest(t)
	ctx := t.Context()
	now := time.Now().In(model.UsageAnalyticsZone())
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -2)
	start, end := day.Unix(), day.AddDate(0, 0, 1).Unix()-1
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "fixture", Quota: 100000}).Error)

	var deliveries []model.TaskBillingDelivery
	var oldLogs []model.Log
	for i, mode := range []string{model.BillingReconciliationModePerImage, model.BillingReconciliationModePerCall} {
		task, delivery := imageStatementRefundFixture(t, mode, start+int64(i)+10)
		if mode == model.BillingReconciliationModePerImage {
			task.PrivateData.BillingContext.InitialCalculation.BillingUnit = ""
		} else {
			task.SubmitTime, task.FinishTime = start-2, start-1
		}
		require.NoError(t, db.Create(task).Error)
		delivery.TaskRowID = task.ID
		deliveries = append(deliveries, delivery)
		log, err := BuildTaskBillingDeliveryLog(task, delivery)
		require.NoError(t, err)
		log.CreatedAt = delivery.CreatedAt
		log.RequestId = fmt.Sprintf("task-billing:%d:complete", task.ID)
		// Generate pre-fix source logs and keep them byte-identical through publication.
		var metadata map[string]any
		require.NoError(t, common.UnmarshalJsonStr(log.Other, &metadata))
		admin, ok := metadata["admin_info"].(map[string]any)
		require.True(t, ok)
		delete(admin, model.StatementOriginalQuotaLogKey)
		delete(admin, model.StatementImageRefundModeLogKey)
		delete(admin, model.StatementImagePrechargeLogKey)
		raw, err := common.Marshal(metadata)
		require.NoError(t, err)
		log.Other = string(raw)
		require.NoError(t, db.Create(log).Error)
		oldLogs = append(oldLogs, *log)
	}
	charged := model.Log{UserId: 7, TokenId: 7, ChannelId: 42, ModelName: "paid", Type: model.LogTypeConsume,
		CreatedAt: start + 20, RequestId: "ordinary-paid", Quota: 80,
		Other: `{"group_ratio":0.8,"contract_applicable":false,"model_ratio":1,"admin_info":{"statement_original_quota":100}}`}
	require.NoError(t, db.Create(&charged).Error)

	const taskID, runner = "export-fixture", "runner"
	require.NoError(t, model.BuildBillingReportDay(ctx, start, taskID, runner, nil, nil))
	pinned, oldReport, err := model.ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	require.Equal(t, 1, oldReport.PublishedDays)
	filters := model.CustomerExportFilters{StartTimestamp: start, EndTimestamp: end + 1}
	oldRows, _, err := model.ReadBillingReportCustomerExportBatch(pinned, 7, filters, 0, 100)
	require.NoError(t, err)
	require.Len(t, oldRows, 3)
	require.Empty(t, oldRows[0].RecordedOriginal)
	require.Contains(t, oldRows[0].EstimateReasons, model.BillingOriginalReplayUnverified)

	require.NoError(t, db.Create(&deliveries).Error)
	inventory, err := model.InspectCustomerOriginalReplay(ctx, day, 7)
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"per_image": 1, "per_call": 1}, inventory.ImageFullRefundsByMode)
	assert.Equal(t, map[string]int64{day.Format(time.DateOnly): 1, day.AddDate(0, 0, -1).Format(time.DateOnly): 1}, inventory.ImageFullRefundUsageDates)
	require.NoError(t, model.RequestBillingReportRebuild(ctx, day.Format(time.DateOnly)))
	// The normal worker closes yesterday before processing an older request.
	for range 2 {
		require.NoError(t, runDailyReport(ctx, &model.SystemTask{TaskID: taskID}, runner, func(ctx context.Context) error { return ctx.Err() }))
	}
	pinned, report, err := model.ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	assert.Equal(t, 1, report.PublishedDays)
	require.NotEqual(t, oldReport.Version, report.Version)
	var versions []int
	require.NoError(t, db.Table("billing_report_generations").Distinct().Pluck("original_replay_version", &versions).Error)
	assert.Equal(t, []int{model.CustomerOriginalReplayVersion}, versions)
	diagnostics, err := model.BillingReportDiagnosticLines(ctx, start, 0)
	require.NoError(t, err)
	require.Len(t, diagnostics, len(oldLogs))
	for i, diagnostic := range diagnostics {
		assert.EqualValues(t, oldLogs[i].Id, diagnostic.SourceID)
		assert.True(t, diagnostic.PreviousOriginalMissing)
		assert.Equal(t, "0", diagnostic.CurrentOriginal)
		assert.Empty(t, diagnostic.ReplayIssue)
	}

	statement, err := model.GetBillingCustomerStatement(pinned, 7, start, end, "api_key", 0, "", "")
	require.NoError(t, err)
	require.Len(t, statement.Groups, 1)
	require.Len(t, statement.Groups[0].Models, 3)
	assert.EqualValues(t, 80, statement.Summary.NetQuota)
	require.NotNil(t, statement.OriginalQuota)
	require.NotNil(t, statement.DiscountQuota)
	assert.EqualValues(t, 100, *statement.OriginalQuota)
	assert.EqualValues(t, 20, *statement.DiscountQuota)
	assert.Empty(t, statement.EstimateReasons)
	assert.EqualValues(t, 3, statement.Summary.Requests)
	assert.Zero(t, statement.Summary.BillableCalls)
	assert.EqualValues(t, 1, statement.Summary.RefundedCalls)
	require.NotNil(t, statement.Summary.BillableImages)
	assert.Zero(t, *statement.Summary.BillableImages)
	assert.Zero(t, statement.Summary.BillableImageMissingRows)

	period, err := model.ResolveUsageAnalyticsPeriod("day", day.Format(time.DateOnly), now.Unix())
	require.NoError(t, err)
	usage, manifest, err := model.GetPublishedUsageCustomerByBillingMode(ctx, period, 7, "image-per_image")
	require.NoError(t, err)
	require.NotEmpty(t, manifest.PublishedDays)
	require.Len(t, usage.Keys, 1)
	require.Len(t, usage.Keys[0].Models, 1)
	imageUsage := usage.Keys[0].Models[0]
	assert.Equal(t, model.BillingReconciliationModePerImage, imageUsage.BillingMode)
	assert.True(t, imageUsage.Total.ImageCountKnown)
	assert.Zero(t, imageUsage.Total.ImageCount)

	filters.BillingMode = model.BillingReconciliationModePerImage
	rows, _, err := model.ReadBillingReportCustomerExportBatch(pinned, 7, filters, 0, 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].BillableImageCount)
	assert.Zero(t, *rows[0].BillableImageCount)
	assert.Equal(t, "0", rows[0].RecordedOriginal)
	assert.True(t, rows[0].ImageTaskFullyRefunded)
	require.NotNil(t, rows[0].ImagePrecharge)
	assert.Equal(t, 7508, rows[0].ImagePrecharge.Quota)
	assert.Equal(t, common.GetPointer(1), rows[0].ImagePrecharge.ImageCount)
	assert.Equal(t, common.GetPointer(0.15015015015015015), rows[0].ImagePrecharge.UnitPriceUSD)
	assert.Empty(t, rows[0].EstimateReasons)
	assert.Equal(t, "not_applicable", rows[0].ExplanationStatus)
	record := customerStatementDetailRecord("zh", rows[0], customerExportScopeColumns{Currency: "TOKENS", CurrencyRate: 1, QuotaPerUnit: 500000}, false)
	cells := reconciliationTestCells(t, customerStatementDetailColumns, record)
	assert.Contains(t, cells["notes"], "已退还客户的任务预扣")
	assert.Contains(t, cells["notes"], "预扣金额 7508")
	assert.Contains(t, cells["notes"], "预算张数 1")
	assert.Contains(t, cells["notes"], "预扣单张价格 0.15015015015015015 USD")
	assert.Contains(t, cells["notes"], "核验复算")

	page, err := model.GetLogCursorPage(ctx, 7, model.LogFilter{StartTimestamp: start, EndTimestamp: end}, "start", 1, 20, 0, common.RoleCommonUser)
	require.NoError(t, err)
	var detailRef string
	for i, item := range page.Items {
		if item.RequestId == oldLogs[0].RequestId {
			detailRef = page.DetailRefs[i]
			break
		}
	}
	require.NotEmpty(t, detailRef)
	cursorDetail, err := model.GetLogCursorDetail(ctx, 7, detailRef)
	require.NoError(t, err)
	projection := model.CustomerBillingLogRow(cursorDetail)
	assert.True(t, projection.ImageTaskFullyRefunded)
	assert.Equal(t, model.BillingReconciliationModePerImage, projection.BillingMode)
	assert.Equal(t, common.GetPointer(int64(0)), projection.BillableImageCount)
	assert.Equal(t, rows[0].ImagePrecharge, projection.ImagePrecharge)
	assert.NotContains(t, cursorDetail.Other, "admin_info")

	details, err := model.GetBillingStatementLogs(pinned, model.BillingStatementLogFilter{UserId: 7, Start: start, End: end, BillingMode: filters.BillingMode}, 1, 20, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, details.Items, 1)
	assert.Equal(t, rows[0], model.CustomerBillingLogRow(details.Items[0]))
	upstream, err := model.GetUpstreamBillingDetails(pinned, model.UpstreamBillingDetailFilter{Start: start, End: end, BillingMode: filters.BillingMode}, 1, 20, false)
	require.NoError(t, err)
	require.Len(t, upstream.Items, 1)
	assert.Equal(t, "task_refunded_hold", upstream.Items[0].Event)
	assert.Equal(t, "0", upstream.Items[0].OriginalExactQuota)
	assert.False(t, upstream.Items[0].BillableImageMissing)

	// Live export filters must be applied after the frozen task proves its meter.
	source, err := model.NextCustomerExportLogBatch(ctx, model.CustomerExportBatchParams{UserId: 7, StartTimestamp: start, EndTimestamp: end + 1, UpperId: int64(charged.Id), Limit: 100})
	require.NoError(t, err)
	live, err := model.BuildCustomerExportRows(ctx, source, "", filters.BillingMode, nil)
	require.NoError(t, err)
	require.Len(t, live, 1)
	assert.Equal(t, "0", live[0].RecordedOriginal)
	for _, previous := range oldLogs {
		var saved model.Log
		require.NoError(t, db.First(&saved, previous.Id).Error)
		assert.Equal(t, previous.Other, saved.Other)
		assert.Zero(t, saved.Quota)
	}
	var user model.User
	require.NoError(t, db.First(&user, 7).Error)
	assert.Equal(t, 100000, user.Quota)
}
