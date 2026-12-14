package service

import (
	"context"
	"errors"
	"mime"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const customerExportShareRetention = 7 * 24 * time.Hour
const customerExportShareFileName = "statement-details.zip"

func SubmitCustomerExportShareArchive(ctx context.Context, source *model.CustomerExportJob) (*model.CustomerExportJob, error) {
	if model.BillingStatementsPaused() {
		return nil, model.ErrBillingStatementMaintenanceActive
	}
	if source.JobType != model.CustomerExportJobTypeStatementDetails ||
		source.Status != model.CustomerExportJobStatusSucceeded || source.ExpiresAt <= common.GetTimestamp() {
		return nil, ErrCustomerExportArchiveUnavailable
	}
	archive, err := PrepareCustomerExportArchive(ctx, source)
	if err != nil {
		return nil, err
	}
	azure, ok := archive.store.(*azureBlobArtifactStore)
	if !ok || !strings.HasPrefix(strings.ToLower(azure.config.Endpoint), "https://") {
		return nil, ErrCustomerExportStorageUnavailable
	}
	original, err := source.DecodeFilters()
	if err != nil {
		return nil, err
	}
	filters := model.CustomerExportFilters{
		ArchiveSourceJobID: source.JobID, FieldVersion: customerExportFormatVersion(model.CustomerExportJobTypeStatementArchive),
		ArchiveDraftId: &original.StatementDraftId,
		StartTimestamp: original.StartTimestamp, EndTimestamp: original.EndTimestamp, Timezone: original.Timezone, Language: original.Language,
	}
	if err := model.AuthorizeCustomerExportJob(ctx, source); err != nil {
		return nil, err
	}
	reuse := model.CustomerExportReuse{SourceVersion: source.JobID, StoreIdentity: archive.store.ExportIdentity(), RequireExactActiveFilters: true}
	job, created, err := model.CreateCustomerExportJob(source.UserId, source.TargetUserId, model.CustomerExportJobTypeStatementArchive, filters, reuse)
	if err == nil && !created && job.Status == model.CustomerExportJobStatusSucceeded {
		if _, checkErr := checkedArchiveStore(ctx, job); checkErr != nil {
			if !errors.Is(checkErr, errArchiveBlobMissing) {
				return nil, checkErr
			}
			job, created, err = model.CreateCustomerExportJob(source.UserId, source.TargetUserId, model.CustomerExportJobTypeStatementArchive, filters, reuse)
		}
	}
	if err == nil && created {
		if _, _, wakeErr := EnqueueSystemTask(SystemTaskTypeCustomerExport, nil); wakeErr != nil {
			logger.LogWarn(ctx, "customer export archive scheduler wake failed")
		}
	}
	return job, err
}

func executeCustomerExportShareArchive(ctx context.Context, job *model.CustomerExportJob, filters model.CustomerExportFilters) (*model.CustomerExportArtifact, error) {
	key := CustomerExportObjectNamespace + "/" + job.JobID + "/" + customerExportShareFileName
	if prior := job.DecodeArtifact(); prior != nil && prior.SizeBytes > 0 && prior.ExpiresAt > common.GetTimestamp() {
		store, err := currentExportObjectStore()
		azure, ok := store.(*azureBlobArtifactStore)
		if err != nil || !ok || prior.StoreIdentity != azure.ExportIdentity() || !strings.HasPrefix(strings.ToLower(azure.config.Endpoint), "https://") {
			return nil, ErrCustomerExportStorageUnavailable
		}
		if prior.SourceVersion != filters.ArchiveSourceJobID || len(prior.Files) != 1 || prior.Files[0].ObjectKey != key || prior.SizeBytes != prior.Files[0].SizeBytes {
			return nil, ErrCustomerExportArchiveUnavailable
		}
		exists, err := verifiedArchiveBlob(ctx, azure.blockBlobClient(key), prior.Files[0], true)
		if err != nil {
			return nil, err
		}
		if exists {
			return prior, nil
		}
	}
	source, err := model.GetCustomerExportJobForOwner(filters.ArchiveSourceJobID, job.UserId)
	if err != nil {
		return nil, err
	}
	if source.JobType != model.CustomerExportJobTypeStatementDetails || source.TargetUserId != job.TargetUserId ||
		source.Status != model.CustomerExportJobStatusSucceeded || source.ExpiresAt <= common.GetTimestamp() {
		return nil, ErrCustomerExportArchiveUnavailable
	}
	archive, err := PrepareCustomerExportArchive(ctx, source)
	if err != nil {
		return nil, err
	}
	azure, ok := archive.store.(*azureBlobArtifactStore)
	if !ok || !strings.HasPrefix(strings.ToLower(azure.config.Endpoint), "https://") {
		return nil, ErrCustomerExportStorageUnavailable
	}
	sourceArtifact := source.DecodeArtifact()
	select {
	case customerExportArchiveSlot <- struct{}{}:
		defer func() { <-customerExportArchiveSlot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	artifact := &model.CustomerExportArtifact{
		SourceVersion: source.JobID, StoreIdentity: archive.store.ExportIdentity(),
		LineCount: sourceArtifact.LineCount, MissingDates: sourceArtifact.MissingDates,
		Files: []model.CustomerExportArtifactFile{{
			ObjectKey: key, FileName: customerExportShareFileName,
			LineCount: sourceArtifact.LineCount,
		}},
	}
	if err := archive.uploadStatementZIP(ctx, job, azure, artifact); err != nil {
		return nil, err
	}
	return artifact, nil
}

var errArchiveBlobMissing = errors.New("statement ZIP no longer exists")

func checkedArchiveStore(ctx context.Context, job *model.CustomerExportJob) (*azureBlobArtifactStore, error) {
	if job.JobType != model.CustomerExportJobTypeStatementArchive || job.Status != model.CustomerExportJobStatusSucceeded || job.ExpiresAt <= common.GetTimestamp() {
		return nil, ErrCustomerExportArchiveUnavailable
	}
	if err := model.AuthorizeCustomerExportJob(ctx, job); err != nil {
		return nil, err
	}
	artifact := job.DecodeArtifact()
	key := CustomerExportObjectNamespace + "/" + job.JobID + "/" + customerExportShareFileName
	if artifact == nil || len(artifact.Files) != 1 || artifact.Files[0].ObjectKey != key || artifact.ExpiresAt <= common.GetTimestamp() || artifact.SizeBytes != artifact.Files[0].SizeBytes {
		return nil, ErrCustomerExportArchiveUnavailable
	}
	store, err := currentExportObjectStore()
	azure, ok := store.(*azureBlobArtifactStore)
	if err != nil || !ok || artifact.StoreIdentity != azure.ExportIdentity() || !strings.HasPrefix(strings.ToLower(azure.config.Endpoint), "https://") {
		return nil, ErrCustomerExportStorageUnavailable
	}
	progress := job.DecodeProgress().Archive
	exists, err := verifiedArchiveBlob(ctx, azure.blockBlobClient(key), artifact.Files[0], progress != nil && progress.Attempts > 0)
	if err != nil {
		return nil, err
	}
	if !exists {
		if err := model.ExpireMissingStatementArchive(ctx, job); err != nil {
			return nil, err
		}
		return nil, errArchiveBlobMissing
	}
	return azure, nil
}

// PresignCustomerExportShareArchive signs exactly the retained private ZIP.
func PresignCustomerExportShareArchive(ctx context.Context, job *model.CustomerExportJob) (string, int64, error) {
	return PresignStatementArchive(ctx, job, customerExportShareRetention)
}

func PresignStatementArchive(ctx context.Context, job *model.CustomerExportJob, ttl time.Duration) (string, int64, error) {
	azure, err := checkedArchiveStore(ctx, job)
	if errors.Is(err, errArchiveBlobMissing) {
		err = ErrCustomerExportArchiveUnavailable
	}
	if err != nil {
		return "", 0, err
	}
	artifact := job.DecodeArtifact()
	key := artifact.Files[0].ObjectKey
	now := time.Now().UTC()
	start := now.Add(-azureSASClockSkewBackoff)
	expires := time.Unix(min(job.ExpiresAt, artifact.ExpiresAt, start.Add(customerExportShareRetention).Unix(), now.Add(ttl).Unix()), 0)
	if !expires.After(now) {
		return "", 0, ErrCustomerExportArchiveUnavailable
	}
	label := model.CustomerDownloadLabel(ctx, job.TargetUserId)
	archiveName, _ := job.DownloadNames(artifact, label)
	query, err := (sas.BlobSignatureValues{
		Protocol: sas.ProtocolHTTPS, StartTime: start, ExpiryTime: expires,
		Permissions:   (&sas.BlobPermissions{Read: true}).String(),
		ContainerName: azure.container, BlobName: azure.prefixedKey(key),
		ContentDisposition: mime.FormatMediaType("attachment", map[string]string{"filename": archiveName}),
	}).SignWithSharedKey(azure.credential)
	if err != nil {
		return "", 0, ErrCustomerExportStorageUnavailable
	}
	return azure.blobClient(key).URL() + "?" + query.Encode(), expires.Unix(), nil
}

// CanPrepareStatementArchive allows the dashboard to keep native attachment
// downloads for other export types and stores without Azure block uploads.
func CanPrepareStatementArchive(job *model.CustomerExportJob) bool {
	if job.JobType != model.CustomerExportJobTypeStatementDetails || job.Status != model.CustomerExportJobStatusSucceeded || model.BillingStatementsPaused() {
		return false
	}
	store, err := currentExportObjectStore()
	azure, ok := store.(*azureBlobArtifactStore)
	return err == nil && ok && strings.HasPrefix(strings.ToLower(azure.config.Endpoint), "https://")
}
