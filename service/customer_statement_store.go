package service

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/QuantumNous/new-api/model"
)

// A version is retained only from the same GET whose body we verified.
type statementVersionedStore interface {
	openStatementObject(context.Context, string) (io.ReadCloser, string, error)
	headStatementVersion(context.Context, model.CustomerExportArtifactFile) (bool, error)
	presignStatementVersion(model.CustomerExportArtifactFile, time.Duration, string) (string, int64, error)
	deleteStatementVersion(context.Context, model.CustomerExportArtifactFile) error
}

func verifyStatementUpload(ctx context.Context, store exportObjectStore, file model.CustomerExportArtifactFile) (string, error) {
	version, err := verifyStatementObject(ctx, store, file)
	if err != nil || version == "" {
		return version, err
	}
	file.StorageVersion = version
	ok, err := statementObjectExists(ctx, store, file)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", model.ErrConsumptionChanged
	}
	return version, nil
}

func verifyStatementObject(ctx context.Context, store exportObjectStore, file model.CustomerExportArtifactFile) (string, error) {
	versioned, ok := store.(statementVersionedStore)
	if !ok {
		return "", verifyExportFile(ctx, store, file)
	}
	body, version, err := versioned.openStatementObject(ctx, file.ObjectKey)
	if err != nil {
		return "", err
	}
	defer body.Close()
	if err := verifyExportBody(body, file); err != nil {
		return "", err
	}
	return version, nil
}

func statementObjectExists(ctx context.Context, store exportObjectStore, file model.CustomerExportArtifactFile) (bool, error) {
	if versioned, ok := store.(statementVersionedStore); ok {
		return versioned.headStatementVersion(ctx, file)
	}
	return false, ErrCustomerExportStorageUnavailable
}

func PresignCustomerStatementFile(file model.CustomerExportArtifactFile, ttl time.Duration, identity, filename string) (string, int64, error) {
	store, err := currentExportObjectStore()
	if err != nil || identity == "" || store.ExportIdentity() != identity {
		return "", 0, ErrCustomerExportStorageUnavailable
	}
	if file.StorageVersion == "" {
		return store.ExportPresignURL(file.ObjectKey, ttl, filename)
	}
	if versioned, ok := store.(statementVersionedStore); ok {
		return versioned.presignStatementVersion(file, ttl, filename)
	}
	return "", 0, ErrCustomerExportStorageUnavailable
}

func (s *s3ArtifactStore) statementObjectURL(key, version string) (*url.URL, error) {
	target, err := url.Parse(s.objectURL(key))
	if err == nil && version != "" {
		q := target.Query()
		q.Set("versionId", version)
		target.RawQuery = q.Encode()
	}
	return target, err
}

func (s *s3ArtifactStore) statementObjectRequest(ctx context.Context, method, key, version string) (*http.Response, error) {
	target, err := s.statementObjectURL(key, version)
	if err != nil {
		return nil, ErrCustomerExportStorageUnavailable
	}
	req, err := http.NewRequestWithContext(WithoutRequestEvidence(ctx), method, target.String(), nil)
	if err != nil {
		return nil, ErrCustomerExportStorageUnavailable
	}
	req.Host = req.URL.Host
	SigV4SignRequest(req, s.credentials, s.region(), hexSHA256(nil), time.Now())
	client := &http.Client{Timeout: customerExportJobBudget, CheckRedirect: rejectObjectStorageRedirect}
	response, err := client.Do(req)
	if err != nil {
		return nil, ErrCustomerExportStorageUnavailable
	}
	return response, nil
}

func (s *s3ArtifactStore) openStatementObject(ctx context.Context, key string) (io.ReadCloser, string, error) {
	response, err := s.statementObjectRequest(ctx, http.MethodGet, key, "")
	if err != nil {
		return nil, "", err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, "", ErrCustomerExportStorageUnavailable
	}
	version := response.Header.Get("x-amz-version-id")
	if version == "null" {
		version = ""
	}
	return response.Body, version, nil
}

func (s *s3ArtifactStore) headStatementVersion(ctx context.Context, file model.CustomerExportArtifactFile) (bool, error) {
	response, err := s.statementObjectRequest(ctx, http.MethodHead, file.ObjectKey, file.StorageVersion)
	if err != nil {
		return false, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
		return false, nil
	}
	if response.StatusCode != http.StatusOK {
		return false, ErrCustomerExportStorageUnavailable
	}
	return response.ContentLength == file.SizeBytes && response.Header.Get("x-amz-version-id") == file.StorageVersion, nil
}

