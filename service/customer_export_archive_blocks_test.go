package service

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blockblob"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatementArchiveResumesInterruptedSourceAtSameVersion(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"original"`)
		switch requests.Add(1) {
		case 1:
			w.Header().Set("Content-Length", "9")
			_, _ = io.WriteString(w, "quota\n")
			w.(http.Flusher).Flush() // disconnect before sending the last row
		case 2:
			assert.Equal(t, "bytes=6-", r.Header.Get("x-ms-range"))
			assert.Equal(t, `"original"`, r.Header.Get("If-Match"))
			w.Header().Set("Content-Range", "bytes 6-8/9")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "10\n")
		default:
			t.Error("unexpected additional source read")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client, err := azblob.NewClientWithNoCredential(server.URL, nil)
	require.NoError(t, err)
	store := &azureBlobArtifactStore{client: client, container: "archives"}
	body, err := store.ExportOpenObject(t.Context(), "details.csv")
	require.NoError(t, err)
	defer body.Close()
	data, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.Equal(t, "quota\n10\n", string(data))
	assert.EqualValues(t, 2, requests.Load())
}

func TestStatementArchiveRestoresOnlyMatchingUncommittedBlocks(t *testing.T) {
	digest := sha256.Sum256([]byte("abcd"))
	id := base64.StdEncoding.EncodeToString(digest[:])
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			assert.Equal(t, "uncommitted", r.URL.Query().Get("blocklisttype"))
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, "<BlockList><UncommittedBlocks><Block><Name>%s</Name><Size>4</Size></Block></UncommittedBlocks></BlockList>", id)
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.Equal(t, "ef", string(body))
			w.WriteHeader(http.StatusCreated)
		default:
			t.Error("unexpected storage request")
		}
	}))
	defer server.Close()
	client, err := blockblob.NewClientWithNoCredential(server.URL+"/container/result.zip", nil)
	require.NoError(t, err)
	blocks := statementArchiveBlocks{ctx: t.Context(), client: client, buffer: make([]byte, 0, 4)}
	require.NoError(t, blocks.restore())
	_, err = blocks.Write([]byte("abcdef"))
	require.NoError(t, err)
	require.NoError(t, blocks.flush())
	tail := sha256.Sum256([]byte("ef"))
	assert.Equal(t, []string{id, base64.StdEncoding.EncodeToString(tail[:])}, blocks.ids)
	assert.EqualValues(t, 6, blocks.size)
}
