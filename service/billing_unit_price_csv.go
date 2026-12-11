package service

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/model"
)

const billingUnitPriceExportFieldVersion = 33

var adminUsageRecordColumnsWithUnitPrice = billingUnitPriceColumns(adminUsageRecordColumns, billingUnitPriceExportFieldVersion)

func adminUsageRecordExportColumns(fieldVersion int) []reconciliationCSVColumn {
	if fieldVersion == billingUnitPriceExportFieldVersion {
		return adminUsageRecordColumnsWithUnitPrice
	}
	return adminUsageRecordColumns
}

func billingUnitPriceColumns(columns []reconciliationCSVColumn, fieldVersion int) []reconciliationCSVColumn {
	if fieldVersion != billingUnitPriceExportFieldVersion {
		return columns
	}
	return append(slices.Clone(columns), reconciliationCSVColumn{"unit_price", "Unit price", "单价"})
}

func csvBillingUnitPrices(language string, prices []model.BillingUnitPrice) string {
	parts := make([]string, 0, len(prices))
	for _, price := range prices {
		label, unit := price.Label, price.Unit
		if language == "zh" {
			if value := billingUnitPriceChineseLabels[label]; value != "" {
				label = value
			}
			if value := billingUnitPriceChineseUnits[unit]; value != "" {
				unit = value
			}
		}
		parts = append(parts, fmt.Sprintf("%s: %s USD / %d %s", label, strconv.FormatFloat(price.Price, 'f', -1, 64), price.Basis, unit))
	}
	return exportCsvCellGuard(strings.Join(parts, " | "))
}

var billingUnitPriceChineseLabels = map[string]string{
	"Input": "输入", "Text Input": "文本输入", "Output": "输出", "Model Price": "模型单价", "Per-call": "按次",
	"Cache Read": "缓存读取", "Cache read": "缓存读取", "Cache Write": "缓存写入", "Cache write": "缓存写入",
	"Cache Write (5m)": "5 分钟缓存写入", "Cache Write (1h)": "1 小时缓存写入", "Cache Write (12h)": "12 小时缓存写入",
	"Cache storage fee": "缓存存储费", "Image In": "图片输入", "Image Out": "图片输出", "Image Cache": "图片缓存读取",
	"Image Generation": "图片生成",
	"Audio In":         "音频输入", "Audio Cache": "音频缓存", "Audio Out": "音频输出", "Additional charge": "附加费用",
	"Precharge price per image": "预扣单张价格", "Precharge price per request": "预扣单次价格",
	"seconds": "时长", "duration": "时长", "duration_seconds": "时长",
}

var billingUnitPriceChineseUnits = map[string]string{
	"request": "次", "image": "张", "second": "秒", "token": "Token", "token-hour": "Token·小时",
	"count": "个", "character": "字符", "call": "次", "minute": "分钟", "hour": "小时",
}

func csvStatementSummaryUnitPrice(language string, prices []model.BillingUnitPrice) string {
	if len(prices) != 0 {
		return csvBillingUnitPrices(language, prices)
	}
	return csvText(language, "See statement details", "见逐笔明细")
}
