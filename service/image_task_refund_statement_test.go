package service

import (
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
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}))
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
