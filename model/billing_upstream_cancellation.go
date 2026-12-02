package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const UpstreamUsageCallContextKey = "billing_upstream_usage_call"

type UpstreamUsageCall struct {
	ID      string `json:"id"`
	Scope   string `json:"scope"`
	Version int    `json:"version,omitempty"`
}

var upstreamUsageCallIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func ValidUpstreamUsageCallID(s string) bool { return upstreamUsageCallIDPattern.MatchString(s) }

// UpstreamUsageBaseURL accepts only the configured base, never a URL supplied
// by the remote response or by the reconciliation API caller.
func UpstreamUsageBaseURL(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" ||
		u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	return u
}

func UpstreamUsageAddressMatchesReport(base *url.URL, reportURL string) bool {
	return reportURL != "" && normalizeBillingURLGroupKey(base.String()) == reportURL
}

func UpstreamUsageCredentialScope(base *url.URL, key string) string {
	return common.GenerateHMACWithKey([]byte(key), "billing-sub2api-usage-v2\x00"+base.String())
}

// LegacyUpstreamUsageCredentialScope lets still-verifiable records captured by
// the previous implementation keep using their original credential.
func LegacyUpstreamUsageCredentialScope(base *url.URL, key string) string {
	return common.GenerateHMAC("billing-sub2api-usage\x00" + base.String() + "\x00" + key)
}

type UpstreamUsageTokens struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

// UpstreamUsageMeters preserves per-meter presence in the reconciliation
// projection. A receipt itself requires all four meters.
type UpstreamUsageMeters struct {
	InputTokens      *int64 `json:"input_tokens,omitempty"`
	OutputTokens     *int64 `json:"output_tokens,omitempty"`
	CacheReadTokens  *int64 `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int64 `json:"cache_write_tokens,omitempty"`
}

func (t UpstreamUsageTokens) meters() UpstreamUsageMeters {
	return UpstreamUsageMeters{&t.InputTokens, &t.OutputTokens, &t.CacheReadTokens, &t.CacheWriteTokens}
}

func (t *UpstreamUsageMeters) add(v *UpstreamUsageMeters) {
	if v == nil {
		return
	}
	add := func(dst **int64, src *int64) {
		if src != nil {
			if *dst == nil {
				*dst = new(int64)
			}
			**dst += *src
		}
	}
	add(&t.InputTokens, v.InputTokens)
	add(&t.OutputTokens, v.OutputTokens)
	add(&t.CacheReadTokens, v.CacheReadTokens)
	add(&t.CacheWriteTokens, v.CacheWriteTokens)
}

func (t UpstreamUsageMeters) sub(v UpstreamUsageMeters) UpstreamUsageMeters {
	difference := func(a, b *int64) *int64 {
		if a == nil || b == nil {
			return nil
		}
		n := *a - *b
		return &n
	}
	return UpstreamUsageMeters{
		difference(t.InputTokens, v.InputTokens), difference(t.OutputTokens, v.OutputTokens),
		difference(t.CacheReadTokens, v.CacheReadTokens), difference(t.CacheWriteTokens, v.CacheWriteTokens),
	}
}

// Comparison classifies a difference when at least one comparable meter
// differs. Equality requires that every required meter could be compared.
func (d *UpstreamCancellationDetail) Comparison() string {
	if d == nil || d.Delta == nil {
		return "unknown"
	}
	complete := true
	for _, v := range []*int64{d.Delta.InputTokens, d.Delta.OutputTokens, d.Delta.CacheReadTokens, d.Delta.CacheWriteTokens} {
		if v == nil {
			complete = false
		} else if *v != 0 {
			return "different"
		}
	}
	if complete {
		return "matching"
	}
	return "unknown"
}

// UpstreamUsageReceipt adds supplier evidence without changing the original log.
type UpstreamUsageReceipt struct {
	LogID       int64               `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Identity    string              `gorm:"size:64;uniqueIndex;not null" json:"-"`
	ChannelID   int                 `json:"-"`
	RequestID   string              `gorm:"size:64" json:"-"`
	ActorID     int                 `json:"-"`
	BatchID     string              `gorm:"size:36" json:"-"`
	RecordedAt  int64               `json:"-"`
	Usage       UpstreamUsageTokens `gorm:"embedded"`
	Cache5m     *int64              `json:"cache_creation_5m_tokens,omitempty"`
	Cache30m    *int64              `json:"cache_creation_30m_tokens,omitempty"`
	Cache1h     *int64              `json:"cache_creation_1h_tokens,omitempty"`
	Cache12h    *int64              `json:"cache_creation_12h_tokens,omitempty"`
	ImageInput  *int64              `json:"image_input_tokens,omitempty"`
	ImageOutput *int64              `json:"image_output_tokens,omitempty"`
}

