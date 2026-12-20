package service

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const customerStatementTotalBytes = int64(4) << 30
const customerStatementStoredPartBytes = statementScopedPartBytes + 64<<10

func SubmitCustomerStatement(ctx context.Context, actor int, f model.ConsumptionFilter, lang, snapshot string, options model.CustomerStatementOptions) (*model.CustomerExportJob, error) {
	if snapshot == "" || f.View != "self" && (f.View != "admin" || f.UserID <= 0) {
		return nil, ErrCustomerExportInvalidRequest
	}
	if options.Coverage == "" {
		options.Coverage = "complete"
	}
	if options.Coverage != "complete" && options.Coverage != "published" {
		return nil, ErrCustomerExportInvalidRequest
	}
	if options.DetailColumns == nil && !options.SummaryOnly {
		options.DetailColumns = []string{"price_expression"}
	}
	var err error
	if options.SummaryColumns, err = normalizeStatementColumns(options.SummaryColumns, summaryStatementOptions); err != nil {
		return nil, err
	}
	if options.DetailColumns, err = normalizeStatementColumns(options.DetailColumns, detailStatementOptions); err != nil {
		return nil, err
	}
	if options.SummaryOnly && len(options.DetailColumns) != 0 {
		return nil, ErrCustomerExportInvalidRequest
	}
	f.Group = "detail"
	reader := model.ScheduledConsumptionReader()
	state, err := StartConsumptionExport(ctx, reader, actor, f, common.GetTimestamp(), lang)
	if err != nil {
		return nil, err
	}
	if current, err := consumptionSnapshot(state.Selection); err != nil || current != snapshot {
		if err != nil {
			return nil, err
		}
		return nil, model.ErrConsumptionChanged
	}
	complete := len(state.Selection.Pins) == int((f.End-f.Start)/86400)
	for _, d := range state.Selection.Calendar {
		complete = complete && !d.Gap
	}
	if !complete && options.Coverage == "complete" {
		return nil, ErrCustomerExportInvalidRequest
	}
	display := currentConsumptionDisplay()
	if !display.valid() {
		return nil, ErrConsumptionDisplayUnavailable
	}
	store, err := currentExportObjectStore()
	if err != nil {
		return nil, err
	}
	target := state.Selection.Filter.UserID
	if options.CustomerName, err = model.CustomerStatementName(ctx, target); err != nil {
		return nil, err
	}
	filters := model.CustomerExportFilters{
		Consumption: &state.Selection, Statement: &options, StartTimestamp: f.Start,
		EndTimestamp: f.End, Timezone: model.UsageAnalyticsTimezone, Language: lang,
		FieldVersion: model.CustomerStatementFieldVersion, Currency: display.currency,
		QuotaPerUnit: display.quotaPerUSD, CurrencyRate: display.rate,
	}
	previous, err := model.FindReusableCustomerStatement(ctx, actor, target, filters)
	if err != nil {
		return nil, err
	}
	if previous != nil {
		if ok, err := reusableCustomerStatement(ctx, store, previous, filters); ok || err != nil {
			return previous, err
		}
	}
	job, created, err := model.CreateCustomerStatementJob(actor, target, filters, previous == nil)
	if err == nil && !created && job.Status == model.CustomerExportJobStatusSucceeded {
		if ok, err := reusableCustomerStatement(ctx, store, job, filters); ok || err != nil {
			return job, err
		}
		job, created, err = model.CreateCustomerStatementJob(actor, target, filters, false)
	}
	if err == nil && created {
		_, _, _ = EnqueueSystemTask(SystemTaskTypeCustomerExport, nil)
	}
	return job, err
}

