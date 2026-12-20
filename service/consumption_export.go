package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
)

// Persist alongside a private part only after upload succeeds. This structure
// never crosses the HTTP boundary or accepts an old statement cursor.
type ConsumptionExport struct {
	Version       int
	Selection     model.ConsumptionSelection
	Language      string
	Cursor        model.ConsumptionCursor
	Done          bool
	Parts         int
	StatementRows int64 `json:",omitempty"`
}

func StartConsumptionExport(ctx context.Context, r model.ConsumptionReader, actor int, f model.ConsumptionFilter, now int64, lang string) (ConsumptionExport, error) {
	if lang != "en" && lang != "zh" {
		return ConsumptionExport{}, model.ErrConsumptionScope
	}
	s, err := r.Select(ctx, actor, f, now)
	if err != nil {
		return ConsumptionExport{}, err
	}
	if err = r.Validate(ctx, actor, s, true); err != nil {
		return ConsumptionExport{}, err
	}
	return ConsumptionExport{Version: 3, Selection: s, Language: lang}, nil
}

// One execution shares the existing export admission policy and a bounded
// name cache. The caller discards the entire private part on any error.
type ConsumptionCSV struct {
	reader        model.ConsumptionReader
	policy        customerStatementExportPolicy
	names         model.ConsumptionNames
	display       consumptionDisplay
	statement     *model.CustomerStatementOptions
	detailColumns *[]string
}

// WritePart uses only its own staging directory. No partial file is
// returned on failure. The existing worker uploads and releases the part.
func (w *ConsumptionCSV) WritePart(ctx context.Context, actor int, state ConsumptionExport, workDir string) (ConsumptionExport, model.CustomerExportArtifactFile, string, error) {
	empty := model.CustomerExportArtifactFile{}
	if state.Version != 3 || state.Done || (state.Language != "en" && state.Language != "zh") {
		return state, empty, "", model.ErrConsumptionScope
	}
	if err := w.reader.Validate(ctx, actor, state.Selection, true); err != nil {
		return state, empty, "", err
	}
	if err := w.policy.waitForAdmission(ctx); err != nil {
		return state, empty, "", err
	}
	budget, err := w.policy.diskBudget(ctx, workDir)
	if err != nil || budget <= 0 {
		return state, empty, "", errCustomerStatementExportPressure
	}
	if w.statement != nil {
		required := int64(statementScopedPartBytes)
		if state.Parts > 0 {
			required += customerStatementStoredPartBytes
		}
		if budget < required {
			return state, empty, "", errCustomerStatementExportPressure
		}
		// The same rows must yield identical parts when a staged PUT is retried.
		budget = statementScopedPartBytes
	}
	dir, err := os.MkdirTemp(workDir, "consumption-")
	if err != nil {
		return state, empty, "", err
	}
	writer, err := newCustomerExportCsvWriter(dir, "consumption-v2", min(budget, statementScopedPartBytes))
	if err != nil {
		_ = os.Remove(dir)
		return state, empty, "", err
	}
	writer.shardIndex, writer.statementPart = state.Parts, true
	writer.gzipPart = w.statement != nil && state.Parts > 0
	keep := false
	defer func() {
		if !keep {
			writer.Cleanup()
		}
	}()
	next := state
	writeRows := w.writeRows
	if w.statement != nil {
		writeRows = w.writeStatementPart
	}
	if err := writeRows(ctx, actor, &next, writer); err != nil {
		return state, empty, "", err
	}
	files, paths, _, _, err := writer.Finish()
	if err != nil {
		return state, empty, "", err
	}
	file, path := files[0], paths[0]
	if w.statement != nil {
		file, path, err = gzipStatementPart(ctx, path, file, state.Parts)
		if err != nil {
			return state, empty, "", err
		}
	}
	if err := w.reader.Validate(ctx, actor, state.Selection, true); err != nil {
		return state, empty, "", err
	}
	keep = true
	next.Parts++
	return next, file, path, nil
}

