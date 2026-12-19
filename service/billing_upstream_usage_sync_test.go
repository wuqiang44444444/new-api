package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestConsumptionBindingAndReceiptIsolation(t *testing.T) {
	ctx := t.Context()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	prior := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prior; require.NoError(t, pool.Close()) })
	require.NoError(t, db.Migrator().CreateTable(&model.Channel{}, &model.UpstreamUsageReceipt{}, &model.UpstreamUsageBinding{}))
	key := common.GetUUID()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/v1/usage/calls/batch", r.URL.Path)
		assert.True(t, r.Header.Get("Authorization") == "Bearer "+key)
		var request struct {
			IDs []string `json:"call_ids"`
		}
		if !assert.NoError(t, common.DecodeJson(r.Body, &request)) {
			return
		}
		assert.ElementsMatch(t, []string{"call-one", "call-two", "call-three"}, request.IDs)
		_, _ = w.Write([]byte(`{"data":[{"call_id":"call-three","status":"not_found"},{"call_id":"call-one","status":"billed","records":[{"call_id":"call-one","input_tokens":17,"output_tokens":8,"cache_read_tokens":0,"cache_creation_tokens":7,"cache_creation_5m_tokens":3,"cache_creation_1h_tokens":4}]},{"call_id":"call-two","status":"billed","records":[{"call_id":"call-two","input_tokens":17,"cache_read_tokens":0,"cache_creation_tokens":7}]}]}`))
	}))
	defer server.Close()
	channel := model.Channel{Id: 21, Key: key, BaseURL: &server.URL}
	require.NoError(t, db.Create(&channel).Error)
	base := model.UpstreamUsageBaseURL(server.URL)
	require.NotNil(t, base)
	row := model.UpstreamCancellationCandidate{LogID: 3, RequestID: "request-one", ChannelID: 21, ReportURL: "https://example.invalid"}
	req := HistoricalUpstreamUsageBindingRequest{Evidence: "supplier_mapping", EvidenceRef: "ticket/7", Bindings: []HistoricalUpstreamUsageBinding{{LogID: 3, RequestID: row.RequestID, CallID: "call-one"}}}
	scan := func(visit func(model.UpstreamCancellationCandidate) error) error { return visit(row) }
	_, err = bindUpstreamCandidates(ctx, 21, 9, req, scan)
	require.Error(t, err)
	row.ReportURL = server.URL
	for _, want := range []int{1, 0} {
		added, err := bindUpstreamCandidates(ctx, 21, 9, req, scan)
		require.NoError(t, err)
		assert.Equal(t, want, added)
	}
	row.Call = model.UpstreamUsageCall{ID: "call-one", Scope: model.UpstreamUsageCredentialScope(base, key), Version: 2}
	missing := row
	missing.LogID, missing.RequestID, missing.Call.ID = 5, "request-three", "call-three"
	other := row
	other.LogID, other.RequestID, other.Call.ID = 4, "request-two", "call-two"
	for _, want := range []int{1, 0} {
		result := upstreamSyncResult{Reasons: map[string]int{}}
		endpoint := *base
		syncUpstreamCancellationCandidates(ctx, &channel, &endpoint, upstreamUsageCredentials(base, &channel), []model.UpstreamCancellationCandidate{row, other, missing}, 9, &result)
		assert.Equal(t, want, result.NewlySynced)
		assert.Equal(t, 1, result.NotFound)
		assert.Equal(t, map[string]int{"invalid_response": 1}, result.Reasons)
	}
	var receipts []model.UpstreamUsageReceipt
	require.NoError(t, db.Find(&receipts).Error)
	require.Len(t, receipts, 1)
	assert.Equal(t, row.LogID, receipts[0].LogID)
	assert.Equal(t, common.GetPointer(int64(3)), receipts[0].Cache5m)
	assert.Equal(t, common.GetPointer(int64(4)), receipts[0].Cache1h)
	assert.Nil(t, receipts[0].Cache12h)
}
