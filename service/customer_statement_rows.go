package service

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/model"
)

var summaryStatementColumns = []statementColumn{
	{"level", "Level", "层级"},
	{"customer_id", "Customer ID", "客户ID"},
	{"customer_name", "Customer", "客户"},
	{"start", "Start date", "起始日"},
	{"end", "End date", "结束日"},
	{"day", "Billing date", "账单日"},
	{"currency", "Currency", "币种"},
	{"amount", "Amount due", "应付金额"},
	{"rows", "Rows", "明细数"},
	{"calls", "Calls", "调用数"},
	{"missing_amount", "Missing charge rows", "缺金额数"},
}

var detailStatementColumns = []statementColumn{
	{"day", "Billing date", "账单日"},
	{"event_time", "Event time", "发生时间"},
	{"reference", "Reference", "记录号"},
	{"model", "Model", "模型"},
	{"key", "Key", "Key"},
	{"mode", "Billing mode", "计费方式"},
	{"unit", "Unit", "单位"},
	{"currency", "Currency", "币种"},
	{"amount", "Amount due", "应付金额"},
}

var allCustomerDetailColumns = slices.Concat(detailStatementColumns, []statementColumn{
	{"customer_id", "Customer ID", "客户ID"},
	{"customer_name", "Customer", "客户"},
})

var allCustomerDetailOptions = slices.DeleteFunc(slices.Clone(detailStatementOptions), func(column statementColumn) bool {
	return column.key == "customer_id" || column.key == "customer_name"
})

var upstreamDetailOptions = []statementColumn{{"request_type", "Request type", "调用方式"}}

var statementMetric = map[string]string{
	"input_tokens": "prompt_tokens", "output_tokens": "completion_tokens",
	"cache_read": "cache_read_tokens", "cache_write": "cache_write_tokens",
	"cache_write_5m": "write_5m", "cache_write_30m": "write_30m",
	"cache_write_1h": "cache_write_1h_tokens", "cache_write_12h": "cache_write_12h_tokens",
	"storage_token_hours": "token_hours", "image_input_tokens": "image_input_tokens",
	"image_output_tokens": "image_output_tokens", "audio_input_tokens": "audio_input_tokens",
	"audio_output_tokens": "audio_output_tokens", "delivered_images": "images",
	"duration_micros": "seconds_micros", "video_tokens": "task_tokens",
	"billed_input": "input", "billed_output": "output", "billed_cache_read": "read",
	"billed_cache_write": "write", "billed_cache_write_1h": "write_1h",
	"billed_cache_write_12h": "write_12h", "billed_image_input": "image_input",
	"billed_image_cache_read": "image_read", "billed_image_output": "image_output",
	"billed_audio_input": "audio_input", "billed_audio_cache_read": "audio_read", "billed_audio_output": "audio_output",
}

func statementColumns(summary bool, options *model.CustomerStatementOptions) []statementColumn {
	base, optional, keys := detailStatementColumns, detailStatementOptions, options.DetailColumns
	if summary {
		base, optional, keys = summaryStatementColumns, summaryStatementOptions, options.SummaryColumns
	}
	return selectExportColumns(base, optional, keys)
}

func selectExportColumns(base, optional []statementColumn, keys []string) []statementColumn {
	result := make([]statementColumn, 0, len(base)+len(keys))
	result = append(result, base...)
	for _, key := range keys {
		for _, column := range optional {
			if column.key == key {
				result = append(result, column)
				break
			}
		}
	}
	return result
}

