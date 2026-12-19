package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	BillingReconciliationModeToken            = "token"
	BillingReconciliationModePerCall          = "per_call"
	BillingReconciliationModePerImage         = "per_image"
	BillingReconciliationModePerSecond        = "per_second"
	BillingReconciliationModeDurationAndCount = "duration_and_count"
	BillingReconciliationModeUnknown          = "unknown"
)

// ValidBillingReconciliationMode validates the persisted mode used by reports and their detail filters.
func ValidBillingReconciliationMode(mode string) bool {
	switch mode {
	case BillingReconciliationModeToken, BillingReconciliationModePerCall, BillingReconciliationModePerImage, BillingReconciliationModePerSecond, BillingReconciliationModeDurationAndCount, BillingReconciliationModeUnknown, ArkCacheBillingMode:
		return true
	default:
		return false
	}
}

var ErrBillingReconciliationVersionConflict = errors.New("billing reconciliation version conflict")

type ProviderBillingDiscount struct {
	Id               int64           `json:"id"`
	PeriodStart      int64           `json:"period_start" gorm:"bigint;not null;uniqueIndex:idx_provider_billing_discount_key,priority:1"`
	ChannelId        int             `json:"channel_id" gorm:"not null;uniqueIndex:idx_provider_billing_discount_key,priority:2;index"`
	ProviderModel    string          `json:"provider_model" gorm:"type:varchar(255);not null;uniqueIndex:idx_provider_billing_discount_key,priority:3"`
	BillingMode      string          `json:"billing_mode" gorm:"type:varchar(32);not null;uniqueIndex:idx_provider_billing_discount_key,priority:4"`
	Discount         decimal.Decimal `json:"discount" gorm:"type:decimal(12,8);not null"`
	CopiedFromPeriod int64           `json:"copied_from_period,omitempty" gorm:"bigint;not null"`
	Version          int64           `json:"version" gorm:"bigint;not null"`
	Reason           string          `json:"reason" gorm:"type:varchar(255);not null"`
	CreatedBy        int             `json:"created_by" gorm:"not null"`
	UpdatedBy        int             `json:"updated_by" gorm:"not null"`
	CreatedAt        int64           `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt        int64           `json:"updated_at" gorm:"autoUpdateTime"`
}

// ProviderBillingAudit is append-only. Corrections are represented by a new
// versioned write and a new audit row; no update/delete entry point is exposed.
type ProviderBillingAudit struct {
	Id         int64  `json:"id"`
	EntityType string `json:"entity_type" gorm:"type:varchar(32);not null;index:idx_provider_billing_audit_entity,priority:1"`
	EntityHash string `json:"entity_hash" gorm:"type:char(64);not null;index:idx_provider_billing_audit_entity,priority:2"`
	EntityKey  string `json:"entity_key" gorm:"type:text;not null"`
	Action     string `json:"action" gorm:"type:varchar(32);not null"`
	Before     string `json:"before" gorm:"type:text;not null"`
	After      string `json:"after" gorm:"type:text;not null"`
	Reason     string `json:"reason" gorm:"type:varchar(255);not null"`
	OperatorId int    `json:"operator_id" gorm:"not null;index"`
	CreatedAt  int64  `json:"created_at" gorm:"autoCreateTime;index"`
}

func migrateBillingReconciliationDB() error {
	if err := DB.AutoMigrate(
		&ProviderBillingDiscount{},
		&ProviderBillingAudit{},
		&ProviderChannelBillingDiscount{},
		&ProviderChannelBillingConfig{},
		&ProviderURLGroupDisplayName{},
	); err != nil {
		return err
	}
	return migrateBillingStatementTaskIndex(DB)
}

type billingReconciliationLog struct {
	sourceID         int64
	RequestId        string
	IsStream         *bool
	GroupName        string
	Content          string
	UserId           int
	TokenId          int
	TokenName        string
	ChannelId        int
	ModelName        string
	Type             int
	CreatedAt        int64
	PromptTokens     int
	CompletionTokens int
	Quota            int
	Other            string
}

// upstreamTestPricingRecord is the pricing evidence a channel test persists at
// its own log boundary (other["test_pricing"]). New records carry the engine's
// pre-discount original directly; historical rows lack it and fall back to
// evidence-based classification.
type upstreamTestPricingRecord struct {
	Version       int     `json:"version"`
	Mode          string  `json:"mode"`
	Status        string  `json:"status"`
	OriginalQuota *int64  `json:"original_quota"`
	ExprVersion   int     `json:"expr_version,omitempty"`
	QuotaPerUnit  float64 `json:"quota_per_unit,omitempty"`
}

const (
	upstreamTestPricingModeRatio      = "ratio"
	upstreamTestPricingModeFixedPrice = "fixed_price"
	upstreamTestPricingModeTieredExpr = "tiered_expr"

	upstreamTestPricingStatusSettled   = "settled"
	upstreamTestPricingStatusEstimated = "estimated"
)

type parsedBillingReconciliationLog struct {
	frozenBillableSeconds    *decimal.Decimal
	frozenSecondsMissing     *bool
	customerModel            string
	refundTaskID             string
	inputTokens              int64
	recordedInputTokens      int64
	outputTokens             int64
	inputTokensUnavailable   bool
	cacheWriteUnavailable    bool
	billingMode              string
	isRequest                bool
	requestCount             int64
	isRefund                 bool
	isChannelTest            bool
	hasExpression            bool
	taskID                   string
	isTask                   bool
	taskBillingEvent         string
	hasImageCount            bool
	completedImageCount      int64
	billableImageCount       *int64
	billableImageApplicable  bool
	imageTaskFullyRefunded   bool
	modelRatio               *float64
	completionRatio          *float64
	modelPrice               *float64
	testPricing              *upstreamTestPricingRecord
	cacheReadTokens          int64
	cacheReadUnavailable     bool
	cacheReadEvidence        upstreamCacheEvidence
	cacheWriteEvidence       upstreamCacheEvidence
	cacheWrite               billingStatementCacheWriteTokens
	discountRatio            *float64
	groupName                string
	groupRatioSource         string
	contractDiscountRatio    *float64
	contractEvidence         bool
	contractApplicableKnown  bool
	contractApplicable       bool
	contractId               float64
	contractVersion          float64
	contractName             string
	refundPreauthLogId       int64
	refundPreauthMatched     bool
	refundOriginalRequestID  string
	refundOriginalIsStream   *bool
	hasAuxiliaryCharge       bool
	fundingAdjustmentFailed  bool
	recordedOriginalQuota    *int64
	replayedOriginalQuota    *int64
	derivedOutputImageTokens *int
	contractSettlement       *CustomerContractSettlement
	originalReplayReason     string
	frozenReplay             *FrozenChargeReplay
	priceMarker              string
	providerModel            string
	unavailable              bool

	imageRefundEvidenceConflict bool
	imagePrecharge              *ImageStatementPrecharge
	imageRefundTaskFinishTime   *int64
}

func parseBillingReconciliationLog(log billingReconciliationLog) parsedBillingReconciliationLog {
	test := isNativeChannelTestLog(log.Type, log.TokenId, log.TokenName, log.Content)
	parsed := parsedBillingReconciliationLog{isChannelTest: test, cacheWriteUnavailable: test, billingMode: BillingReconciliationModeUnknown, isRequest: log.Type == LogTypeConsume, isRefund: log.Type == LogTypeRefund}
	parsed.customerModel = log.ModelName
	parsed.groupName = log.GroupName
	parsed.inputTokens = max(int64(log.PromptTokens), 0)
	parsed.recordedInputTokens = parsed.inputTokens
	parsed.outputTokens = max(int64(log.CompletionTokens), 0)
	if strings.TrimSpace(log.Other) == "" {
		if log.PromptTokens > 0 || log.CompletionTokens > 0 {
			parsed.billingMode = BillingReconciliationModeToken
		}
		parsed.unavailable = true
		return parsed
	}
	var other map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(log.Other, &other); err != nil {
		parsed.unavailable = true
		return parsed
	}
	if log.Type == LogTypeConsume && isArkStorageCharge(log.RequestId, log.CreatedAt, other) {
		parsed.isRequest = false
		parsed.billingMode = ArkCacheBillingMode
		parsed.cacheWrite.known = true
		parsed.contractApplicableKnown = true
		quota := int64(log.Quota)
		parsed.recordedOriginalQuota = &quota
		return parsed
	}
	cacheReadTokens, cacheReadKnown := billingBreakdownNonNegativeInt(other["cache_tokens"])
	parsed.cacheReadTokens = cacheReadTokens
	path := strings.TrimSuffix(billingBreakdownString(other["request_path"]), "/")
	image := path == "/v1/images/generations" || path == "/v1/images/edits"
	parsed.cacheReadEvidence = upstreamCacheMeterEvidence(other, "cache_read_tokens_reported", cacheReadKnown)
	_, cacheReadInstrumented := other["cache_read_tokens_reported"]
	parsed.cacheReadUnavailable = (image || cacheReadInstrumented) && parsed.cacheReadEvidence != upstreamCacheRecorded
	parsed.cacheWrite = normalizedBillingBreakdownCacheWriteTokens(other)
	if !parsed.cacheWrite.known {
		if nativeUsageLogOmitsZeroCacheWrite(log, other) || historicalTestOmitsCacheWrite(log, other) {
			parsed.cacheWrite.known = true
			parsed.cacheWrite.tiers = zeroBillingCacheWrites()
		}
	}
	parsed.cacheWriteEvidence = upstreamCacheMeterEvidence(other, "cache_write_tokens_reported", parsed.cacheWrite.known)
	parsed.cacheWriteUnavailable = !parsed.cacheWrite.known && parsed.isChannelTest
	if raw := other["test_pricing"]; len(raw) > 0 && parsed.isChannelTest {
		var record upstreamTestPricingRecord
		// An invalid explicit record must not fall through to historical pricing.
		_ = common.Unmarshal(raw, &record)
		parsed.testPricing = &record
	}
	parsed.providerModel = billingBreakdownString(other["upstream_model_name"])
	isModelMapped, _ := billingReconciliationBool(other["is_model_mapped"])
	if parsed.providerModel == "" && !isModelMapped {
		// The relay sends the requested model name upstream unless model mapping
		// was explicitly applied. Legacy logs already persist that mapping marker,
		// so an unmarked row is an exact identity, not an unknown-model fallback.
		parsed.providerModel = strings.TrimSpace(log.ModelName)
	}

	snapshotRaw := other["statement_snapshot"]
	var imageRefundMode string
	var imagePrecharge ImageStatementPrecharge
	var quotaSaturated bool
	if adminRaw := other["admin_info"]; len(adminRaw) > 0 {
		var adminInfo map[string]json.RawMessage
		if common.Unmarshal(adminRaw, &adminInfo) != nil {
			parsed.imageRefundEvidenceConflict = true
		} else {
			if len(snapshotRaw) == 0 {
				snapshotRaw = adminInfo["statement_snapshot"]
			}
			parsed.fundingAdjustmentFailed, _ = billingReconciliationBool(adminInfo[StatementFundingAdjustmentFailedKey])
			imageRefundMode = billingBreakdownString(adminInfo[StatementImageRefundModeLogKey])
			quotaSaturated = len(adminInfo["quota_saturation"]) > 0
			if raw := adminInfo[StatementImagePrechargeLogKey]; len(raw) > 0 {
				if common.Unmarshal(raw, &imagePrecharge) != nil {
					imagePrecharge = ImageStatementPrecharge{}
				}
			}
			if raw := adminInfo[StatementOriginalQuotaLogKey]; string(raw) != "null" {
				if original, ok := billingBreakdownNonNegativeInt(raw); ok {
					parsed.recordedOriginalQuota = &original
				}
			}
		}
	}
	if log.Type == LogTypeRefund {
		// 人工退款关联（质量方案阶段 B）：只读取显式的原预扣引用身份，
		// 不按时间、金额或模型猜测关联；引用有效性由退款事实层校验。
		if adminRaw := other["admin_info"]; len(adminRaw) > 0 {
			var adminInfo map[string]json.RawMessage
			if common.Unmarshal(adminRaw, &adminInfo) == nil {
				preauthId, _ := billingReconciliationFloat(adminInfo["original_preauth_log_id"])
				parsed.refundPreauthLogId = int64(preauthId)
			}
		}
	}
	var snapshot map[string]json.RawMessage
	if len(snapshotRaw) > 0 {
		if common.Unmarshal(snapshotRaw, &snapshot) == nil {
			snapshotMode := billingBreakdownString(snapshot["billing_mode"])
			if ValidBillingReconciliationMode(snapshotMode) {
				parsed.billingMode = snapshotMode
			}
			if providerModel := billingBreakdownString(snapshot["provider_model"]); providerModel != "" {
				parsed.providerModel = providerModel
			}
			if customerModel := billingBreakdownString(snapshot["customer_model"]); customerModel != "" {
				parsed.customerModel = customerModel
			}
		}
	}
	requestPath := billingBreakdownString(other["request_path"])
	isTask, _ := billingReconciliationBool(other["is_task"])
	parsed.taskID = billingBreakdownString(other["task_id"])
	parsed.isTask = isTask
	parsed.taskBillingEvent = billingBreakdownString(other["task_billing_event"])
	parsed.hasImageCount = len(other["image_count"]) > 0
	if count, ok := billingBreakdownNonNegativeInt(other["completed_image_count"]); ok && count <= int64(dto.MaxImageN) {
		parsed.completedImageCount = count
	}
	if parsed.billingMode == BillingReconciliationModeUnknown && (isTask || billingBreakdownString(other["task_id"]) != "" || strings.Contains(requestPath, "/mj/")) {
		parsed.billingMode = BillingReconciliationModePerCall
	}
	if parsed.billingMode == BillingReconciliationModeUnknown && billingBreakdownString(other["billing_mode"]) == "tiered_expr" {
		parsed.billingMode = BillingReconciliationModeToken
	}
	modelPrice, modelPriceOk := billingReconciliationFloat(billingReconciliationSnapshotRaw(snapshot, other, "model_price"))
	if parsed.billingMode == BillingReconciliationModeUnknown && modelPriceOk && modelPrice > 0 {
		parsed.billingMode = BillingReconciliationModePerCall
	}
	if modelPriceOk {
		parsed.modelPrice = &modelPrice
	}
	modelRatio, modelRatioOk := billingReconciliationFloat(billingReconciliationSnapshotRaw(snapshot, other, "model_ratio"))
	if parsed.billingMode == BillingReconciliationModeUnknown && modelRatioOk && modelRatio > 0 {
		parsed.billingMode = BillingReconciliationModeToken
	}
	// 渠道测试原价还原需要记录发生时的倍率证据；只冻结数值本身，不读当前配置。
	if modelRatioOk {
		parsed.modelRatio = &modelRatio
	}
	if completionRatio, ok := billingReconciliationFloat(billingReconciliationSnapshotRaw(snapshot, other, "completion_ratio")); ok {
		parsed.completionRatio = &completionRatio
	}
	if parsed.billingMode == BillingReconciliationModeUnknown && (log.PromptTokens > 0 || log.CompletionTokens > 0 || parsed.cacheReadTokens > 0 || parsed.cacheWrite.total > 0) {
		parsed.billingMode = BillingReconciliationModeToken
	}
	if ratio, ok := billingReconciliationFloat(billingReconciliationSnapshotRaw(snapshot, other, "group_ratio")); ok && ratio > 0 {
		parsed.discountRatio = &ratio
		parsed.groupRatioSource = "group"
	}
	if ratio, ok := billingReconciliationFloat(billingReconciliationSnapshotRaw(snapshot, other, "user_group_ratio")); ok && ratio > 0 {
		parsed.discountRatio = &ratio
		parsed.groupRatioSource = "user_exclusive"
	}
	if ratio, ok := billingReconciliationFloat(billingReconciliationSnapshotRaw(snapshot, other, "contract_discount")); ok && ratio > 0 {
		parsed.contractDiscountRatio = &ratio
	}
	// 折扣组合的键事实（1.3）：合同适用状态、身份与版本只取发生时冻结值；
	// 未命中合同时显式记录 false；历史完全无合同记录时按合同因子 1 估算。
	parsed.contractEvidence = len(billingReconciliationSnapshotRaw(snapshot, other, "contract_discount")) > 0 || len(billingReconciliationSnapshotRaw(snapshot, other, "contract_applicable")) > 0
	if applicable, ok := billingReconciliationBool(billingReconciliationSnapshotRaw(snapshot, other, "contract_applicable")); ok {
		parsed.contractApplicableKnown = true
		parsed.contractApplicable = applicable
	}
	if parsed.contractApplicableKnown && !parsed.contractApplicable && parsed.contractDiscountRatio != nil {
		parsed.unavailable = true
	}
	parsed.contractId, _ = billingReconciliationFloat(billingReconciliationSnapshotRaw(snapshot, other, "contract_id"))
	parsed.contractVersion, _ = billingReconciliationFloat(billingReconciliationSnapshotRaw(snapshot, other, "contract_version"))
	parsed.contractName = billingBreakdownString(billingReconciliationSnapshotRaw(snapshot, other, "contract_name"))
	// Tool and operation surcharges are appended after the model charge and do
	// not carry a separate historical quota amount. Do not pretend the whole
	// settled quota can be reversed by a price ratio when such a surcharge is
	// present.
	parsed.hasAuxiliaryCharge = len(other["tool_surcharges"]) > 0 ||
		len(other["fee_quota"]) > 0 || len(other["image_generation_call_price"]) > 0 ||
		len(other["web_search_price"]) > 0 || len(other["file_search_price"]) > 0
	violationFee, _ := billingReconciliationBool(other["violation_fee"])
	parsed.imageRefundEvidenceConflict = parsed.imageRefundEvidenceConflict || quotaSaturated || parsed.hasAuxiliaryCharge || violationFee
	priceMarkers := []string{
		billingReconciliationRawMarker(billingReconciliationSnapshotRaw(snapshot, other, "model_price")),
		billingReconciliationRawMarker(billingReconciliationSnapshotRaw(snapshot, other, "model_ratio")),
		billingReconciliationRawMarker(billingReconciliationSnapshotRaw(snapshot, other, "completion_ratio")),
		billingReconciliationRawMarker(billingReconciliationSnapshotRaw(snapshot, other, "cache_ratio")),
		billingReconciliationRawMarker(billingReconciliationSnapshotRaw(snapshot, other, "group_ratio")),
		billingReconciliationRawMarker(billingReconciliationSnapshotRaw(snapshot, other, "contract_discount")),
		billingReconciliationRawMarker(billingReconciliationSnapshotRaw(snapshot, other, "expr_b64")),
	}
	for _, marker := range priceMarkers {
		if marker != "" {
			parsed.priceMarker = strings.Join(priceMarkers, "|")
			break
		}
	}
	billingStatementTaskFacts(log, other, snapshot, &parsed)
	billingStatementBatchFacts(log, other, &parsed)
	applyUpstreamTaskCacheApplicability(log, other, snapshot, &parsed)
	if total, known := billingBreakdownInputTokens(billingStatementBreakdownLog{PromptTokens: log.PromptTokens}, other, parsed.cacheReadTokens, parsed.cacheWrite.total); known {
		parsed.inputTokens = total
	} else if parsed.cacheReadTokens > 0 || parsed.cacheWrite.total > 0 {
		// Cache-bearing rows without a frozen input semantic cannot be added
		// to normalized totals. Keep known money and cache usage independently.
		parsed.inputTokens = 0
		parsed.inputTokensUnavailable = true
	}
	if billingBreakdownString(other["billing_usage_status"]) == "unverified" {
		parsed.inputTokens, parsed.outputTokens, parsed.cacheReadTokens = 0, 0, 0
		parsed.inputTokensUnavailable, parsed.cacheReadUnavailable = true, true
	}
	parsed.unavailable = parsed.unavailable || parsed.fundingAdjustmentFailed
	recoverHistoricalFixedRequestMode(log, other, snapshot, &parsed)
	parsed.billableImageCount, parsed.billableImageApplicable = frozenBillingImage(log, parsed, customerExportFacts{other: other, snapshot: snapshot})
	if parsed.billableImageApplicable {
		parsed.billingMode = BillingReconciliationModePerImage
	}
	if imageRefundMode != "" && log.Type == LogTypeConsume && log.Quota == 0 && parsed.taskID != "" && !parsed.unavailable {
		if parsed.imageRefundEvidenceConflict || (parsed.recordedOriginalQuota != nil && *parsed.recordedOriginalQuota != 0) {
			parsed.rejectImageStatementFullRefund()
		} else if parsed.recordedOriginalQuota != nil {
			parsed.applyImageStatementFullRefund(imageRefundMode, &imagePrecharge)
		}
	}
	parsed.cacheWriteUnavailable = parsed.cacheWriteUnavailable && parsed.billingMode != BillingReconciliationModePerCall
	return parsed
}

func billingReconciliationSnapshotRaw(snapshot map[string]json.RawMessage, other map[string]json.RawMessage, key string) json.RawMessage {
	if raw := snapshot[key]; len(raw) > 0 {
		return raw
	}
	return other[key]
}

func billingReconciliationFloat(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var value float64
	if err := common.Unmarshal(raw, &value); err == nil {
		return value, !math.IsNaN(value) && !math.IsInf(value, 0)
	}
	var text string
	if err := common.Unmarshal(raw, &text); err != nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	return value, err == nil && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func billingReconciliationBool(raw json.RawMessage) (bool, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return false, false
	}
	var value bool
	if err := common.Unmarshal(raw, &value); err != nil {
		return false, false
	}
	return value, true
}

func billingReconciliationRawMarker(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	return string(raw)
}

type ProviderBillingDiscountProjection struct {
	PeriodStart  int64                   `json:"period_start,omitempty"`
	Changes      ProviderDiscountChanges `json:"changes,omitempty"`
	Value        decimal.Decimal         `json:"value"`
	Version      int64                   `json:"version"`
	Source       string                  `json:"source"`
	SourcePeriod int64                   `json:"source_period,omitempty"`
}

func previousBillingPeriodStart(periodStart int64) int64 {
	if periodStart <= 0 {
		return 0
	}
	settlementLocation := time.FixedZone("Asia/Shanghai", 8*60*60)
	period := time.Unix(periodStart, 0).In(settlementLocation)
	return time.Date(period.Year(), period.Month()-1, 1, 0, 0, 0, 0, settlementLocation).Unix()
}

func createProviderBillingAudit(tx *gorm.DB, entityType string, entityKey string, action string, before any, after any, reason string, operatorId int) error {
	beforeJSON := []byte("null")
	var err error
	if before != nil {
		beforeJSON, err = common.Marshal(before)
		if err != nil {
			return err
		}
	}
	afterJSON, err := common.Marshal(after)
	if err != nil {
		return err
	}
	return tx.Create(&ProviderBillingAudit{
		EntityType: entityType,
		EntityHash: fmt.Sprintf("%x", common.Sha256Raw([]byte(entityKey))),
		EntityKey:  entityKey,
		Action:     action,
		Before:     string(beforeJSON),
		After:      string(afterJSON),
		Reason:     reason,
		OperatorId: operatorId,
	}).Error
}
