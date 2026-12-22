package service

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerStatementObjectVersionDelivery(t *testing.T) {
	t.Run("S3", func(t *testing.T) {
		const payload = "verified statement"
		const version = "version-1"
		methods := make(chan string, 5)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			methods <- r.Method
			if r.Method == http.MethodGet {
				assert.Empty(t, r.URL.Query().Get("versionId"))
			} else {
				assert.Equal(t, version, r.URL.Query().Get("versionId"))
			}
			w.Header().Set("x-amz-version-id", version)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			switch r.Method {
			case http.MethodGet:
				_, _ = w.Write([]byte(payload))
			case http.MethodDelete:
				w.Header().Del("Content-Length")
				w.WriteHeader(http.StatusNoContent)
			}
		}))
		defer server.Close()
		store := &s3ArtifactStore{config: system_setting.TaskArtifactStoreConfig{S3Endpoint: server.URL, S3Bucket: "bucket"},
			credentials: SigV4Credentials{AccessKey: "fixture", SecretKey: "fixture"},
		}
		file := model.CustomerExportArtifactFile{ObjectKey: "exports/jobs/job/summary.csv", SizeBytes: int64(len(payload)), Sha256: hexSHA256([]byte(payload))}
		got, err := verifyStatementUpload(t.Context(), store, file)
		require.NoError(t, err)
		assert.Equal(t, version, got)
		file.StorageVersion = got
		exists, err := statementObjectExists(t.Context(), store, file)
		require.NoError(t, err)
		require.True(t, exists)
		signed, _, err := store.presignStatementVersion(file, time.Minute, "summary.csv")
		require.NoError(t, err)
		parsed, err := url.Parse(signed)
		require.NoError(t, err)
		assert.Equal(t, version, parsed.Query().Get("versionId"))
		require.NoError(t, store.deleteStatementVersion(t.Context(), file))
		close(methods)
		var observed []string
		for method := range methods {
			observed = append(observed, method)
		}
		assert.Equal(t, []string{http.MethodGet, http.MethodHead, http.MethodHead, http.MethodDelete}, observed)
	})
	t.Run("Azure signature is scoped to the blob version", func(t *testing.T) {
		const version = "2026-12-20T00:00:00.0000000Z"
		credential, err := azblob.NewSharedKeyCredential("localtest", base64.StdEncoding.EncodeToString(make([]byte, 32)))
		require.NoError(t, err)
		client, err := azblob.NewClientWithSharedKeyCredential("https://localtest.blob.core.windows.net/", credential, nil)
		require.NoError(t, err)
		store := &azureBlobArtifactStore{
			config:    system_setting.ObjectStorageConfig{Endpoint: "https://localtest.blob.core.windows.net/"},
			container: "exports", credential: credential, client: client,
		}
		signed, _, err := store.presignStatementVersion(model.CustomerExportArtifactFile{
			ObjectKey: "jobs/job/summary.csv", StorageVersion: version,
		}, time.Minute, "summary.csv")
		require.NoError(t, err)
		parsed, err := url.Parse(signed)
		require.NoError(t, err)
		assert.Equal(t, version, parsed.Query().Get("versionid"))
		assert.Equal(t, "bv", parsed.Query().Get("sr"))
		assert.Equal(t, "r", parsed.Query().Get("sp"))
	})
}