func (w *ConsumptionCSV) writeRows(ctx context.Context, actor int, next *ConsumptionExport, writer *customerExportCsvWriter) error {
	s := next.Selection
	lang := reportLanguage(next.Language)
	upstream, detail := s.Filter.View == "upstream", s.Filter.Group == "detail"
	var customerColumns []statementColumn
	if w.detailColumns != nil && !upstream {
		customerColumns = selectExportColumns(allCustomerDetailColumns, allCustomerDetailOptions, *w.detailColumns)
		for _, column := range customerColumns {
			writer.header = append(writer.header, lang.label(column.en, column.zh))
		}
		if err := writer.ensureShard(); err != nil {
			return err
		}
	} else {
		if w.detailColumns != nil && upstream {
			detail = slices.Contains(*w.detailColumns, "request_type")
		}
		writer.header, _ = lang.record(model.ConsumptionRow{}, upstream, detail)
		for _, d := range s.Calendar {
			row := make([]string, len(writer.header))
			row[0], row[1], row[2] = lang.label("Coverage", "覆盖"), model.ConsumptionDateText(d.Day), lang.status(d)
			if err := writer.AppendRecord(row); err != nil {
				return err
			}
		}
	}
	limit := statementScopedPartRows
	if w.policy.partRows > 0 {
		limit = min(limit, w.policy.partRows)
	}
	written := 0
	for written < limit {
		if written > 0 {
			if err := w.policy.waitForAdmission(ctx); err != nil {
				return err
			}
		}
		started := time.Now()
		rate := max(1, w.policy.currentRate())
		page, _, err := w.reader.Read(model.WithLowPriorityDailyReport(ctx), actor, s, next.Cursor, min(limit-written, statementExportMaxPageRows, max(1, rate/8)), &w.names)
		if err != nil {
			return err
		}
		full := false
		for _, row := range page.Rows {
			if customerColumns != nil {
				err = w.appendStatementRow(writer, lang, s, row, customerColumns, false)
			} else {
				w.display.project(row.Charge)
				_, values := lang.record(row, upstream, detail)
				err = writer.AppendRecord(values)
			}
			if errors.Is(err, errCustomerStatementExportPartFull) && written > 0 {
				full = true
				break
			}
			if err != nil {
				return err
			}
			written++
			next.Cursor = row.After

		}
		if delay := time.Duration(len(page.Rows))*time.Second/time.Duration(rate) - time.Since(started); delay > 0 {
			if err := waitDailyReportBudget(ctx, delay); err != nil {
				return err
			}
		}
		if full {
			return nil
		}
		if !page.More {
			next.Done = true
			return nil
		}
	}
	return nil
}

type reportLanguage string

func (l reportLanguage) label(en, zh string) string {
	if l == "zh" {
		return zh
	}
	return en
}
func (l reportLanguage) status(d model.ConsumptionDate) string {
	status := d.Status
	if l == "zh" {
		status = map[string]string{"not_started": "未开始", "building": "计算中", "published": "已发布"}[status]
	}
	if d.Gap || d.Restricted {
		status += l.label(" / incomplete", " / 范围不完整")
	} else if d.Status == "published" && !d.SourceComplete {
		status += l.label(" / source coverage unconfirmed", " / 来源覆盖未确认")
	}
	if d.Unassigned > 0 {
		status += fmt.Sprintf(l.label(" / pending settlement %d", " / 待结算 %d 笔"), d.Unassigned)
	}
	if d.Failed {
		status += l.label(" / interrupted", " / 执行中断")
	}
	return status
}
func reportNumber[T int64 | float64](n *T) string {
	if n == nil {
		return ""
	}
	return fmt.Sprint(*n)
}

