package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSub2APIUsageReconciliationForClaudeChannel(t *testing.T) {
	truncate(t)
	setupCustomerExportServiceTest(t)
	prepareDailyReportExportTest(t)
	const key = "test-provider-credential"
	var requested [][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/usage/calls/batch", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "Bearer "+key, r.Header.Get("Authorization"))
		var req struct {
			IDs []string `json:"call_ids"`
		}
		if !assert.NoError(t, common.DecodeJson(r.Body, &req)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requested = append(requested, req.IDs)
		items := make([]map[string]any, 0, len(req.IDs))
		for _, id := range req.IDs {
			if id == "missing-upstream" {
				items = append(items, map[string]any{"call_id": id, "status": "not_found", "records": []any{}})
				continue
			}
			record := map[string]any{"call_id": id, "input_tokens": 200, "output_tokens": 80, "cache_read_tokens": 0, "cache_creation_tokens": 0}
			if id == "invalid-tokens" {
				delete(record, "output_tokens")
			}
			entry := map[string]any{"call_id": id, "status": "billed", "records": []any{record}}
			items = append(items, entry)
		}
		out, err := common.Marshal(map[string]any{"data": items})
		if assert.NoError(t, err) {
			_, _ = w.Write(out)
		}
	}))
	defer server.Close()

	const channelID = 231
	base := model.UpstreamUsageBaseURL(server.URL)
	require.NotNil(t, base)
	require.NoError(t, model.DB.Create(&model.Channel{Id: channelID, Name: "Claude", Type: constant.ChannelTypeAnthropic, BaseURL: &server.URL, Key: key}).Error)
	gin.SetMode(gin.TestMode)
	createLog := func(id, header, credential string) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodPost, server.URL+"/v1/messages", nil)
		req.Header.Set("X-Api-Key", credential)
		res := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
		res.Header.Set("X-Sub2API-Call-ID", header)
		info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{ApiKey: credential, ChannelBaseUrl: server.URL}}
		CaptureUpstreamUsageCall(c, req, info, res)
		logOther := model.NewLogOther()
		logOther.SetPublic("stream_status", map[string]string{"end_reason": "client_gone"})
		logOther.SetPublic("group_ratio", 1)
		logOther.SetPublic("model_ratio", 1)
		appendUpstreamUsageCall(c, logOther)
		require.NoError(t, model.DB.Create(&model.Log{Type: model.LogTypeConsume, ChannelId: channelID, UserId: 42,
			ModelName: "claude-test", RequestId: id, Other: logOther.JSONString(), IsStream: true, CreatedAt: 1761955400, PromptTokens: 200, CompletionTokens: 40}).Error)
	}
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("call-%03d", i)
		createLog(id, id, key)
	}
	createLog("not-found", "missing-upstream", key)
	createLog("invalid", "invalid-tokens", key)
	createLog("no-id", "", key)
	createLog("rotated-key", "old-call", "old-key")

	scope := model.UpstreamBillingDetailFilter{Start: 1761955300, End: 1761955500, ChannelIds: []int{channelID}}
	result, err := ReviewUpstreamCancellations(context.Background(), scope, 1, false, 1)
	require.NoError(t, err)
	assert.Equal(t, 104, result.Total)
	assert.Equal(t, 102, result.Eligible)
	assert.Equal(t, "candidate", result.Capability)
	assert.Empty(t, requested)
	result, err = ReviewUpstreamCancellations(context.Background(), scope, 1, true, 1)
	require.NoError(t, err)
	require.Len(t, requested, 2)
	assert.Len(t, requested[0], 100)
	assert.Len(t, requested[1], 2)
	assert.Equal(t, 100, result.NewlySynced)
	assert.Equal(t, 100, result.Different)
	assert.Equal(t, 4, result.Pending)
	assert.Equal(t, "verified", result.Capability)
	assert.True(t, result.RebuildPending)
	assert.Equal(t, map[string]int{"credential_unavailable": 1, "missing_call_id": 1, "not_found": 1, "invalid_response": 1}, result.Reasons)

	result, err = ReviewUpstreamCancellations(context.Background(), scope, 1, true, 1)
	require.NoError(t, err)
	require.Len(t, requested, 3)
	assert.ElementsMatch(t, []string{"missing-upstream", "invalid-tokens"}, requested[2])
	assert.Zero(t, result.NewlySynced)
	assert.Equal(t, 100, result.Synced)

	details, err := model.GetUpstreamBillingDetails(context.Background(), scope, 1, 1, false)
	require.NoError(t, err)
	require.Len(t, details.Items, 1)
	row := details.Items[0]
	values := make(map[string]string)
	setUpstreamCancellationDetailCSV(values, "zh", row.Cancellation)
	assert.Equal(t, "80", values["final_output"])
	assert.Equal(t, "40", values["delta_output"])
	assert.Equal(t, "0", values["final_cache_read"])
	assert.Equal(t, "Sub2API", values["usage_source"])
	summary, err := model.GetUpstreamSummaryPage(context.Background(), scope.Start, scope.End, scope.Start, model.UpstreamSummaryPageFilter{
		Level: "models", ChannelID: channelID, Page: 1, PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, summary.Models, 1)
	clear(values)
	setUpstreamCancellationSummaryCSV(values, summary.Models[0].Usage.Cancellation)
	assert.Equal(t, "100", values["confirmed"])
	assert.Equal(t, "4", values["pending"])
	assert.Equal(t, "8000", values["final_output"])
	assert.Equal(t, "4000", values["delta_output"])

	assert.Equal(t, 100, result.Unpublished)
	assert.Len(t, result.Receipts, 20)
	var historical model.Log
	require.NoError(t, model.DB.Where("request_id = ?", "no-id").Take(&historical).Error)
	date := time.Unix(historical.CreatedAt, 0).In(model.UsageAnalyticsZone()).Format(time.DateOnly)
	period, err := model.ResolveUsageAnalyticsPeriod("day", date, common.GetTimestamp())
	require.NoError(t, err)
	require.NoError(t, model.BuildBillingReportDay(context.Background(), period.StartTimestamp, "export-fixture", "runner", nil, nil))
	pinned, _, err := model.ResolveBillingReport(context.Background(), period.StartTimestamp, period.EndTimestamp-1, "")
	require.NoError(t, err)
	scope.URLKey = server.URL
	mapping := HistoricalUpstreamUsageBindingRequest{
		Evidence: "supplier_mapping", EvidenceRef: "supplier-ticket/23",
		Bindings: []HistoricalUpstreamUsageBinding{{LogID: int64(historical.Id), RequestID: "wrong-local-request", CallID: "historical-provider-call"}},
	}
	_, err = BindHistoricalUpstreamUsage(pinned, scope, 1, mapping)
	require.Error(t, err)
	mapping.Bindings[0].RequestID = historical.RequestId
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).Update("base_url", "https://different.example").Error)
	_, err = BindHistoricalUpstreamUsage(pinned, scope, 1, mapping)
	require.Error(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).Update("base_url", server.URL).Error)
	bound, err := BindHistoricalUpstreamUsage(pinned, scope, 1, mapping)
	require.NoError(t, err)
	require.Equal(t, 1, bound)
	bound, err = BindHistoricalUpstreamUsage(pinned, scope, 1, mapping)
	require.NoError(t, err)
	assert.Zero(t, bound)
	conflict := mapping
	conflict.Bindings = []HistoricalUpstreamUsageBinding{{LogID: int64(historical.Id), RequestID: historical.RequestId, CallID: "different-call"}}
	_, err = BindHistoricalUpstreamUsage(pinned, scope, 1, conflict)
	require.Error(t, err)

	result, err = ReviewUpstreamCancellations(context.Background(), scope, 1, true, 1)
	require.NoError(t, err)
	require.Len(t, requested, 4)
	assert.Contains(t, requested[3], "historical-provider-call")
	assert.Equal(t, 1, result.NewlySynced)
	assert.Equal(t, 100, result.Published)
	assert.Equal(t, 1, result.Unpublished)
	assert.Len(t, result.Receipts, 1)
	var current model.Log
	require.NoError(t, model.DB.First(&current, historical.Id).Error)
	assert.Equal(t, historical.Other, current.Other)
	assert.Equal(t, historical.CompletionTokens, current.CompletionTokens)

}