type UpstreamCancellationDetail struct {
	Local        UpstreamUsageMeters   `json:"local"`
	MeterVersion int                   `json:"meter_version,omitempty"`
	Confirmed    *UpstreamUsageMeters  `json:"confirmed,omitempty"`
	Delta        *UpstreamUsageMeters  `json:"delta,omitempty"`
	Source       string                `json:"source,omitempty"`
	Receipt      *UpstreamUsageReceipt `json:"receipt,omitempty"`
}

type UpstreamCancellationUsage struct {
	Requests      int64                `json:"requests"`
	Confirmed     int64                `json:"confirmed"`
	LocalReported int64                `json:"local_reported"`
	Synced        int64                `json:"synced"`
	Local         UpstreamUsageMeters  `json:"local"`
	MeterVersion  int                  `json:"meter_version,omitempty"`
	Final         *UpstreamUsageMeters `json:"final,omitempty"`
	Delta         *UpstreamUsageMeters `json:"delta,omitempty"`
}

func accumulateUpstreamCancellation(target **UpstreamCancellationUsage, source *UpstreamCancellationUsage) {
	if source == nil {
		return
	}
	if *target == nil {
		*target = &UpstreamCancellationUsage{}
	}
	dst := *target
	dst.Requests += source.Requests
	dst.Confirmed += source.Confirmed
	dst.LocalReported += source.LocalReported
	dst.Synced += source.Synced
	dst.MeterVersion = 1
	source = source.withMeterEvidence()
	dst.Local.add(&source.Local)
	if source.Final != nil {
		if dst.Final == nil {
			dst.Final = new(UpstreamUsageMeters)
		}
		dst.Final.add(source.Final)
	}
	if source.Delta != nil {
		if dst.Delta == nil {
			dst.Delta = new(UpstreamUsageMeters)
		}
		dst.Delta.add(source.Delta)
	}
}

func upstreamCancellationTotal(d *UpstreamCancellationDetail) *UpstreamCancellationUsage {
	if d == nil {
		return nil
	}
	total := &UpstreamCancellationUsage{Requests: 1, MeterVersion: 1, Local: d.Local, Final: d.Confirmed, Delta: d.Delta}
	switch d.Source {
	case "sub2api":
		total.Synced, total.Confirmed = 1, 1
	case "reported":
		total.LocalReported, total.Confirmed = 1, 1
	}
	return total
}

type upstreamCancellationLog struct {
	StreamStatus struct {
		EndReason      string `json:"end_reason"`
		ResponseStatus string `json:"response_status"`
	} `json:"stream_status"`
	AdminInfo struct {
		UsageBillingPath string            `json:"usage_billing_path"`
		Call             UpstreamUsageCall `json:"provider_usage_call"`
	} `json:"admin_info"`
}

func decodeUpstreamCancellation(log Log) (upstreamCancellationLog, bool) {
	var v upstreamCancellationLog
	ok := log.Type == LogTypeConsume && log.IsStream &&
		strings.Contains(log.Other, "client_gone") && common.UnmarshalJsonStr(log.Other, &v) == nil &&
		v.StreamStatus.EndReason == "client_gone"
	return v, ok
}

func projectUpstreamCancellation(log Log, item UpstreamBillingDetailItem, parsed parsedBillingReconciliationLog) *UpstreamCancellationDetail {
	v, ok := decodeUpstreamCancellation(log)
	if !ok || item.BillingMode != BillingReconciliationModeToken || item.Event != "call" {
		return nil
	}
	local := UpstreamUsageTokens{item.RecordedInputTokens, item.OutputTokens, item.CacheReadTokens, item.CacheWriteTokens}.meters()
	if item.DataQuality != nil && item.DataQuality.InputTokensUnavailableRequests != 0 {
		local.InputTokens = nil
	}
	if parsed.cacheReadEvidence != upstreamCacheRecorded {
		local.CacheReadTokens = nil
	}
	if parsed.cacheWriteEvidence != upstreamCacheRecorded {
		local.CacheWriteTokens = nil
	}
	d := &UpstreamCancellationDetail{Local: local, MeterVersion: 1}
	if v.StreamStatus.ResponseStatus == "completed" &&
		(v.AdminInfo.UsageBillingPath == "billing-usage-anthropic" || v.AdminInfo.UsageBillingPath == "billing-usage-openai") {
		d.setConfirmed(d.Local, "reported")
	}
	return d
}

