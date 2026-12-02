package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const sub2APIUsageBatchSize = 100

type UpstreamCancellationReview struct {
	Total                int                               `json:"total"`
	Reported             int                               `json:"reported"`
	Synced               int                               `json:"synced"`
	Pending              int                               `json:"pending"`
	Eligible             int                               `json:"eligible"`
	Matching             int                               `json:"matching"`
	Different            int                               `json:"different"`
	ComparisonIncomplete int                               `json:"comparison_incomplete"`
	NewlySynced          int                               `json:"newly_synced"`
	RebuildPending       bool                              `json:"rebuild_pending"`
	RebuildFailed        int                               `json:"rebuild_failed"`
	Published            int                               `json:"published"`
	CanRequeue           bool                              `json:"can_requeue"`
	Capability           string                            `json:"capability"`
	Reasons              map[string]int                    `json:"reasons"`
	ReceiptPage          int                               `json:"receipt_page"`
	ReceiptPageSize      int                               `json:"receipt_page_size"`
	Unpublished          int                               `json:"unpublished"`
	Receipts             []upstreamCancellationReceiptView `json:"receipts"`
}

type upstreamCancellationReceiptView struct {
	LogID     int64                             `json:"log_id"`
	RequestID string                            `json:"request_id"`
	CreatedAt int64                             `json:"created_at"`
	Status    string                            `json:"status"`
	Reason    string                            `json:"reason,omitempty"`
	Detail    *model.UpstreamCancellationDetail `json:"detail"`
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

func ReviewUpstreamCancellations(ctx context.Context, filter model.UpstreamBillingDetailFilter, actorID int, syncUsage bool, page int) (UpstreamCancellationReview, error) {
	const pageSize = 20
	result := UpstreamCancellationReview{Capability: "unverified", Reasons: make(map[string]int), ReceiptPage: max(1, page), ReceiptPageSize: pageSize}
	if len(filter.ChannelIds) != 1 || filter.ChannelIds[0] <= 0 {
		return result, errors.New("one upstream channel is required")
	}
	channel, err := model.GetChannelById(filter.ChannelIds[0], true)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return result, err
	}
	var base *url.URL
	var credentials map[string]upstreamUsageCredential
	if channel != nil {
		base = model.UpstreamUsageBaseURL(channel.GetBaseURL())
		if channel.Type == constant.ChannelTypeSub2API {
			result.Capability = "candidate"
		}
		credentials = upstreamUsageCredentials(base, channel)
	}

	var candidates, synced []model.UpstreamCancellationCandidate
	err = model.ScanUpstreamCancellations(ctx, filter, func(row model.UpstreamCancellationCandidate) error {
		result.Total++
		if row.Detail.Confirmed != nil {
			result.countComparison(row.Detail)
			switch row.Detail.Source {
			case "sub2api":
				if credentials[row.Call.Scope].key != "" {
					result.Capability = "verified"
				}
				result.Synced++
				synced = append(synced, row)
			case "reported":
				result.Reported++
			}
			return nil
		}
		result.Pending++
		if !row.SourceRetained {
			result.Reasons["source_missing"]++
			return nil
		}
		if !model.ValidUpstreamUsageCallID(row.Call.ID) || row.RequestID == "" {
			result.Reasons["missing_call_id"]++
			return nil
		}
		credential := credentials[row.Call.Scope]
		if credential.key == "" {
			result.Reasons["credential_unavailable"]++
			return nil
		}
		if result.Capability != "verified" {
			result.Capability = "candidate"
		}
		result.Eligible++
		if syncUsage {
			// Upgrading an identity verified with the legacy reference is safe.
			row.Call.Scope = credential.scope
			candidates = append(candidates, row)
		}
		return nil
	})
	if err != nil {
		return result, err
	}

	if len(candidates) > 0 {
		added := syncUpstreamCancellationCandidates(ctx, channel, base, credentials, candidates, actorID, &result)
		synced = append(synced, added...)
	}

	states, err := model.UpstreamCancellationReceiptStates(ctx, synced)
	if err != nil {
		return result, err
	}
	if syncUsage {
		if err := model.RequeueUnpublishedUpstreamUsage(ctx, states); err != nil {
			return result, err
		}
		for i := range states {
			if states[i].Reason == "not_queued" && states[i].Candidate.SourceRetained {
				states[i].State, states[i].Reason = "pending", ""
			}
		}
	}
	// Latest first so recently synced rows can be found without paging.
	sort.Slice(states, func(i, j int) bool { return states[i].Candidate.LogID > states[j].Candidate.LogID })
	var unpublished []model.UpstreamCancellationReceiptStatus
	for _, state := range states {
		if state.State == "published" {
			result.Published++
			continue
		}
		if state.State == "pending" {
			result.RebuildPending = true
		} else {
			result.RebuildFailed++
			if state.Reason == "not_queued" && state.Candidate.SourceRetained {
				result.CanRequeue = true
			}
			if state.Reason == "not_queued" && !state.Candidate.SourceRetained {
				state.Reason = "source_missing"
			}
		}
		unpublished = append(unpublished, state)
	}
	result.Unpublished = len(unpublished)
	result.ReceiptPage = min(result.ReceiptPage, max(1, (result.Unpublished+pageSize-1)/pageSize))
	offset := (result.ReceiptPage - 1) * pageSize
	for _, state := range unpublished[offset:min(offset+pageSize, result.Unpublished)] {
		row := state.Candidate
		result.Receipts = append(result.Receipts, upstreamCancellationReceiptView{
			LogID: row.LogID, RequestID: row.RequestID, CreatedAt: row.CreatedAt,
			Status: state.State, Reason: state.Reason, Detail: row.Detail,
		})
	}
	return result, nil
}

func (r *UpstreamCancellationReview) countComparison(detail *model.UpstreamCancellationDetail) {
	switch detail.Comparison() {
	case "matching":
		r.Matching++
	case "different":
		r.Different++
	default:
		r.ComparisonIncomplete++
	}
}

func syncUpstreamCancellationCandidates(ctx context.Context, channel *model.Channel, base *url.URL,
	credentials map[string]upstreamUsageCredential, candidates []model.UpstreamCancellationCandidate,
	actorID int, result *UpstreamCancellationReview) []model.UpstreamCancellationCandidate {
	setting := channel.GetSetting()
	client, err := GetHttpClientWithProxySettings(setting.Proxy, setting)
	if err != nil {
		result.Reasons["query_failed"] += len(candidates)
		return nil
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
	var synced []model.UpstreamCancellationCandidate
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
			if reason == "unsupported" && result.Capability != "verified" {
				result.Capability = "unsupported"
			}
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
				result.Reasons["not_found"]++
				continue
			}
			receipt, ok := item.receipt(row.Call.ID)
			if !ok {
				result.Reasons["invalid_response"]++
				continue
			}
			result.Capability = "verified"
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
		result.NewlySynced += saved.Inserted
		result.Synced += len(saved.ByLog)
		result.Pending -= len(saved.ByLog)
		result.Eligible -= len(saved.ByLog)
		for _, entry := range valid {
			row := entry.Candidate
			stored, ok := saved.ByLog[row.LogID]
			if ok {
				row.Detail.ApplyReceipt(stored, row.ChannelID, row.RequestID)
				result.countComparison(row.Detail)
				synced = append(synced, row)
			}
		}
	}
	return synced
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
