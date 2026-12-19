package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strings"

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

	RequestID string
	Call      UpstreamUsageCall

	ReportURL string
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

// SaveUpstreamUsageReceipts returns the number of newly stored receipts.
func SaveUpstreamUsageReceipts(ctx context.Context, input []UpstreamUsageReceiptInput, actor int, batch string) (int, error) {
	var saved int
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
				continue
			}
			saved++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return saved, nil
}
