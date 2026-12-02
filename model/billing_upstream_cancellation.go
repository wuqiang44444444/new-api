package model

import (
	"context"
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
	ID    string `json:"id"`
	Scope string `json:"scope"`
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

func UpstreamUsageCredentialScope(base *url.URL, key string) string {
	return common.GenerateHMAC("billing-sub2api-usage\x00" + base.String() + "\x00" + key)
}

type UpstreamUsageTokens struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

func (t *UpstreamUsageTokens) add(v UpstreamUsageTokens) {
	t.InputTokens += v.InputTokens
	t.OutputTokens += v.OutputTokens
	t.CacheReadTokens += v.CacheReadTokens
	t.CacheWriteTokens += v.CacheWriteTokens
}

func (t UpstreamUsageTokens) Sub(v UpstreamUsageTokens) UpstreamUsageTokens {
	return UpstreamUsageTokens{
		InputTokens: t.InputTokens - v.InputTokens, OutputTokens: t.OutputTokens - v.OutputTokens,
		CacheReadTokens: t.CacheReadTokens - v.CacheReadTokens, CacheWriteTokens: t.CacheWriteTokens - v.CacheWriteTokens,
	}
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
	Local     UpstreamUsageTokens   `json:"local"`
	Confirmed *UpstreamUsageTokens  `json:"confirmed,omitempty"`
	Delta     *UpstreamUsageTokens  `json:"delta,omitempty"`
	Source    string                `json:"source,omitempty"`
	Receipt   *UpstreamUsageReceipt `json:"receipt,omitempty"`
}

type UpstreamCancellationUsage struct {
	Requests      int64                `json:"requests"`
	Confirmed     int64                `json:"confirmed"`
	LocalReported int64                `json:"local_reported"`
	Synced        int64                `json:"synced"`
	Local         UpstreamUsageTokens  `json:"local"`
	Final         *UpstreamUsageTokens `json:"final,omitempty"`
	Delta         *UpstreamUsageTokens `json:"delta,omitempty"`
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
	dst.Local.add(source.Local)
	if source.Final != nil && source.Delta != nil {
		if dst.Final == nil {
			dst.Final = new(UpstreamUsageTokens)
			dst.Delta = new(UpstreamUsageTokens)
		}
		dst.Final.add(*source.Final)
		dst.Delta.add(*source.Delta)
	}
}

func upstreamCancellationTotal(d *UpstreamCancellationDetail) *UpstreamCancellationUsage {
	if d == nil {
		return nil
	}
	total := &UpstreamCancellationUsage{Requests: 1, Local: d.Local, Final: d.Confirmed, Delta: d.Delta}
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

func projectUpstreamCancellation(log Log, item UpstreamBillingDetailItem) *UpstreamCancellationDetail {
	v, ok := decodeUpstreamCancellation(log)
	if !ok || item.BillingMode != BillingReconciliationModeToken || item.Event != "call" {
		return nil
	}
	d := &UpstreamCancellationDetail{
		Local: UpstreamUsageTokens{int64(log.PromptTokens), item.OutputTokens, item.CacheReadTokens, item.CacheWriteTokens},
	}
	if v.StreamStatus.ResponseStatus == "completed" &&
		(v.AdminInfo.UsageBillingPath == "billing-usage-anthropic" || v.AdminInfo.UsageBillingPath == "billing-usage-openai") {
		d.setConfirmed(d.Local, "reported")
	}
	return d
}

func (d *UpstreamCancellationDetail) setConfirmed(v UpstreamUsageTokens, source string) {
	d.Confirmed = &v
	delta := v.Sub(d.Local)
	d.Delta, d.Source = &delta, source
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
			row.Cancellation.setConfirmed(rec.Usage, "sub2api")
			row.Cancellation.Receipt = &rec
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
	LogID     int64
	ChannelID int
	CreatedAt int64
	RequestID string
	Call      UpstreamUsageCall
	Detail    *UpstreamCancellationDetail
}

func (c UpstreamCancellationCandidate) receiptIdentity() string {
	return common.GenerateHMAC("billing-sub2api-call\x00" + c.Call.Scope + "\x00" + c.Call.ID)
}

type UpstreamUsageReceiptInput struct {
	Candidate UpstreamCancellationCandidate
	Receipt   UpstreamUsageReceipt
}

// SaveUpstreamUsageReceipts writes each validated batch with a rebuild marker
// in the same primary database transaction. The existing worker owns release.
func SaveUpstreamUsageReceipts(ctx context.Context, input []UpstreamUsageReceiptInput, actor int, batch string) (int, error) {
	inserted := 0
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		days := make(map[int64]struct{})
		for _, entry := range input {
			c := entry.Candidate
			if c.LogID <= 0 || c.ChannelID <= 0 || c.RequestID == "" || !ValidUpstreamUsageCallID(c.Call.ID) || len(c.Call.Scope) != 64 {
				return errors.New("invalid upstream usage identity")
			}
			r := entry.Receipt
			r.LogID, r.ChannelID, r.RequestID, r.Identity = c.LogID, c.ChannelID, c.RequestID, c.receiptIdentity()
			r.ActorID, r.BatchID, r.RecordedAt = actor, batch, common.GetTimestamp()
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&r)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				var previous UpstreamUsageReceipt
				if err := tx.Where("log_id = ? AND identity = ?", r.LogID, r.Identity).Take(&previous).Error; err != nil ||
					previous.ChannelID != r.ChannelID || previous.RequestID != r.RequestID {
					return errors.New("upstream usage identity already belongs to a different record")
				}
				continue
			}
			inserted++
			days[upstreamCancellationDay(c.CreatedAt)] = struct{}{}
		}
		for day := range days {
			// Preserve any separately scheduled replay versions for this day.
			revision := time.Now().UnixNano()
			requested := clause.Column{Table: clause.CurrentTable, Name: "requested_at"}
			if err := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "start"}},
				DoUpdates: clause.Assignments(map[string]any{
					"requested_at": gorm.Expr("CASE WHEN ? < ? THEN ? ELSE ? END", requested, revision, revision, requested),
				}),
			}).Create(&billingReportRebuild{Start: day, RequestedAt: revision}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}
