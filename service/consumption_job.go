package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

func SubmitConsumptionExport(ctx context.Context, actor int, f model.ConsumptionFilter, lang, snapshot string) (*model.CustomerExportJob, error) {
	state, err := StartConsumptionExport(ctx, model.ScheduledConsumptionReader(), actor, f, common.GetTimestamp(), lang)
	if err != nil {
		return nil, err
	}
	if snapshot != "" {
		current, err := consumptionSnapshot(state.Selection)
		if err != nil {
			return nil, err
		}
		if current != snapshot {
			return nil, model.ErrConsumptionChanged
		}
	}
	if _, err := currentExportObjectStore(); err != nil {
		return nil, err
	}
	kind := model.CustomerExportJobTypeConsumption
	filters := model.CustomerExportFilters{Consumption: &state.Selection, StartTimestamp: f.Start, EndTimestamp: f.End, Timezone: model.UsageAnalyticsTimezone, Language: lang, FieldVersion: customerExportFormatVersion(kind)}
	if f.View != "upstream" {
		display := currentConsumptionDisplay()
		if !display.valid() {
			return nil, model.ErrConsumptionScope
		}
		filters.Currency, filters.QuotaPerUnit, filters.CurrencyRate = display.currency, display.quotaPerUSD, display.rate
	}
	job, created, err := model.CreateCustomerExportJob(actor, state.Selection.Filter.UserID, kind, filters)
	if err == nil && created {
		_, _, _ = EnqueueSystemTask(SystemTaskTypeCustomerExport, nil)
	}
	return job, err
}

