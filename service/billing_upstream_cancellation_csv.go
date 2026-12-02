package service

import (
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/model"
)

const upstreamCancellationExportFieldVersion = 34

func upstreamCancellationExportColumns(base []reconciliationCSVColumn, version int, summary bool) []reconciliationCSVColumn {
	if version != upstreamCancellationExportFieldVersion {
		return billingUnitPriceColumns(base, version)
	}
	columns := append(slices.Clone(base),
		reconciliationCSVColumn{"final_input", "Final upstream input tokens", "上游最终输入 Token"},
		reconciliationCSVColumn{"final_output", "Final upstream output tokens", "上游最终输出 Token"},
		reconciliationCSVColumn{"final_cache_read", "Final upstream cache read tokens", "上游最终缓存读取 Token"},
		reconciliationCSVColumn{"final_cache_write", "Final upstream cache write tokens", "上游最终缓存写入 Token"},
		reconciliationCSVColumn{"delta_input", "Input token difference", "输入 Token 差额"},
		reconciliationCSVColumn{"delta_output", "Output token difference", "输出 Token 差额"},
		reconciliationCSVColumn{"delta_cache_read", "Cache read token difference", "缓存读取 Token 差额"},
		reconciliationCSVColumn{"delta_cache_write", "Cache write token difference", "缓存写入 Token 差额"},
	)
	if summary {
		columns = append(columns,
			reconciliationCSVColumn{"interrupted", "Interrupted requests", "断流请求数"},
			reconciliationCSVColumn{"confirmed", "Confirmed interrupted requests", "已确认用量的断流请求数"},
			reconciliationCSVColumn{"pending", "Interrupted requests pending confirmation", "用量待确认的断流请求数"},
		)
		return billingUnitPriceColumns(columns, billingUnitPriceExportFieldVersion)
	}
	columns = append(columns,
		reconciliationCSVColumn{"usage_source", "Final upstream usage source", "上游最终用量来源"},
		reconciliationCSVColumn{"final_cache_5m", "Final 5m cache write tokens", "上游最终 5 分钟缓存写入 Token"},
		reconciliationCSVColumn{"final_cache_30m", "Final 30m cache write tokens", "上游最终 30 分钟缓存写入 Token"},
		reconciliationCSVColumn{"final_cache_1h", "Final 1h cache write tokens", "上游最终 1 小时缓存写入 Token"},
		reconciliationCSVColumn{"final_cache_12h", "Final 12h cache write tokens", "上游最终 12 小时缓存写入 Token"},
		reconciliationCSVColumn{"final_image_input", "Final image input tokens", "上游最终图片输入 Token"},
		reconciliationCSVColumn{"final_image_output", "Final image output tokens", "上游最终图片输出 Token"},
	)
	return billingUnitPriceColumns(columns, billingUnitPriceExportFieldVersion)
}

func setUpstreamUsageCSV(values map[string]string, prefix string, usage *model.UpstreamUsageTokens) {
	if usage == nil {
		return
	}
	values[prefix+"_input"] = strconv.FormatInt(usage.InputTokens, 10)
	values[prefix+"_output"] = strconv.FormatInt(usage.OutputTokens, 10)
	values[prefix+"_cache_read"] = strconv.FormatInt(usage.CacheReadTokens, 10)
	values[prefix+"_cache_write"] = strconv.FormatInt(usage.CacheWriteTokens, 10)
}

func setUpstreamCancellationDetailCSV(values map[string]string, language string, detail *model.UpstreamCancellationDetail) {
	if detail == nil {
		return
	}
	setUpstreamUsageCSV(values, "final", detail.Confirmed)
	setUpstreamUsageCSV(values, "delta", detail.Delta)
	switch detail.Source {
	case "sub2api":
		values["usage_source"] = "Sub2API"
	case "reported":
		values["usage_source"] = csvText(language, "Upstream stream", "上游流")
	default:
		values["usage_source"] = csvText(language, "Pending", "待核对")
	}
	if r := detail.Receipt; r != nil {
		values["final_cache_5m"] = csvOptionalCount(r.Cache5m)
		values["final_cache_30m"] = csvOptionalCount(r.Cache30m)
		values["final_cache_1h"] = csvOptionalCount(r.Cache1h)
		values["final_cache_12h"] = csvOptionalCount(r.Cache12h)
		values["final_image_input"] = csvOptionalCount(r.ImageInput)
		values["final_image_output"] = csvOptionalCount(r.ImageOutput)
	}
}

func setUpstreamCancellationSummaryCSV(values map[string]string, usage *model.UpstreamCancellationUsage) {
	if usage == nil {
		return
	}
	values["interrupted"] = strconv.FormatInt(usage.Requests, 10)
	values["confirmed"] = strconv.FormatInt(usage.Confirmed, 10)
	values["pending"] = strconv.FormatInt(usage.Requests-usage.Confirmed, 10)
	setUpstreamUsageCSV(values, "final", usage.Final)
	setUpstreamUsageCSV(values, "delta", usage.Delta)
}