func (d *UpstreamCancellationDetail) setConfirmed(v UpstreamUsageMeters, source string) {
	d.Confirmed = &v
	delta := v.sub(d.Local)
	d.Delta, d.Source = &delta, source
}

func (d *UpstreamCancellationDetail) ApplyReceipt(r UpstreamUsageReceipt, channel int, req string) {
	if d != nil && r.ChannelID == channel && req != "" && r.RequestID == req {
		d.setConfirmed(r.Usage.meters(), "sub2api")
		d.Receipt = &r
	}
}

// Old frozen cancellations did not preserve evidence for individual cache
// meters. Keep proven supplier receipt values, and do not infer local zero.
func (d *UpstreamCancellationDetail) restoreMeterEvidence(q *BillingReconciliationDataQuality) {
	if d == nil || d.MeterVersion != 0 {
		return
	}
	d.MeterVersion = 1
	d.Local.CacheReadTokens, d.Local.CacheWriteTokens = nil, nil
	if q != nil && q.InputTokensUnavailableRequests > 0 {
		d.Local.InputTokens = nil
	}
	if d.Source == "reported" {
		d.setConfirmed(d.Local, d.Source)
	} else if d.Receipt != nil {
		d.setConfirmed(d.Receipt.Usage.meters(), d.Source)
	}
}

func (s *UpstreamCancellationUsage) withMeterEvidence() *UpstreamCancellationUsage {
	if s.MeterVersion != 0 {
		return s
	}
	out := *s
	out.Local.CacheReadTokens, out.Local.CacheWriteTokens = nil, nil
	clearCache := func(v *UpstreamUsageMeters) *UpstreamUsageMeters {
		if v == nil {
			return nil
		}
		value := *v
		value.CacheReadTokens, value.CacheWriteTokens = nil, nil
		return &value
	}
	out.Final, out.Delta = clearCache(s.Final), clearCache(s.Delta)
	return &out
}