func (s *s3ArtifactStore) presignStatementVersion(file model.CustomerExportArtifactFile, ttl time.Duration, filename string) (string, int64, error) {
	target, err := s.statementObjectURL(file.ObjectKey, file.StorageVersion)
	if err != nil {
		return "", 0, ErrCustomerExportStorageUnavailable
	}
	q := target.Query()
	q.Set("response-content-disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	target.RawQuery = q.Encode()
	now := time.Now()
	signed, err := SigV4PresignURL(http.MethodGet, target.String(), s.credentials, s.region(), ttl, now)
	return signed, now.Add(ttl).Unix(), err
}

func (s *s3ArtifactStore) deleteStatementVersion(ctx context.Context, file model.CustomerExportArtifactFile) error {
	response, err := s.statementObjectRequest(ctx, http.MethodDelete, file.ObjectKey, file.StorageVersion)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNotFound && (response.StatusCode < 200 || response.StatusCode >= 300) {
		return fmt.Errorf("delete export version: HTTP %d", response.StatusCode)
	}
	return nil
}

func (s *azureBlobArtifactStore) openStatementObject(ctx context.Context, key string) (io.ReadCloser, string, error) {
	response, err := s.blobClient(key).DownloadStream(ctx, nil)
	if err != nil {
		return nil, "", ErrCustomerExportStorageUnavailable
	}
	var version string
	if response.VersionID != nil {
		version = *response.VersionID
	}
	return response.Body, version, nil
}

func (s *azureBlobArtifactStore) headStatementVersion(ctx context.Context, file model.CustomerExportArtifactFile) (bool, error) {
	client, err := s.blobClient(file.ObjectKey).WithVersionID(file.StorageVersion)
	if err != nil {
		return false, ErrCustomerExportStorageUnavailable
	}
	props, err := client.GetProperties(ctx, nil)
	if bloberror.HasCode(err, bloberror.BlobNotFound) {
		return false, nil
	}
	if err != nil {
		return false, ErrCustomerExportStorageUnavailable
	}
	return props.ContentLength != nil && *props.ContentLength == file.SizeBytes &&
		props.VersionID != nil && *props.VersionID == file.StorageVersion, nil
}

func (s *azureBlobArtifactStore) presignStatementVersion(file model.CustomerExportArtifactFile, ttl time.Duration, filename string) (string, int64, error) {
	now := time.Now().UTC()
	protocol := sas.ProtocolHTTPS
	if strings.HasPrefix(strings.ToLower(s.config.Endpoint), "http://") {
		protocol = sas.ProtocolHTTPSandHTTP
	}
	query, err := sas.BlobSignatureValues{
		Protocol: protocol, StartTime: now.Add(-azureSASClockSkewBackoff), ExpiryTime: now.Add(ttl),
		Permissions: (&sas.BlobPermissions{Read: true}).String(), ContainerName: s.container,
		BlobName: s.prefixedKey(file.ObjectKey), BlobVersion: file.StorageVersion,
		ContentDisposition: mime.FormatMediaType("attachment", map[string]string{"filename": filename}),
	}.SignWithSharedKey(s.credential)
	if err != nil {
		return "", 0, ErrCustomerExportStorageUnavailable
	}
	parts, err := sas.ParseURL(s.blobClient(file.ObjectKey).URL())
	if err != nil {
		return "", 0, ErrCustomerExportStorageUnavailable
	}
	parts.VersionID, parts.SAS = file.StorageVersion, query
	return parts.String(), now.Add(ttl).Unix(), nil
}

func (s *azureBlobArtifactStore) deleteStatementVersion(ctx context.Context, file model.CustomerExportArtifactFile) error {
	client, err := s.blobClient(file.ObjectKey).WithVersionID(file.StorageVersion)
	if err != nil {
		return ErrCustomerExportStorageUnavailable
	}
	if _, err := client.Delete(ctx, nil); err != nil && !bloberror.HasCode(err, bloberror.BlobNotFound) {
		return ErrCustomerExportStorageUnavailable
	}
	return nil
}