// The persisted cursor trails the staged object by at most one part.
// Resume an interrupted PUT only for the same input, owner and byte digest.
func executeConsumptionExport(ctx context.Context, job *model.CustomerExportJob, filters model.CustomerExportFilters, workDir string, policy customerStatementExportPolicy) (*model.CustomerExportArtifact, error) {
	if filters.Consumption == nil {
		return nil, model.ErrConsumptionScope
	}
	reader, err := model.ConsumptionExportReader(ctx)
	if err != nil {
		return nil, errCustomerStatementExportPressure
	}
	state := ConsumptionExport{Version: 3, Language: filters.Language, Selection: *filters.Consumption}
	store, err := currentExportObjectStore()
	if err != nil {
		return nil, err
	}
	a := &model.CustomerExportArtifact{StoreIdentity: store.ExportIdentity()}
	if job.Artifact != "" {
		a = job.DecodeArtifact()
		state = ConsumptionExport{}
		if a == nil || a.StoreIdentity != store.ExportIdentity() || common.UnmarshalJsonStr(a.ConsumptionState, &state) != nil || state.Version != 3 || !reflect.DeepEqual(state.Selection, *filters.Consumption) || state.Language != filters.Language || state.Parts < 0 || state.Parts > len(a.Files) || len(a.Files) > state.Parts+1 {
			return nil, model.ErrConsumptionScope
		}
	}
	if err := os.MkdirAll(workDir, 0700); err != nil {
		return nil, err
	}
	display := consumptionDisplay{filters.Currency, filters.QuotaPerUnit, filters.CurrencyRate}
	if filters.Consumption.Filter.View != "upstream" && !display.valid() {
		return nil, model.ErrConsumptionScope
	}
	writer := ConsumptionCSV{reader: reader, policy: policy, display: display}
	for !state.Done {
		next, file, path, err := writer.WritePart(ctx, job.UserId, state, workDir)
		if err != nil {
			return nil, err
		}
		file.ObjectKey = CustomerExportObjectNamespace + "/" + job.JobID + "/" + file.Sha256 + "-" + file.FileName
		resuming := len(a.Files) > state.Parts
		if !resuming {
			if file.SizeBytes <= 0 || file.SizeBytes > customerExportTotalBytes-a.SizeBytes {
				return nil, errCustomerExportBudgetExceeded
			}
			a.Files = append(a.Files, file)
			a.SizeBytes += file.SizeBytes
			prior, err := common.Marshal(state)
			if err != nil {
				return nil, err
			}
			a.ConsumptionState = string(prior)
			if err := model.SaveCustomerExportArtifact(ctx, job.JobID, job.Executor, a, false); err != nil {
				return nil, err
			}
		} else if file != a.Files[state.Parts] {
			return nil, model.ErrConsumptionChanged
		}
		// The checkpoint precedes PUT. Reuse only an exact match, never
		// replace an object already present at the recorded key.
		exists := false
		if resuming {
			exists, err = store.ExportObjectExists(ctx, file.ObjectKey)
			if err != nil {
				return nil, ErrCustomerExportStorageUnavailable
			}
		}
		if exists {
			if err := verifyExportFile(ctx, store, file); err != nil {
				return nil, err
			}
		} else {
			reportArtifactUploads.Add(1)
			err = store.ExportCreateFile(ctx, file.ObjectKey, "text/csv; charset=utf-8", path, file.SizeBytes)
			reportArtifactUploads.Add(-1)
			if err != nil {
				return nil, ErrCustomerExportStorageUnavailable
			}
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
		raw, err := common.Marshal(next)
		if err != nil {
			return nil, err
		}
		a.ConsumptionState = string(raw)
		// Coverage rows repeat in each part.
		a.LineCount += file.LineCount - int64(len(state.Selection.Calendar))
		if err := model.SaveCustomerExportArtifact(ctx, job.JobID, job.Executor, a, true); err != nil {
			return nil, err
		}
		state = next
	}
	if err := reader.Validate(ctx, job.UserId, state.Selection, true); err != nil {
		return nil, err
	}
	if state.Parts != len(a.Files) || len(a.Files) == 0 {
		return nil, model.ErrConsumptionScope
	}
	a.GeneratedAt = common.GetTimestamp()
	a.ExpiresAt = a.GeneratedAt + int64(customerExportFileRetention.Seconds())
	a.ConsumptionState = ""
	a.SourceVersion = exportFileSeal(job, a)
	return a, nil
}

// A changed report must start from the first part. Only private, verified
// objects of this running job may be removed. A checksum failure by itself
// must never be treated as a report revision.
func restartConsumptionExport(ctx context.Context, job *model.CustomerExportJob, filters model.CustomerExportFilters) error {
	reader, err := model.ConsumptionExportReader(ctx)
	if err != nil {
		return errCustomerStatementExportPressure
	}
	if !errors.Is(reader.Validate(ctx, job.UserId, *filters.Consumption, true), model.ErrConsumptionChanged) {
		return model.ErrConsumptionChanged
	}
	fresh, err := StartConsumptionExport(ctx, reader, job.UserId, filters.Consumption.Filter, common.GetTimestamp(), filters.Language)
	if err != nil {
		return err
	}
	// A revision may refresh quantities but must not silently reassign channels.
	old := filters.Consumption
	if !maps.Equal(old.Hosts, fresh.Selection.Hosts) || !slices.Equal(old.Deleted, fresh.Selection.Deleted) || !slices.Equal(old.Addresses, fresh.Selection.Addresses) {
		return model.ErrConsumptionChanged
	}
	current, err := model.GetCustomerExportJob(job.JobID)
	if err != nil {
		return err
	}
	if current.Artifact != "" {
		a := current.DecodeArtifact()
		store, err := currentExportObjectStore()
		if err != nil {
			return err
		}
		if a == nil || a.StoreIdentity != store.ExportIdentity() || a.SourceVersion != "" {
			return model.ErrConsumptionScope
		}
		for _, file := range a.Files {
			if err := model.CheckCustomerExportExecution(ctx, job.JobID, job.Executor, common.GetTimestamp()); err != nil {
				return err
			}
			if err := deleteExportFile(ctx, store, job.JobID, job.JobType, file); err != nil {
				return err
			}
		}
	}
	return model.RestartConsumptionExport(ctx, job, fresh.Selection)
}

func exportFileSeal(job *model.CustomerExportJob, a *model.CustomerExportArtifact) string {
	hash := sha256.New()
	fmt.Fprintf(hash, "%s/%s/%d/%d/%s/%s", job.JobType, job.JobID, job.UserId, job.TargetUserId, a.StoreIdentity, job.Filters)
	for _, f := range a.Files {
		fmt.Fprintf(hash, "/%d/%s/%s", f.SizeBytes, f.Sha256, f.ObjectKey)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// Old files without trusted scope metadata cannot establish content
// ownership from the name of the requester. Leave their objects intact.
func CheckConsumptionDownload(ctx context.Context, actor int, job *model.CustomerExportJob) error {
	if job == nil || job.UserId != actor {
		return model.ErrConsumptionScope
	}
	a := job.DecodeArtifact()
	if a == nil || a.SourceVersion != exportFileSeal(job, a) {
		return model.ErrConsumptionScope
	}
	if len(a.Files) == 0 {
		if job.JobType != model.CustomerExportJobTypeUsageLogs || a.SizeBytes != 0 {
			return model.ErrConsumptionScope
		}
		return model.AuthorizeCustomerExportJob(ctx, job)
	}
	check := func() error {
		if job.JobType == model.CustomerExportJobTypeUsageLogs {
			return model.AuthorizeCustomerExportJob(ctx, job)
		}
		f, err := job.DecodeFilters()
		if job.JobType != model.CustomerExportJobTypeConsumption || err != nil || f.Consumption == nil {
			return model.ErrConsumptionScope
		}
		if f.FieldVersion != customerExportFormatVersion(job.JobType) {
			return model.ErrConsumptionChanged
		}
		return model.ScheduledConsumptionReader().CheckArtifact(ctx, actor, *job, a.Files[0], f.Consumption.Filter, common.GetTimestamp())
	}
	if err := check(); err != nil {
		return err
	}
	store, err := currentExportObjectStore()
	if err != nil || store.ExportIdentity() != a.StoreIdentity {
		return ErrCustomerExportStorageUnavailable
	}
	var total int64
	for _, file := range a.Files {
		if !exportFileBelongsTo(job.JobID, job.JobType, file) || file.SizeBytes <= 0 || file.SizeBytes > customerExportTotalBytes-total {
			return model.ErrConsumptionScope
		}
		total += file.SizeBytes
		if err := verifyExportFile(ctx, store, file); err != nil {
			return err
		}
	}
	if total != a.SizeBytes {
		return model.ErrConsumptionChanged
	}
	return check()
}

func validExportJobID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\")
}

func exportFileBelongsTo(id, kind string, file model.CustomerExportArtifactFile) bool {
	if !validExportJobID(id) || !strings.HasSuffix(file.FileName, ".csv") || strings.ContainsAny(id+file.FileName, "/\\") || len(file.Sha256) != 64 {
		return false
	}
	name := file.FileName
	switch kind {
	case model.CustomerExportJobTypeConsumption:
		name = file.Sha256 + "-" + name
	case model.CustomerExportJobTypeUsageLogs:
	default:
		return false
	}
	return file.ObjectKey == CustomerExportObjectNamespace+"/"+id+"/"+name
}

// A staged key may refer to an object we failed to create. Never remove
// another writer's content or a legacy key with no ownership evidence.
func deleteExportFile(ctx context.Context, store exportObjectStore, id, kind string, file model.CustomerExportArtifactFile) error {
	if !exportFileBelongsTo(id, kind, file) {
		return model.ErrConsumptionScope
	}
	exists, err := store.ExportObjectExists(ctx, file.ObjectKey)
	if err != nil || !exists {
		return err
	}
	if err := verifyExportFile(ctx, store, file); err != nil {
		return err
	}
	return store.ExportDeleteObject(ctx, file.ObjectKey)
}

// Bound the stream even if an object was replaced with a larger file.
// The storage policy must also keep signed keys immutable until expiry.
func verifyExportFile(ctx context.Context, store exportObjectStore, file model.CustomerExportArtifactFile) error {
	if file.SizeBytes <= 0 || file.SizeBytes > customerExportTotalBytes {
		return model.ErrConsumptionScope
	}
	body, err := store.ExportOpenObject(ctx, file.ObjectKey)
	if err != nil {
		return ErrCustomerExportStorageUnavailable
	}
	defer body.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(body, file.SizeBytes+1))
	if err != nil {
		return ErrCustomerExportStorageUnavailable
	}
	if size != file.SizeBytes || fmt.Sprintf("%x", hash.Sum(nil)) != file.Sha256 {
		return model.ErrConsumptionChanged
	}
	return nil
}