// loadUpstreamUsageReceipts enriches one bounded scan batch for live views
// and candidate builds. Published reads use the snapshot already in the row.
func loadUpstreamUsageReceipts(ctx context.Context, rows []UpstreamBillingDetailItem) error {
	var ids []int64
	for _, row := range rows {
		if row.Cancellation != nil && row.Cancellation.Confirmed == nil {
			ids = append(ids, row.RowId)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	receipts, err := upstreamUsageReceipts(ctx, ids)
	if err != nil {
		return err
	}
	for _, row := range rows {
		rec, found := receipts[row.RowId]
		if found && rec.ChannelID == row.ChannelId && rec.RequestID != "" && rec.RequestID == row.RequestId &&
			row.Cancellation != nil && row.Cancellation.Confirmed == nil {
			row.Cancellation.ApplyReceipt(rec, row.ChannelId, row.RequestId)
		}
	}
	return nil
}

func upstreamUsageReceipts(ctx context.Context, ids []int64) (map[int64]UpstreamUsageReceipt, error) {
	var receipts []UpstreamUsageReceipt
	if len(ids) > 0 {
		if err := usageReportMainDB(ctx).WithContext(ctx).Where("log_id IN ?", ids).Find(&receipts).Error; err != nil {
			return nil, err
		}
	}
	result := make(map[int64]UpstreamUsageReceipt, len(receipts))
	for _, r := range receipts {
		result[r.LogID] = r
	}
	return result, nil
}

type UpstreamCancellationCandidate struct {
	LogID          int64
	ChannelID      int
	CreatedAt      int64
	RequestID      string
	Call           UpstreamUsageCall
	Detail         *UpstreamCancellationDetail
	SourceRetained bool
	ReportURL      string
	Binding        *UpstreamUsageBinding
}

func upstreamUsageIdentity(call UpstreamUsageCall) string {
	sum := sha256.Sum256([]byte("billing-sub2api-call-v2\x00" + call.Scope + "\x00" + call.ID))
	return hex.EncodeToString(sum[:])
}

func legacyUpstreamUsageIdentity(scope, callID string) string {
	return common.GenerateHMAC("billing-sub2api-call\x00" + scope + "\x00" + callID)
}

type UpstreamUsageReceiptInput struct {
	Candidate   UpstreamCancellationCandidate
	Receipt     UpstreamUsageReceipt
	LegacyScope string
}

type SavedUpstreamUsageReceipts struct {
	Inserted int
	ByLog    map[int64]UpstreamUsageReceipt
}

// SaveUpstreamUsageReceipts writes the receipt and a full rebuild marker in
// one transaction. Its result always describes the persisted receipt.
func SaveUpstreamUsageReceipts(ctx context.Context, input []UpstreamUsageReceiptInput, actor int, batch string) (SavedUpstreamUsageReceipts, error) {
	saved := SavedUpstreamUsageReceipts{ByLog: make(map[int64]UpstreamUsageReceipt, len(input))}
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		days := make(map[int64]struct{})
		for _, entry := range input {
			c := entry.Candidate
			if c.LogID <= 0 || c.ChannelID <= 0 || c.RequestID == "" || !ValidUpstreamUsageCallID(c.Call.ID) || len(c.Call.Scope) != 64 {
				return errors.New("invalid upstream usage identity")
			}
			r := entry.Receipt
			r.LogID, r.ChannelID, r.RequestID, r.Identity = c.LogID, c.ChannelID, c.RequestID, upstreamUsageIdentity(c.Call)
			r.ActorID, r.BatchID, r.RecordedAt = actor, batch, common.GetTimestamp()
			if err := claimUpstreamUsageBinding(tx, UpstreamUsageBinding{
				LogID: r.LogID, Identity: r.Identity, ChannelID: r.ChannelID, RequestID: r.RequestID,
				CallID: c.Call.ID, Scope: c.Call.Scope,
			}); err != nil {
				return err
			}

			if entry.LegacyScope != "" {
				var previous []UpstreamUsageReceipt
				if err := tx.Where("identity = ?", legacyUpstreamUsageIdentity(entry.LegacyScope, c.Call.ID)).Limit(1).Find(&previous).Error; err != nil {
					return err
				}
				if len(previous) != 0 {
					old := previous[0]
					if old.LogID != r.LogID || old.ChannelID != r.ChannelID || old.RequestID != r.RequestID {
						return ErrUpstreamUsageBindingConflict
					}
					saved.ByLog[c.LogID] = old
					continue
				}
			}
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&r)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				var previous UpstreamUsageReceipt
				err := lockForUpdate(tx).Where("log_id = ? AND identity = ?", r.LogID, r.Identity).Take(&previous).Error
				if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && (previous.ChannelID != r.ChannelID || previous.RequestID != r.RequestID) {
					return ErrUpstreamUsageBindingConflict
				}
				if err != nil {
					return err
				}
				saved.ByLog[c.LogID] = previous
				continue
			}
			saved.ByLog[c.LogID] = r
			saved.Inserted++
			days[upstreamCancellationDay(c.CreatedAt)] = struct{}{}
		}
		return queueUpstreamUsageRebuilds(tx, days)
	})
	if err != nil {
		return SavedUpstreamUsageReceipts{}, err
	}
	return saved, nil
}

func queueUpstreamUsageRebuilds(tx *gorm.DB, days map[int64]struct{}) error {
	revision := time.Now().UnixNano()
	requested := clause.Column{Table: clause.CurrentTable, Name: "requested_at"}
	for day := range days {
		// A receipt changes billing facts even when the projection schema is current.
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "start"}},
			DoUpdates: clause.Assignments(map[string]any{
				"requested_at":            gorm.Expr("CASE WHEN ? < ? THEN ? ELSE ? END", requested, revision, revision, requested),
				"original_replay_version": 0, "detail_projection_version": 0,
			}),
		}).Create(&billingReportRebuild{Start: day, RequestedAt: revision}).Error; err != nil {
			return err
		}
	}
	return nil
}