// CSV and mail use the same allowlist. Numeric cells preserve a known zero.
var consumptionMetricLabels = map[string]struct{ en, zh string }{
	"prompt_tokens":          {"Input tokens", "输入 Token"},
	"completion_tokens":      {"Output tokens", "输出 Token"},
	"cache_read_tokens":      {"Cache read tokens", "缓存读取 Token"},
	"cache_write_tokens":     {"Cache write tokens", "缓存写入 Token"},
	"cache_write_1h_tokens":  {"Write · 1h", "缓存写入 · 1 小时"},
	"cache_write_12h_tokens": {"Write · 12h", "缓存写入 · 12 小时"},
	"image_input_tokens":     {"Image input tokens", "图片输入 Token"},
	"image_output_tokens":    {"Image output tokens", "图片输出 Token"},
	"audio_input_tokens":     {"Audio input tokens", "音频输入 Token"},
	"audio_output_tokens":    {"Audio output tokens", "音频输出 Token"},
	"input":                  {"Input tokens", "输入 token"},
	"output":                 {"Output tokens", "输出 token"},
	"read":                   {"Cache read", "缓存读取"},
	"write":                  {"Cache write", "缓存写入"},
	"audio_read":             {"Cached audio tokens", "音频缓存读取 Token"},
	"write_5m":               {"Write · 5m", "缓存写入 · 5 分钟"},
	"write_30m":              {"Write · 30m", "缓存写入 · 30 分钟"},
	"write_1h":               {"Write · 1h", "缓存写入 · 1 小时"},
	"write_12h":              {"Write · 12h", "缓存写入 · 12 小时"},
	"image_input":            {"Image input tokens", "输入图片 Token"},
	"image_output":           {"Image output tokens", "输出图片 Token"},
	"audio_input":            {"Audio input tokens", "输入音频 Token"},
	"audio_output":           {"Audio output tokens", "输出音频 Token"},
	"reasoning":              {"Reasoning tokens", "推理 Token"},
	"image_read":             {"Cached image tokens", "图片缓存读取 Token"},
	"images":                 {"Images", "图片张数"},
	"token_hours":            {"Token hours", "Token·小时"},
	"seconds_micros":         {"Duration (µs)", "时长（微秒）"},
	"task_tokens":            {"Video generation tokens", "视频生成 Token"},
}

func formatRatio(value float64) string {
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(value, 'f', 7, 64), "0"), ".")
}

