package service

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

func usageLogRecord(language string, row model.CustomerExportRow, scope customerExportScopeColumns) []string {
	net := row.Quota
	if row.EventType == "refund" {
		net = -net
	}
	values := map[string]string{
		"record_time": formatExportTimestamp(row.RecordTime), "request_id": exportCsvCellGuard(row.RequestId),
		"token_name": exportCsvCellGuard(row.TokenName), "customer_model": exportCsvCellGuard(row.CustomerModel),
		"net_amount": exportCurrencyAmount(strconv.FormatInt(net, 10), scope), "original_amount": exportCurrencyAmount(row.RecordedOriginal, scope),
		"group_ratio": exportRatio(row.GroupRatio), "contract_ratio": exportRatio(row.ContractRatio), "final_ratio": exportRatio(row.FinalRatio),
		"request_count": strconv.FormatInt(row.RequestCount, 10), "input_tokens": strconv.FormatInt(row.InputTokens, 10),
		"output_tokens": strconv.FormatInt(row.OutputTokens, 10), "cache_read_tokens": strconv.FormatInt(row.CacheReadTokens, 10),
		"billable_image_count": csvOptionalCount(row.BillableImageCount),
	}
	if scope.fieldVersion == billingUnitPriceExportFieldVersion {
		values["unit_price"] = csvBillingUnitPrices(language, row.BillingUnitPrices())
	}
	if row.InputTokensUnavailable {
		values["input_tokens"] = ""
	}
	if row.BillingUsageStatus == "unverified" {
		values["output_tokens"] = ""
	}
	values["is_stream"] = csvStream(language, row.IsStream)
	values["contract_id"] = csvIdentity(row.ContractID)
	values["contract_version"] = csvIdentity(row.ContractVersion)
	if row.ContractApplicable == "no" {
		values["contract_ratio"] = "1"
	}
	if row.BillableSeconds != nil {
		values["billable_seconds"] = row.BillableSeconds.String()
	}
	cacheCells, cacheNote := csvCacheWrites(language, row.CacheWrites, row.CacheWriteTokens)
	csvCacheWriteValues(values, cacheCells)
	if row.CacheReadUnknown {
		values["cache_read_tokens"] = ""
	}
	if row.BillingMode == model.BillingReconciliationModePerImage {
		values["input_tokens"], values["output_tokens"], values["cache_read_tokens"] = "", "", ""
		csvCacheWriteValues(values, [4]string{})
		cacheNote = ""
	}
	values["event_type"] = customerStatementExportValue(language, "event_type", row.EventType)
	values["billing_mode"] = customerStatementExportValue(language, "billing_mode", row.BillingMode)
	var expected, actual, delta string
	if settlement := row.ContractSettlement; settlement != nil {
		expected = exportCurrencyAmount(strconv.FormatInt(settlement.ExpectedQuota, 10), scope)
		actual = exportCurrencyAmount(strconv.FormatInt(settlement.ActualQuota, 10), scope)
		delta = exportCurrencyAmount(strconv.FormatInt(settlement.DeltaQuota, 10), scope)
	}
	reasons := customerExportEstimateReasons(language, row.EstimateReasons)
	durations := csvDurationNote(language, row.BillableDurations)
	var refundNote string
	if row.BillingUsageStatus == "unverified" {
		refundNote = csvText(language, "Model usage unverified", "模型用量未确认")
	}
	if row.ServiceTier != "" {
		refundNote = csvNotes(refundNote, csvText(language, "Service tier ", "服务档位 ")+row.ServiceTier)
	}
	if row.ModelPrechargedQuota != nil && row.SettlementDeltaQuota != nil {
		amount := exportCurrencyAmount(strconv.FormatInt(*row.ModelPrechargedQuota, 10), scope)
		delta := exportCurrencyAmount(strconv.FormatInt(*row.SettlementDeltaQuota, 10), scope)
		refundNote = csvNotes(refundNote, csvText(language, "Precharged amount ", "预扣金额 ")+amount,
			csvText(language, "Settlement adjustment ", "结算差额 ")+delta)
	}
	if row.ImageTaskFullyRefunded {
		refundNote = customerStatementExportValue(language, "event_type", "task_refunded_hold")
		if precharge := row.ImagePrecharge; precharge != nil {
			amount := exportCurrencyAmount(strconv.Itoa(precharge.Quota), scope)
			refundNote = csvNotes(refundNote, csvText(language, "Precharged amount ", "预扣金额 ")+amount)
			if precharge.ImageCount != nil {
				refundNote = csvNotes(refundNote, csvText(language, "Estimated image count ", "预算张数 ")+strconv.Itoa(*precharge.ImageCount))
			}
			if precharge.UnitPriceUSD != nil {
				price := strconv.FormatFloat(*precharge.UnitPriceUSD, 'f', -1, 64)
				label := csvText(language, "Precharge price per request ", "预扣单次价格 ")
				if row.BillingMode == model.BillingReconciliationModePerImage {
					label = csvText(language, "Precharge price per image ", "预扣单张价格 ")
				}
				refundNote = csvNotes(refundNote, label+price+" USD")
			}
		}
	}
	values["token_id"] = strconv.Itoa(row.TokenId)
	values["customer_id"] = strconv.Itoa(scope.CustomerId)
	values["customer_username"] = exportCsvCellGuard(scope.CustomerName)
	values["quota"] = strconv.FormatInt(row.Quota, 10)
	values["original_quota"] = row.RecordedOriginal
	lineItems := row.BillingLineItems
	if scope.fieldVersion == billingUnitPriceExportFieldVersion && row.PriceConversionBasis == "frozen_quota_conversion" {
		lineItems = ""
	}
	values["billing_line_items_usd"] = csvNotes(customerStatementPriceBreakdown(language, lineItems), durations, refundNote)
	values["counts_toward_customer_bill"] = csvStream(language, &row.CountsTowardBill)
	values["amount_unavailable_reasons"] = csvNotes(reasons, cacheNote)
	values["contract_expected_amount"], values["contract_actual_amount"], values["contract_delta_amount"] = expected, actual, delta
	fieldVersion := scope.fieldVersion
	if fieldVersion == 0 {
		fieldVersion = customerExportFieldVersion
	}
	values["field_version"] = strconv.Itoa(fieldVersion)
	values["job_id"] = scope.JobID
	values["currency"] = scope.Currency
	values["quota_per_unit"] = strconv.FormatFloat(scope.QuotaPerUnit, 'f', -1, 64)
	values["currency_rate"] = strconv.FormatFloat(scope.CurrencyRate, 'f', -1, 64)
	return csvProjection(adminUsageRecordExportColumns(fieldVersion), values)
}

