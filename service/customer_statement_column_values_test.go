package service

import (
	"encoding/csv"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerStatementCSVColumnValues(t *testing.T) {
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, model.UsageAnalyticsZone())
	scope := model.ConsumptionSelection{
		Filter: model.ConsumptionFilter{Start: day.Unix(), End: day.AddDate(0, 0, 1).Unix(), UserID: 101},
	}
	row := model.ConsumptionRow{
		Day: day.Unix(), FinishedAt: day.Add(19 * time.Hour).Unix(), Reference: "abc123",
		UserID: 101, Customer: "Historical name", TokenID: 8, TokenName: "Billing key",
		Dispatch: "batch", Model: "sample-model", Mode: "token", Unit: "token",
		Charge: &model.ConsumptionAmounts{
			FinalQuota: common.GetPointer(int64(1646)), OriginalQuota: common.GetPointer(int64(2000)),
			StorageQuota: common.GetPointer(int64(50)), MissingAmount: 3, MissingOriginal: 4,
			ContractID: 18, ContractVersion: 6, ContractRatio: common.GetPointer(.75), GroupRatio: common.GetPointer(.5),
			ChargedImages: common.GetPointer(int64(2)), Expression: "p * 0.75 +\nc * 3.75",
		},
		Usage: &model.ConsumptionUsage{Rows: 9, Calls: 7, MissingUsage: 2, Pending: 1, Values: map[string]json.Number{
			"prompt_tokens": "7028", "completion_tokens": "93", "cache_read_tokens": "4031", "cache_write_tokens": "5",
			"write_5m": "11", "write_30m": "12", "cache_write_1h_tokens": "0", "cache_write_12h_tokens": "14",
			"token_hours": "48", "image_input_tokens": "21", "image_output_tokens": "22", "audio_input_tokens": "23",
			"audio_output_tokens": "24", "images": "3", "seconds_micros": "25", "task_tokens": "26",
			"input": "2997", "output": "30", "read": "4031", "write": "32.5", "write_1h": "33", "write_12h": "34",
			"image_input": "35", "image_read": "36", "image_output": "37", "audio_input": "38", "audio_read": "39", "audio_output": "40",
		}},
	}
	worker := ConsumptionCSV{display: consumptionDisplay{"USD", 500000, 1}, statement: &model.CustomerStatementOptions{CustomerName: "Current name"}}
	write := func(t *testing.T, row model.ConsumptionRow, columns []statementColumn, lang reportLanguage, summary bool) [][]string {
		t.Helper()
		writer, err := newCustomerExportCsvWriter(t.TempDir(), "sample", 1<<20)
		require.NoError(t, err)
		t.Cleanup(writer.Cleanup)
		for _, column := range columns {
			writer.header = append(writer.header, lang.label(column.en, column.zh))
		}
		require.NoError(t, worker.appendStatementRow(writer, lang, scope, row, columns, summary))
		_, files, _, _, err := writer.Finish()
		require.NoError(t, err)
		data, err := os.ReadFile(files[0])
		require.NoError(t, err)
		records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(data), customerExportCsvBOM))).ReadAll()
		require.NoError(t, err)
		require.Len(t, records, 2)
		return records
	}
	t.Run("all summary columns in Chinese", func(t *testing.T) {
		rows := write(t, row, slices.Concat(summaryStatementColumns, summaryStatementOptions), "zh", true)
		assert.Equal(t, strings.Split("层级,客户ID,客户,起始日,结束日,账单日,币种,应付金额,明细数,调用数,缺金额数,时区,纳入天数,折前金额（原件未记录时按应付额度展示）,含存储费,待结算数,缺折前数,缺用量数,输入Token,输出Token,缓存读,缓存写,存储Token·时", ","), rows[0])
		assert.Equal(t, strings.Split("日小计,101,Current name,2026-12-05,2026-12-05,2026-12-05,USD,0.003292,9,7,3,Asia/Shanghai,1,0.004,0.0001,1,4,2,7028,93,4031,5,48", ","), rows[1])
	})
	t.Run("all detail columns in English", func(t *testing.T) {
		rows := write(t, row, slices.Concat(detailStatementColumns, detailStatementOptions), "en", false)
		assert.Equal(t, strings.Split("Billing date,Event time,Reference,Model,Key,Billing mode,Unit,Currency,Amount due,Input tokens,Output tokens,Cache read,Cache write,Cache write 5m,Cache write 30m,Cache write 1h,Cache write 12h,Storage token-hours,Customer ID,Customer,Key ID,Request type,Amount before discount (defaults to amount due if missing),Pending settlement,Contract ID,Contract ver,Contract ratio,Group ratio,Image in tokens,Image out tokens,Audio in tokens,Audio out tokens,Images delivered,Images billed,Duration μs,Video tokens,Billed input,Billed output,Billed cache read,Billed cache write,Billed cache write 1h,Billed cache write 12h,Billed image in,Billed image cache read,Billed image out,Billed audio in,Billed audio cache read,Billed audio out,Price expression", ","), rows[0])
		expected := strings.Split("2026-12-05,2026-12-05T19:00:00+08:00,abc123,sample-model,Billing key,By token,token,USD,0.003292,7028,93,4031,5,11,12,0,14,48,101,Historical name,8,Batch,0.004,Yes,18,6,0.75,0.5,21,22,23,24,3,2,25,26,2997,30,4031,32.5,33,34,35,36,37,38,39,40", ",")
		assert.Equal(t, append(expected, row.Charge.Expression), rows[1])
	})
	t.Run("unknown usage and known zero remain distinct", func(t *testing.T) {
		unknown := write(t, model.ConsumptionRow{}, summaryStatementColumns, "en", true)
		known := write(t, model.ConsumptionRow{
			Charge: &model.ConsumptionAmounts{FinalQuota: common.GetPointer(int64(0))},
			Usage:  &model.ConsumptionUsage{},
		}, summaryStatementColumns, "en", true)
		assert.Equal(t, []string{"", "", ""}, unknown[1][7:10])
		assert.Equal(t, []string{"0", "0", "0"}, known[1][7:10])
	})
	t.Run("cache storage preserves hour and unit", func(t *testing.T) {
		storage := model.ConsumptionRow{Day: day.Unix(), FinishedAt: day.Add(time.Hour).Unix(), Dispatch: "storage", Usage: &model.ConsumptionUsage{Values: map[string]json.Number{"token_hours": "48"}}}
		rows := write(t, storage, statementColumns(false, &model.CustomerStatementOptions{DetailColumns: []string{"storage_token_hours"}}), "en", false)
		assert.Equal(t, []string{"2026-12-05", "2026-12-05T01:00:00+08:00", "", "", "", "Cache storage", "token_hour", "USD", "", "48"}, rows[1])
	})
}