func (l reportLanguage) record(row model.ConsumptionRow, upstream, detail bool) (keys, values []string) {
	add := func(key, value string) { keys = append(keys, key); values = append(values, exportCsvCellGuard(value)) }
	id := func(n int64) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatInt(n, 10)
	}
	add(l.label("Record", "记录"), l.label("Consumption", "消费"))
	if upstream {
		values[0] = l.label("Upstream usage", "上游用量")
	}
	date := ""
	if row.Day > 0 {
		date = model.ConsumptionDateText(row.Day)
	}
	add(l.label("Date", "归属日"), date)
	add(l.label("Status", "状态"), "")
	add(l.label("Reference", "记录号"), row.Reference)
	if detail {
		dispatch := ""
		switch row.Dispatch {
		case "batch":
			dispatch = l.label("Batch", "批量")
		case "storage":
			dispatch = l.label("Cache storage", "缓存存储")
		case "regular":
			dispatch = l.label("Regular", "普通")
		}
		add(l.label("Request type", "调用方式"), dispatch)
	}
	if !upstream {
		completed, billingHour := id(row.FinishedAt), ""
		if detail && row.Dispatch == "storage" && row.FinishedAt > 0 {
			completed = ""
			billingHour = time.Unix(row.FinishedAt, 0).In(model.UsageAnalyticsZone()).Format("2006-01-02 15:04:05")
		}
		add(l.label("Completed (Unix)", "完成时间（Unix）"), completed)
		if detail {
			add(l.label("Billing hour (Beijing time)", "计费小时（北京时间）"), billingHour)
		}
		add(l.label("Customer ID", "客户 ID"), id(int64(row.UserID)))
		add(l.label("Customer", "客户"), row.Customer)

		add("Key ID", id(int64(row.TokenID)))
		add("Key", row.TokenName)
		add(l.label("Model", "模型"), row.Model)
		add(l.label("Billing mode", "计费方式"), row.Mode)
		add(l.label("Unit", "单位"), row.Unit)
		c := row.Charge
		if c == nil {
			c = &model.ConsumptionAmounts{}
		}
		var currencies, original, final, storage []string
		for _, entry := range c.Amounts {
			currencies = append(currencies, entry.Currency)
			suffix := ""
			if len(c.Amounts) > 1 {
				suffix = " " + entry.Currency
			}
			if entry.Original != nil {
				original = append(original, *entry.Original+suffix)
			}
			if entry.Final != nil {
				final = append(final, *entry.Final+suffix)
			}
			if entry.Storage != nil {
				storage = append(storage, *entry.Storage+suffix)
			}
		}
		add(l.label("Currency", "币种"), strings.Join(currencies, "; "))
		add(l.label("Amount before discount (defaults to amount due if missing)", "折前金额（原件未记录时按应付额度展示）"), strings.Join(original, "; "))

		if detail {
			discount := ""
			if c.ContractRatio != nil {
				ratio := *c.ContractRatio
				discount = l.label(formatRatio(ratio*100)+"% of price", formatRatio(ratio*10)+" 折")
				if ratio == 1 {
					discount = l.label("No discount", "无折扣")
				}
			}
			add(l.label("Contract discount", "合同折扣"), discount)
		}
		add(l.label("Amount due", "应付金额"), strings.Join(final, "; "))
		if !detail {
			add(l.label("Of which cache storage", "其中缓存存储费用"), strings.Join(storage, "; "))
		}
		add(l.label("Missing original", "缺折前金额"), id(c.MissingOriginal))

		add(l.label("Missing final", "缺最终金额"), id(c.MissingAmount))
		if detail {
			add(l.label("Price expression", "价格表达式"), c.Expression)
			add(l.label("Contract ID", "合同 ID"), id(c.ContractID))
			add(l.label("Contract version", "合同版本"), id(c.ContractVersion))
		}
		add(l.label("Contract ratio", "合同倍率"), reportNumber(c.ContractRatio))
		add(l.label("Group ratio", "分组倍率"), reportNumber(c.GroupRatio))
		add(l.label("Charged images", "计费图片数"), reportNumber(c.ChargedImages))
	}
	usage := func(prefix string, u *model.ConsumptionUsage, present bool) {
		calls := ""
		if u == nil {
			u = &model.ConsumptionUsage{}
		} else if present {
			calls = reportNumber(&u.Calls)
		}
		if present {
			add(prefix+l.label("rows", "贡献行数"), reportNumber(&u.Rows))
		} else {
			add(prefix+l.label("rows", "贡献行数"), "")
		}
		add(prefix+l.label("calls", "调用次数"), calls)
		add(prefix+l.label("pending", "待处理"), id(u.Pending))
		add(prefix+l.label("Calls without quantities", "仅记录调用次数"), id(u.MissingUsage))
		upstreamMetrics := model.ConsumptionMetrics()
		metrics := upstreamMetrics[:]
		if !upstream {
			metrics = model.CustomerConsumptionMetrics(detail)
		}
		for _, metric := range metrics {
			value := ""
			if n, ok := u.Values[metric]; ok {
				value = n.String()
			}
			label := consumptionMetricLabels[metric]
			title := prefix + l.label(label.en, label.zh)
			if !upstream && metric == "images" {
				title = prefix + l.label("Delivered images", "交付图片（张）")
			}
			if !upstream && model.IsConsumptionBillingComponent(metric) {
				title = l.label("Billed "+label.en, "计费"+strings.Replace(label.zh, " token", " Token", 1))
			}
			add(title, value)
		}
	}
	if !upstream {
		usage(l.label("Recorded ", "已记录"), row.Usage, row.Usage != nil)
		add(l.label("Usage scope", "用量范围"), l.label("Recorded values only. Media and cache may overlap. Do not add components.", "仅含已记录用量。媒体、缓存与总量可能重叠，分项请勿相加。"))
	} else {
		u := row.Upstream
		var meters *model.ConsumptionUsage
		if u == nil {
			u = &model.ConsumptionUpstream{}
		} else {
			meters = &u.Usage
		}
		add(l.label("Channel", "渠道"), id(int64(u.ChannelID)))
		add(l.label("Domain / IP", "域名 / IP"), u.Host)
		address := u.Address
		if strings.HasPrefix(address, "channel:") {
			address = ""
		}
		add(l.label("Historical address", "历史地址"), address)
		add(l.label("Test traffic", "测试流量"), strconv.FormatBool(u.Test))
		add(l.label("Provider model", "上游模型"), u.Provider)
		add(l.label("Protocol", "协议"), u.Protocol)
		status := u.ReceiptStatus
		if status == "pending" {
			status = l.label("Usage pending", "用量待确认")
		} else if u.Present {
			status = l.label("Recorded", "已记录")
		}
		add(l.label("Usage status", "用量状态"), status)
		add(l.label("Upstream completion (Unix)", "上游完成时间（Unix）"), id(u.FinishedAt))
		paired := ""
		if meters != nil {
			paired = reportNumber(&u.Paired)
		}
		add(l.label("Paired", "配对"), paired)
		usage(l.label("Upstream ", "上游 "), meters, u.Present)
	}
	return keys, values
}