func reusableCustomerStatement(ctx context.Context, store exportObjectStore, job *model.CustomerExportJob, filters model.CustomerExportFilters) (bool, error) {
	versioned, ok := store.(statementVersionedStore)
	if !ok {
		return false, nil
	}
	artifact := job.DecodeArtifact()
	if artifact == nil || artifact.StoreIdentity != store.ExportIdentity() ||
		checkCustomerStatementArtifact(ctx, filters.Consumption.Actor, job, artifact, filters) != nil {
		return false, nil
	}
	for _, file := range artifact.Files {
		if file.StorageVersion == "" {
			return false, nil
		}
		ok, err := versioned.headStatementVersion(ctx, file)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, model.MarkCustomerStatementFileUnavailable(ctx, job)
		}
	}
	now := common.GetTimestamp()
	if job.ExpiresAt <= now || artifact.ExpiresAt <= now {
		return false, nil
	}
	err := model.ScheduledConsumptionReader().Validate(ctx, filters.Consumption.Actor, *filters.Consumption, true)
	return err == nil, err
}

func normalizeStatementColumns(keys []string, columns []statementColumn) ([]string, error) {
	if len(keys) > len(columns) {
		return nil, ErrCustomerExportInvalidRequest
	}
	result := make([]string, 0, len(keys))
	for _, column := range columns {
		if slices.Contains(keys, column.key) {
			result = append(result, column.key)
		}
	}
	if len(result) != len(keys) {
		return nil, ErrCustomerExportInvalidRequest
	}
	return result, nil
}

