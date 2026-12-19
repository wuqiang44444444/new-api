package service

import (
	"bytes"
	"context"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
)

const sub2APIUsageBatchSize = 100

type upstreamSyncResult struct {
	NewlySynced int
	NotFound    int
	Reasons     map[string]int
}

type upstreamUsageCredential struct {
	key, scope, legacy string
}

func upstreamUsageCredentials(base *url.URL, channel *model.Channel) map[string]upstreamUsageCredential {
	credentials := make(map[string]upstreamUsageCredential)
	if base != nil {
		for _, key := range channel.GetKeys() {
			if key == "" {
				continue
			}
			c := upstreamUsageCredential{key, model.UpstreamUsageCredentialScope(base, key), model.LegacyUpstreamUsageCredentialScope(base, key)}
			credentials[c.scope], credentials[c.legacy] = c, c
		}
	}
	return credentials
}

func syncUpstreamCancellationCandidates(ctx context.Context, channel *model.Channel, base *url.URL,
	credentials map[string]upstreamUsageCredential, candidates []model.UpstreamCancellationCandidate,
	actorID int, result *upstreamSyncResult) {
	setting := channel.GetSetting()
	client, err := GetHttpClientWithProxySettings(setting.Proxy, setting)
	if err != nil {
		result.Reasons["query_failed"] += len(candidates)
		return
	}
	lookupClient := *client
	lookupClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	base.Path += "/v1/usage/calls/batch"
	if base.RawPath != "" {
		base.RawPath += "/v1/usage/calls/batch"
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].Call.Scope < candidates[j].Call.Scope })
	batchID := uuid.NewString()
	deadline, bounded := ctx.Deadline()

	for offset := 0; offset < len(candidates); {
		end := offset + 1
		for end < len(candidates) && end-offset < sub2APIUsageBatchSize && candidates[end].Call.Scope == candidates[offset].Call.Scope {
			end++
		}
		if ctx.Err() != nil || (bounded && time.Until(deadline) < 3*time.Second) {
			result.Reasons["query_failed"] += len(candidates) - offset
			break
		}
		group := candidates[offset:end]
		offset = end
		credential := credentials[group[0].Call.Scope]
		rows, reason := querySub2APIUsage(ctx, &lookupClient, base.String(), credential.key, group)
		if reason != "" {
			result.Reasons[reason] += len(group)
			continue
		}
		var valid []model.UpstreamUsageReceiptInput
		for _, row := range group {
			item, found := rows[row.Call.ID]
			if !found {
				result.Reasons["invalid_response"]++
				continue
			}
			if item.Status == "not_found" {
				result.NotFound++
				continue
			}
			receipt, ok := item.receipt(row.Call.ID)
			if !ok {
				result.Reasons["invalid_response"]++
				continue
			}

			valid = append(valid, model.UpstreamUsageReceiptInput{Candidate: row, Receipt: receipt, LegacyScope: credential.legacy})
		}
		if len(valid) == 0 {
			continue
		}
		saved, err := model.SaveUpstreamUsageReceipts(ctx, valid, actorID, batchID)
		if err != nil {
			result.Reasons["save_failed"] += len(valid)
			continue
		}
		result.NewlySynced += saved
	}
}

type sub2APIUsageResult struct {
	CallID  string               `json:"call_id"`
	Status  string               `json:"status"`
	Records []sub2APIUsageRecord `json:"records"`
}

type sub2APIUsageRecord struct {
	CallID      string `json:"call_id"`
	Input       *int64 `json:"input_tokens"`
	Output      *int64 `json:"output_tokens"`
	CacheRead   *int64 `json:"cache_read_tokens"`
	CacheWrite  *int64 `json:"cache_creation_tokens"`
	Cache5m     *int64 `json:"cache_creation_5m_tokens"`
	Cache30m    *int64 `json:"cache_creation_30m_tokens"`
	Cache1h     *int64 `json:"cache_creation_1h_tokens"`
	Cache12h    *int64 `json:"cache_creation_12h_tokens"`
	ImageInput  *int64 `json:"image_input_tokens"`
	ImageOutput *int64 `json:"image_output_tokens"`
}

func (item sub2APIUsageResult) receipt(id string) (model.UpstreamUsageReceipt, bool) {
	if item.Status != "billed" || len(item.Records) != 1 || item.Records[0].CallID != id {
		return model.UpstreamUsageReceipt{}, false
	}
	r := item.Records[0]
	for _, count := range []*int64{r.Input, r.Output, r.CacheRead, r.CacheWrite} {
		if count == nil || *count < 0 || *count > math.MaxInt32 {
			return model.UpstreamUsageReceipt{}, false
		}
	}
	for _, count := range []*int64{r.Cache5m, r.Cache30m, r.Cache1h, r.Cache12h, r.ImageInput, r.ImageOutput} {
		if count != nil && (*count < 0 || *count > math.MaxInt32) {
			return model.UpstreamUsageReceipt{}, false
		}
	}
	return model.UpstreamUsageReceipt{
		Usage:   model.UpstreamUsageTokens{InputTokens: *r.Input, OutputTokens: *r.Output, CacheReadTokens: *r.CacheRead, CacheWriteTokens: *r.CacheWrite},
		Cache5m: r.Cache5m, Cache30m: r.Cache30m, Cache1h: r.Cache1h, Cache12h: r.Cache12h, ImageInput: r.ImageInput, ImageOutput: r.ImageOutput,
	}, true
}

func querySub2APIUsage(ctx context.Context, client *http.Client, endpoint, key string, candidates []model.UpstreamCancellationCandidate) (map[string]sub2APIUsageResult, string) {
	timeout := 12 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline)-2*time.Second)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	requested := make(map[string]int, len(candidates))
	var ids []string
	for _, candidate := range candidates {
		id := candidate.Call.ID
		if requested[id] == 0 {
			ids = append(ids, id)
		}
		requested[id]++
	}

	body, err := common.Marshal(map[string][]string{"call_ids": ids})
	if err != nil {
		return nil, "query_failed"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, "query_failed"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := client.Do(req)
	if err != nil {
		return nil, "query_failed"
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, "unauthorized"
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return nil, "unsupported"
	default:
		return nil, "query_failed"
	}

	const maxBytes = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	var envelope struct {
		Data []sub2APIUsageResult `json:"data"`
	}
	if err != nil || len(raw) > maxBytes || common.Unmarshal(raw, &envelope) != nil || envelope.Data == nil {
		return nil, "invalid_response"
	}
	results := make(map[string]sub2APIUsageResult, len(envelope.Data))
	counts := make(map[string]int, len(envelope.Data))
	for _, item := range envelope.Data {
		counts[item.CallID]++
		if requested[item.CallID] == 1 && counts[item.CallID] == 1 {
			results[item.CallID] = item
		} else {
			delete(results, item.CallID)
		}
	}
	return results, ""
}