func (w *ConsumptionCSV) appendStatementRow(writer *customerExportCsvWriter, lang reportLanguage, s model.ConsumptionSelection, row model.ConsumptionRow, columns []statementColumn, summary bool) error {
	var zeroAmounts model.ConsumptionAmounts
	charge := row.Charge
	if charge == nil {
		charge = &zeroAmounts
	}
	usage := row.Usage
	if usage == nil {
		usage = &model.ConsumptionUsage{}
	}
	w.display.project(charge)
	var money model.ConsumptionCurrencyAmount
	if len(charge.Amounts) > 0 {
		money = charge.Amounts[0]
	}
	if summary {
		row.UserID = s.Filter.UserID
		row.Customer = w.statement.CustomerName
	}
	value := func(key string) string {
		if meter, ok := statementMetric[key]; ok {
			return string(usage.Values[meter])
		}
		switch key {
		case "level":
			if row.Day > 0 {
				return lang.label("Day subtotal", "日小计")
			}
			return lang.label("Period total", "期间合计")
		case "customer_id":
			return statementInt(row.UserID)
		case "customer_name":
			return row.Customer
		case "start":
			return model.ConsumptionDateText(s.Filter.Start)
		case "end":
			return model.ConsumptionDateText(s.Filter.End - 1)
		case "day":
			if row.Day > 0 {
				return model.ConsumptionDateText(row.Day)
			}
		case "event_time":
			if row.FinishedAt > 0 {
				return time.Unix(row.FinishedAt, 0).In(model.UsageAnalyticsZone()).Format(time.RFC3339)
			}
		case "reference":
			return row.Reference
		case "model":
			return row.Model
		case "key":
			return row.TokenName
		case "key_id":
			return statementInt(row.TokenID)
		case "mode":
			if row.Dispatch == "storage" && row.Mode == "" {
				return lang.label("Cache storage", "缓存存储")
			}
			switch row.Mode {
			case "token":
				return lang.label("By token", "按 Token")
			case "per_call":
				return lang.label("Per call", "按次")
			case "per_image":
				return lang.label("Per image", "按张")
			case "per_second":
				return lang.label("Per second", "按秒")
			case "cache_storage":
				return lang.label("Cache storage", "缓存存储")
			case "duration_and_count":
				return lang.label("Duration and quantity", "时长与数量")
			default:
				return row.Mode
			}
		case "unit":
			if row.Dispatch == "storage" && row.Unit == "" && usage.Values["token_hours"] != "" {
				return "token_hour"
			}
			return row.Unit
		case "request_type":
			switch row.Dispatch {
			case "regular":
				return lang.label("Regular", "普通")
			case "batch":
				return lang.label("Batch", "批量")
			case "storage":
				return lang.label("Cache storage", "缓存存储")
			}
		case "currency":
			return w.display.currency
		case "amount":
			return commonString(money.Final)
		case "original_amount":
			return commonString(money.Original)
		case "storage_amount":
			return commonString(money.Storage)
		case "rows":
			if row.Usage != nil {
				return strconv.FormatInt(usage.Rows, 10)
			}
		case "calls":
			if row.Usage != nil {
				return strconv.FormatInt(usage.Calls, 10)
			}
		case "missing_amount":
			return strconv.FormatInt(charge.MissingAmount, 10)
		case "missing_original_rows":
			return strconv.FormatInt(charge.MissingOriginal, 10)
		case "missing_usage_calls":
			return strconv.FormatInt(usage.MissingUsage, 10)
		case "pending_rows":
			return strconv.FormatInt(usage.Pending, 10)
		case "pending_settlement":
			if usage.Pending > 0 {
				return lang.label("Yes", "是")
			}
			return lang.label("No", "否")
		case "contract_id":
			return statementID(charge.ContractID)
		case "contract_version":
			return statementID(charge.ContractVersion)
		case "contract_ratio":
			return reportNumber(charge.ContractRatio)
		case "group_ratio":
			return reportNumber(charge.GroupRatio)
		case "charged_images":
			return reportNumber(charge.ChargedImages)
		case "price_expression":
			return charge.Expression
		case "timezone":
			return model.UsageAnalyticsTimezone
		case "included_days":
			if row.Day > 0 {
				return "1"
			}
			return fmt.Sprint(len(s.Pins))
		}
		return ""
	}
	cells := make([]string, len(columns))
	for i, column := range columns {
		cells[i] = exportCsvCellGuard(value(column.key))
	}
	return writer.AppendRecord(cells)
}

func statementID(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

func commonString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
