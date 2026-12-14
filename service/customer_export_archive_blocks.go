package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/streaming"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blockblob"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

// Only a verified ZIP directory and complete block list can publish an object.
// Replaying compression after a crash needs no persisted deflater state. Blocks
// with the same SHA-256 and length are reused even if an earlier PUT lost its ACK.
type statementArchiveBlocks struct {
	ctx    context.Context
	client *blockblob.Client
	buffer []byte
	staged map[string]int64
	ids    []string
	size   int64
}

func (b *statementArchiveBlocks) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n := min(len(p), cap(b.buffer)-len(b.buffer))
		b.buffer = append(b.buffer, p[:n]...)
		p = p[n:]
		total += n
		if len(b.buffer) == cap(b.buffer) {
			if err := b.flush(); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func (b *statementArchiveBlocks) flush() error {
	if len(b.buffer) == 0 {
		return nil
	}
	if len(b.ids) >= 50000 {
		return errCustomerExportBudgetExceeded
	}
	sum := sha256.Sum256(b.buffer)
	id := base64.StdEncoding.EncodeToString(sum[:])
	size := int64(len(b.buffer))
	if b.staged[id] != size {
		ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
		_, err := b.client.StageBlock(ctx, id, streaming.NopCloser(bytes.NewReader(b.buffer)), nil)
		cancel()
		if err != nil {
			return ErrCustomerExportStorageUnavailable
		}
	}
	b.size += size
	b.ids = append(b.ids, id)
	b.buffer = b.buffer[:0]
	return nil
}

func (b *statementArchiveBlocks) restore() error {
	ctx, cancel := context.WithTimeout(b.ctx, azureHeadTimeout)
	defer cancel()
	list, err := b.client.GetBlockList(ctx, blockblob.BlockListTypeUncommitted, nil)
	if bloberror.HasCode(err, bloberror.BlobNotFound) {
		return nil
	}
	if err != nil {
		return ErrCustomerExportStorageUnavailable
	}
	b.staged = make(map[string]int64, len(list.UncommittedBlocks))
	for _, part := range list.UncommittedBlocks {
		if part != nil && part.Name != nil && part.Size != nil {
			b.staged[*part.Name] = *part.Size
		}
	}
	return nil
}

func (b *statementArchiveBlocks) publish(job *model.CustomerExportJob, artifact *model.CustomerExportArtifact) error {
	if err := model.CheckCustomerExportExecution(b.ctx, job.JobID, job.Executor, common.GetTimestamp()); err != nil {
		return err
	}
	contentType := "application/zip"
	none := azcore.ETag("*")
	checksum := artifact.Files[0].Sha256
	ctx, cancel := context.WithTimeout(b.ctx, azurePutTimeout)
	defer cancel()
	_, err := b.client.CommitBlockList(ctx, b.ids, &blockblob.CommitBlockListOptions{
		HTTPHeaders:      &blob.HTTPHeaders{BlobContentType: &contentType},
		Metadata:         map[string]*string{"sha256": &checksum},
		AccessConditions: &blob.AccessConditions{ModifiedAccessConditions: &blob.ModifiedAccessConditions{IfNoneMatch: &none}},
	})
	if err == nil {
		return nil
	}
	// A lost commit response must never lead to overwriting a downloadable object.
	if exists, verifyErr := verifiedArchiveBlob(b.ctx, b.client, artifact.Files[0], true); verifyErr != nil || !exists {
		return ErrCustomerExportStorageUnavailable
	}
	return nil
}

func verifiedArchiveBlob(ctx context.Context, client *blockblob.Client, file model.CustomerExportArtifactFile, requireMetadata bool) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, azureHeadTimeout)
	defer cancel()
	head, err := client.GetProperties(ctx, nil)
	if bloberror.HasCode(err, bloberror.BlobNotFound) {
		return false, nil
	}
	if err != nil {
		return false, ErrCustomerExportStorageUnavailable
	}
	if head.ContentLength == nil || *head.ContentLength != file.SizeBytes || file.SizeBytes <= 0 || len(file.Sha256) != sha256.Size*2 {
		return false, ErrCustomerExportArchiveUnavailable
	}
	for name, value := range head.Metadata {
		if strings.EqualFold(name, "sha256") {
			if value == nil || *value != file.Sha256 {
				return false, ErrCustomerExportArchiveUnavailable
			}
			return true, nil
		}
	}
	if requireMetadata {
		return false, ErrCustomerExportArchiveUnavailable
	}
	return true, nil
}

func (archive *CustomerExportArchive) uploadStatementZIP(ctx context.Context, job *model.CustomerExportJob, azure *azureBlobArtifactStore, artifact *model.CustomerExportArtifact) error {
	file := &artifact.Files[0]
	client := azure.blockBlobClient(file.ObjectKey)
	blocks := &statementArchiveBlocks{ctx: ctx, client: client, buffer: make([]byte, 0, 16<<20)}
	if prior := job.DecodeArtifact(); prior != nil {
		if prior.StoreIdentity != artifact.StoreIdentity || prior.SourceVersion != artifact.SourceVersion || len(prior.Files) != 1 || prior.Files[0].ObjectKey != file.ObjectKey {
			return ErrCustomerExportArchiveUnavailable
		}
		if err := blocks.restore(); err != nil {
			return err
		}
	}
	if err := model.StageStatementArchive(ctx, job, artifact); err != nil {
		return err
	}
	progress := model.CustomerExportArchiveProgress{TotalFiles: len(archive.files), Attempts: 0}
	if prev := job.DecodeProgress().Archive; prev != nil {
		progress.Attempts = prev.Attempts
	}
	var lastProgressWrite time.Time
	publishProgress := func() {
		lastProgressWrite = time.Now()
		progressCtx, cancel := context.WithTimeout(ctx, customerExportBatchTimeout)
		defer cancel()
		if err := model.UpdateCustomerExportProgress(progressCtx, job.JobID, job.Executor, model.CustomerExportProgress{Archive: &progress}); err != nil && ctx.Err() == nil {
			logger.LogWarn(ctx, "customer export archive progress write failed")
		}
	}
	publishProgress()
	digest := sha256.New()
	if err := archive.writeZIP(ctx, io.MultiWriter(blocks, digest), func(packagedFiles int) {
		progress.PackagedFiles = packagedFiles
		if packagedFiles == 1 || time.Since(lastProgressWrite) >= customerExportProgressInterval {
			publishProgress()
		}
	}); err != nil {
		return err
	}
	progress.Uploading = true
	publishProgress()
	if err := blocks.flush(); err != nil {
		return err
	}
	artifact.SizeBytes = blocks.size
	file.SizeBytes = blocks.size
	file.Sha256 = fmt.Sprintf("%x", digest.Sum(nil))
	// Freeze retention before commit so recovery cannot extend it.
	artifact.GeneratedAt = common.GetTimestamp()
	artifact.ExpiresAt = artifact.GeneratedAt + int64(customerExportShareRetention/time.Second)
	if err := model.StageStatementArchive(ctx, job, artifact); err != nil {
		return err
	}
	return blocks.publish(job, artifact)
}