func (w *ConsumptionCSV) writeStatementPart(ctx context.Context, actor int, next *ConsumptionExport, writer *customerExportCsvWriter) error {
	lang := reportLanguage(next.Language)
	columns := statementColumns(next.Parts == 0, w.statement)
	for _, column := range columns {
		writer.header = append(writer.header, lang.label(column.en, column.zh))
	}
	if err := writer.ensureShard(); err != nil {
		return err
	}
	s := next.Selection
	if next.Parts == 0 {
		// Summary rows use only the calendar entries that contributed pins.
		s.Calendar = make([]model.ConsumptionDate, 0, len(s.Pins))
		for _, d := range next.Selection.Calendar {
			if d.Status == "published" {
				s.Calendar = append(s.Calendar, d)
			}
		}
		s.Filter.Group = "total"
		for _, group := range []string{"total", "day"} {
			if group == "day" && s.Filter.End-s.Filter.Start == 86400 {
				break
			}
			if err := w.policy.waitForAdmission(ctx); err != nil {
				return err
			}
			s.Filter.Group = group
			page, _, err := w.reader.Read(model.WithLowPriorityDailyReport(ctx), actor, s, model.ConsumptionCursor{}, 400, &w.names)
			if err != nil {
				return err
			}
			if group == "total" && len(page.Rows) == 0 {
				page.Rows = []model.ConsumptionRow{{}}
			}
			if group == "total" && page.Rows[0].Usage != nil {
				next.StatementRows = page.Rows[0].Usage.Rows
			}
			for _, row := range page.Rows {
				if err := w.appendStatementRow(writer, lang, s, row, columns, true); err != nil {
					return err
				}
			}
		}
		next.Done = w.statement.SummaryOnly
		return nil
	}

	limit := statementScopedPartRows
	if w.policy.partRows > 0 {
		limit = min(limit, w.policy.partRows)
	}
	for written := 0; written < limit; {
		if err := w.policy.waitForAdmission(ctx); err != nil {
			return err
		}
		started := time.Now()
		rate := max(1, w.policy.currentRate())
		page, _, err := w.reader.Read(model.WithLowPriorityDailyReport(ctx), actor, s, next.Cursor, min(limit-written, statementExportMaxPageRows, max(1, rate/8)), &w.names)
		if err != nil {
			return err
		}
		for _, row := range page.Rows {
			err := w.appendStatementRow(writer, lang, s, row, columns, false)
			if errors.Is(err, errCustomerStatementExportPartFull) && written > 0 {
				return nil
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
		if !page.More {
			next.Done = true
			return nil
		}
	}
	return nil
}

func gzipStatementPart(ctx context.Context, path string, file model.CustomerExportArtifactFile, part int) (model.CustomerExportArtifactFile, string, error) {
	if part == 0 {
		file.FileName = "summary.csv"
		return file, path, nil
	}
	in, err := os.Open(path)
	if err != nil {
		return file, path, err
	}
	defer in.Close()
	out, err := os.Create(path + ".gz")
	if err != nil {
		return file, path, err
	}
	compressed := gzip.NewWriter(out)
	_, copyErr := io.Copy(compressed, in)
	if err := errors.Join(copyErr, compressed.Close(), out.Close(), ctx.Err()); err != nil {
		return file, path, err
	}
	info, err := os.Stat(out.Name())
	if err != nil {
		return file, path, err
	}
	digest, err := streamFileSha256(out.Name())
	if err != nil {
		return file, path, err
	}
	if err := os.Remove(path); err != nil {
		return file, path, err
	}
	file.FileName = fmt.Sprintf("details-part-%03d.csv.gz", part)
	file.SizeBytes, file.Sha256 = info.Size(), digest
	return file, out.Name(), nil
}

func checkCustomerStatementArtifact(ctx context.Context, actor int, job *model.CustomerExportJob, a *model.CustomerExportArtifact, f model.CustomerExportFilters) error {
	if f.Consumption == nil || f.Statement == nil || !model.SupportsCustomerStatementDownload(f.FieldVersion) ||
		len(a.Files) == 0 || (len(a.Files) == 1) != f.Statement.SummaryOnly ||
		a.SourceVersion != exportFileSeal(job, a) {
		return model.ErrConsumptionScope
	}
	var total int64
	for i, file := range a.Files {
		name := "summary.csv"
		if i > 0 {
			name = fmt.Sprintf("details-part-%03d.csv.gz", i)
		}
		if file.FileName != name || !exportFileBelongsTo(job.JobID, job.JobType, file) ||
			file.SizeBytes <= 0 || file.SizeBytes > customerStatementStoredPartBytes || file.SizeBytes > customerStatementTotalBytes-total {
			return model.ErrConsumptionScope
		}
		total += file.SizeBytes
	}
	if total != a.SizeBytes {
		return model.ErrConsumptionChanged
	}
	return model.ScheduledConsumptionReader().CheckArtifact(ctx, actor, *job, a.Files[0], f.Consumption.Filter, common.GetTimestamp())
}

func CustomerStatementDownloadFile(ctx context.Context, actor int, job *model.CustomerExportJob, part int) (model.CustomerExportArtifactFile, error) {
	a := job.DecodeArtifact()
	filters, err := job.DecodeFilters()
	if err != nil || a == nil || part < 0 || part >= len(a.Files) {
		return model.CustomerExportArtifactFile{}, model.ErrConsumptionScope
	}
	if err := checkCustomerStatementArtifact(ctx, actor, job, a, filters); err != nil {
		return model.CustomerExportArtifactFile{}, err
	}
	store, err := currentExportObjectStore()
	if err != nil || store.ExportIdentity() != a.StoreIdentity {
		return model.CustomerExportArtifactFile{}, ErrCustomerExportStorageUnavailable
	}
	file := a.Files[part]
	if file.StorageVersion != "" {
		ok, err := statementObjectExists(ctx, store, file)
		if err != nil {
			return model.CustomerExportArtifactFile{}, err
		}
		if !ok {
			if err := model.MarkCustomerStatementFileUnavailable(ctx, job); err != nil {
				return model.CustomerExportArtifactFile{}, err
			}
			return model.CustomerExportArtifactFile{}, model.ErrConsumptionChanged
		}
	} else if err := verifyExportFile(ctx, store, file); err != nil {
		if errors.Is(err, model.ErrConsumptionChanged) {
			if markErr := model.MarkCustomerStatementFileUnavailable(ctx, job); markErr != nil {
				return model.CustomerExportArtifactFile{}, markErr
			}
		}
		return model.CustomerExportArtifactFile{}, err
	}
	return file, checkCustomerStatementArtifact(ctx, actor, job, a, filters)
}

func statementInt(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}