var customerStatementExportValues = map[string]map[string][2]string{
	"billing_mode":               {"token": {"Per token", "按 Token"}, "per_call": {"Per call", "按次"}, model.BillingReconciliationModePerImage: {"Per image", "按张"}, "per_second": {"Per second", "按秒"}, model.BillingReconciliationModeDurationAndCount: {"Duration and quantity", "按时长和数量"}, model.ArkCacheBillingMode: {"Cache storage fee", "缓存存储费"}, "unknown": {"Not recorded", "未记录"}},
	"event_type":                 {"consume": {"Charge", "扣款"}, "refund": {"Refund", "退款"}, "task_refunded_hold": {"Customer-refunded task hold", "已退还客户的任务预扣"}},
	"original_source":            {"replayed": {"Verified replay", "核验复算"}, "unique_settlement_replay": {"Unique solution verified against the actual charge", "以实扣核验的唯一解"}},
	"contract_applicable":        {"yes": {"Applied", "已应用"}, "no": {"No contract discount", "无合同优惠"}, "unrecorded": {"Not recorded", "未记录"}, "unknown": {"Incomplete contract records", "合同记录不完整"}},
	"group_ratio_source":         {"group": {"Group", "分组倍率"}, "user_exclusive": {"Customer-specific group factor", "客户专属组倍率"}, "unknown": {"Not recorded", "未记录"}},
	"quality_status":             {"exact": {"Complete", "完整"}, "unrecorded": {"Not recorded", "未记录"}, "not_billing_event": {"Not a billing event", "非计费事件"}, "complete": {"Complete", "完整"}, "partial": {"Incomplete records", "记录不完整"}},
	"input_tokens_quality":       {"known": {"Recorded", "已记录"}, "unknown": {"Not recorded", "未记录"}},
	"billing_explanation_status": {"available": {"Available", "已记录"}, "unavailable": {"Insufficient historical price records", "历史单价记录不足"}, "not_applicable": {"Not applicable", "不适用"}},
	"line_label":                 {"Input": {"Input", "输入"}, "Output": {"Output", "输出"}, "Cache read": {"Cache read", "缓存读取"}, "Cache write": {"Cache write", "缓存写入"}, "Cache storage fee": {"Cache storage fee", "缓存存储费"}},
}

func customerStatementExportValue(language, column, value string) string {
	if labels, ok := customerStatementExportValues[column][value]; ok {
		if language == "zh" {
			return labels[1]
		}
		return labels[0]
	}
	return value
}

// Each event remains one row even when it has multiple metered line items.
// Unit prices retain their recorded USD basis and price quantity (e.g. 1M tokens).
func customerStatementPriceBreakdown(language, raw string) string {
	var lines []struct {
		customerBillingLine
		PriceQuantity int `json:"unit_price_quantity"`
	}
	if common.UnmarshalJsonStr(raw, &lines) != nil {
		return ""
	}
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		priceBasis := line.Unit
		if line.PriceQuantity > 0 {
			priceBasis = strconv.Itoa(line.PriceQuantity) + " " + line.Unit
		}
		parts = append(parts, fmt.Sprintf("%s: %g %s; %g USD / %s; %g USD",
			customerStatementExportValue(language, "line_label", line.Label), line.Quantity, line.Unit, line.UnitPrice, priceBasis, line.Subtotal))
	}
	return exportCsvCellGuard(strings.Join(parts, " | "))
}
