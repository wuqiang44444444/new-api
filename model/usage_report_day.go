package model

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const UsageReportTaskType = "usage_report_day"

const (
	usageReportMeterVersion = 14
	// Version 4 was the first to distinguish frozen billing tokens from telemetry.
	frozenBillingTokenMeterVersion = 4
	imageEvidenceUsageMeterVersion = 12
)

type usageReportDay struct {
	Start        int64  `gorm:"primaryKey;autoIncrement:false"`
	Generation   string `gorm:"size:32;not null"`
	AsOf         int64
	SourceRows   int64
	CheckedAt    int64 `json:"-"`
	UpperLogID   int64
	Incomplete   bool
	RankReady    bool
	MeterVersion int

	HistoricalSource           string `gorm:"size:24"`
	HistoricalMeterVersion     int
	HistoricalCoverageComplete bool
}

type usageReportDayRow struct {
	Generation    string `gorm:"size:32;primaryKey"`
	UserID        int    `gorm:"primaryKey;autoIncrement:false;index"`
	Payload       BillingStatementJSON
	Overview      BillingStatementJSON
	CreatedAt     int64 `gorm:"index"`
	RetiredAt     int64 `gorm:"index"`
	UnavailableAt int64
}

type usageReportCustomerLeaf struct {
	Token       int
	Model       string
	BillingMode string
	Metrics     usageReportMetrics
}

type usageReportUpstreamLeaf struct {
	Channel  int
	Model    string
	Mode     string
	Fallback bool
	URLKey   string
	URLName  string
	Name     string
	Metrics  usageReportMetrics
}

type PublishedUsagePendingRefund struct {
	TaskID      string `json:"task_id"`
	RequestedAt int64  `json:"requested_at"`
}

type usageReportDayData struct {
	PendingRefunds []PublishedUsagePendingRefund
	Customers      []usageReportCustomerLeaf
	Upstream       []usageReportUpstreamLeaf
	Discounts      map[int64]map[int]ProviderChannelBillingDiscount
}

type UsageReportDayReference struct {
	Start      int64  `json:"start"`
	Generation string `json:"generation"`
}

type PublishedUsageReport struct {
	refundOnlyGenerations []string
	UsageReportRebuildStatus
	References     []UsageReportDayReference     `json:"report_days"`
	IncompleteDays []string                      `json:"incomplete_days,omitempty"`
	PublishedDays  []string                      `json:"published_days"`
	PendingRefunds []PublishedUsagePendingRefund `json:"pending_refunds,omitempty"`
	AsOf           int64                         `json:"as_of"`
}

func BuildUsageReportDay(ctx context.Context, day string, taskID string, runnerID string, beforeBatch func(context.Context) error) error {
	return buildUsageReportDay(ctx, day, taskID, runnerID, beforeBatch, nil, nil)
}

func buildUsageReportDay(ctx context.Context, day, taskID, runnerID string, beforeBatch func(context.Context) error, retained *usageReportDay, comparison *dailyReportStage) error {
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	now := common.GetTimestamp()
	db := usageReportMainDB(ctx).WithContext(ctx)
	period, err := ResolveUsageAnalyticsPeriod(UsageAnalyticsPeriodDay, day, now)
	if err != nil {
		return err
	}
	if beforeBatch != nil {
		ctx = context.WithValue(ctx, usageReportBatchGateKey{}, beforeBatch)
	}
	upper, err := dailyReportLogUpperBound(ctx)
	if err != nil {
		return err
	}
	opts := usageViewOptions{WantCustomer: true, WantUpstream: true, LogUpper: &upper}
	var priorHead usageReportDay
	if retained == nil {
		if err := db.Select("generation", "meter_version", "historical_source", "upper_log_id", "source_rows", "as_of", "incomplete", "rank_ready", "historical_meter_version", "historical_coverage_complete").
			Where("start = ?", period.StartTimestamp).Limit(1).Find(&priorHead).Error; err != nil {
			return err
		}
		if priorHead.MeterVersion >= usageReportBeforeImageRefundGrouping && priorHead.MeterVersion < usageReportMeterVersion &&
			priorHead.HistoricalSource == "" && priorHead.UpperLogID > 0 {
			opts.upgradeFromLogID = priorHead.UpperLogID
		}
		if priorHead.HistoricalCoverageComplete && priorHead.UpperLogID > 0 {
			priorHead.MeterVersion = priorHead.HistoricalMeterVersion
			opts.upgradeFromLogID = priorHead.UpperLogID
		}
		if approval, ok := ctx.Value(dailyReportRepairApprovalKey{}).(dailyReportRepairApproval); ok &&
			approval.start == period.StartTimestamp && approval.RepairKind == DailyReportUsage {
			if priorHead.Generation != approval.ExpectedGeneration || priorHead.MeterVersion != usageReportMeterVersion ||
				priorHead.HistoricalSource != "" || priorHead.UpperLogID <= 0 {
				return errDailyReportSourceChanged
			}
			opts.upgradeFromLogID = priorHead.UpperLogID
		}
	}
	incomplete, err := dailyReportKnownLogCleanup(ctx, db, period.StartTimestamp)
	if err != nil {
		return err
	}
	if comparison != nil && incomplete && priorHead.UpperLogID > 0 {
		opts.upgradeFromLogID = priorHead.UpperLogID
	}
	dependencies, err := dailyReportDependencies(ctx, period.StartTimestamp, DailyReportUsage)
	if err != nil {
		return err
	}
	agg, err := runUsageAggregation(withDailyReportLogOrder(ctx), period, opts)
	if err != nil {
		return err
	}
	if retained != nil {
		if !agg.crossDayImageRefund || agg.scannedLogRows != 0 {
			return errRetainedUsageEvidenceInsufficient
		}
		if err := verifyRetainedUsageCoverage(ctx, db, retained.Generation, agg, 0); err != nil {
			return err
		}
		// The retained day had no in-day log input. The candidate preserves
		// its published usage and funds boundary through the linked tasks.
		incomplete = retained.Incomplete
	}

	if opts.upgradeFromLogID != 0 {
		if err := verifyUsageMeterUpgrade(ctx, db, priorHead, agg, comparison != nil || priorHead.HistoricalCoverageComplete); err != nil {
			if comparison != nil {
				return err
			}
			if errors.Is(err, errRetainedUsageEvidenceInsufficient) {
				return recordDailyReportCoverageIssue(ctx, dailyReportStage{
					Start: period.StartTimestamp, Kind: DailyReportUsage, SourceRows: agg.scannedLogRows,
				}, fmt.Errorf("%w: usage %s generation %s: %v", errDailyReportCoverageDecreased, day, priorHead.Generation, err))
			}
			return err
		}
	}

	data := make(map[int]*usageReportDayData)
	overview := make(map[int]*usageMetricsAcc)
	modelTotals := make(map[usageReportModelKey]*usageMetricsAcc)
	for key, acc := range agg.customer {
		if key.user <= 0 {
			continue
		}
		if data[key.user] == nil {
			data[key.user] = &usageReportDayData{}
			overview[key.user] = &usageMetricsAcc{}
		}
		data[key.user].Customers = append(data[key.user].Customers, usageReportCustomerLeaf{
			Token: key.token, Model: key.model, BillingMode: key.billingMode, Metrics: makeUsageReportMetrics(acc),
		})
		overview[key.user].merge(acc)
		mergeUsageReportModel(modelTotals, usageReportModelKey{key.model, key.billingMode}, acc)
	}
	for _, task := range agg.tasks {
		if task.UserID <= 0 || task.TaskID == "" || task.VideoRefundState != "pending" ||
			task.VideoRefundRequestedAt <= 0 || task.VideoRefundCompletedAt > 0 ||
			now-task.VideoRefundRequestedAt <= overdueBillingRefundSeconds {
			continue
		}
		if data[task.UserID] == nil {
			data[task.UserID] = &usageReportDayData{}
		}
		data[task.UserID].PendingRefunds = append(data[task.UserID].PendingRefunds, PublishedUsagePendingRefund{
			TaskID: task.TaskID, RequestedAt: task.VideoRefundRequestedAt,
		})
	}
	upstream := &usageReportDayData{Discounts: agg.bundle.byMonth}
	data[0] = upstream
	channelIDs := make([]int, 0, len(agg.upstream))
	seen := make(map[int]bool)
	for key := range agg.upstream {
		if !seen[key.channel] {
			seen[key.channel] = true
			channelIDs = append(channelIDs, key.channel)
		}
	}
	channels, err := fetchBillingURLChannelsById(db, channelIDs)
	if err != nil {
		return err
	}
	// A correction preserves the published channel mapping for that day.
	var prior struct {
		Generation       string
		DetailGeneration string
		Payload          BillingStatementJSON
	}
	err = db.Table("usage_report_days AS head").Select("head.generation, detail.generation AS detail_generation, detail.payload").
		Joins("LEFT JOIN usage_report_day_rows AS detail ON detail.generation = head.generation AND detail.user_id = 0").
		Where("head.start = ?", period.StartTimestamp).Limit(1).Scan(&prior).Error
	if err != nil {
		return err
	}
	var priorData usageReportDayData
	if (retained != nil && prior.Generation != retained.Generation) ||
		(retained == nil && prior.Generation != priorHead.Generation) {
		return errDailyReportSourceChanged
	}
	if prior.DetailGeneration != "" {
		raw, err := dailyReportPayload(ctx, db, prior.Generation, reportUsagePayload, 0, prior.Payload)
		if err != nil {
			return err
		}
		if err := common.UnmarshalJsonStr(raw, &priorData); err != nil {
			return err
		}
	}
	priorChannels := make(map[int]usageReportUpstreamLeaf)
	for _, leaf := range priorData.Upstream {
		priorChannels[leaf.Channel] = leaf
	}
	for key, acc := range agg.upstream {
		channel, found := channels[key.channel]
		urlKey, urlName := billingURLGroupIdentity(channel, found, key.channel)
		name := channel.Name
		if leaf, exists := priorChannels[key.channel]; exists {
			urlKey, urlName, name = leaf.URLKey, leaf.URLName, leaf.Name
		}
		upstream.Upstream = append(upstream.Upstream, usageReportUpstreamLeaf{
			Channel: key.channel, Model: key.model, Mode: key.mode, Fallback: key.fallback,
			URLKey: urlKey, URLName: urlName, Name: name, Metrics: makeUsageReportMetrics(acc),
		})
	}

	scope := DailyReportScope{Start: period.StartTimestamp, Kind: DailyReportUsage}
	checks := rechecksFor(ctx, scope.Start)
	eligible := checks != nil && restorationFor(ctx, scope) == nil && retained == nil && !incomplete && !priorHead.Incomplete && priorHead.HistoricalSource == ""
	target := prior.Generation
	current := priorHead.RankReady && priorHead.AsOf >= scope.Start+86400+dailyReportCloseDelay && priorHead.MeterVersion == usageReportMeterVersion && priorHead.SourceRows == agg.scannedLogRows
	if comparison != nil {
		eligible = priorHead.HistoricalSource == "" || priorHead.HistoricalMeterVersion == usageReportMeterVersion
		if comparison.Generation != "" {
			// Final verification on engines without tuple revisions.
			target = comparison.Generation
			eligible, current = true, true
		}
	}
	if comparison != nil || eligible && current && target != "" {
		coverage := dailyReportLogScanCoverage(ctx, agg.scannedLogRows, agg.logRevision)
		observed := dailyReportStage{Start: scope.Start, Kind: scope.Kind, Previous: prior.Generation, AsOf: now, UpperLogID: upper, SourceRows: coverage.Rows, SourceRevision: coverage.Revision, Dependencies: dependencies, UsageMeterVersion: usageReportMeterVersion, RankReady: true}
		if eligible && current && target != "" {
			same, err := sameUsageDay(ctx, db, target, data, overview)
			if err != nil {
				return err
			}
			if comparison != nil && same {
				same, err = sameUsageProjections(ctx, db, target, modelTotals, upstream.Upstream)
				if err != nil {
					return err
				}
			}
			if same {
				observed.Generation = target
			}
		}
		if comparison != nil {
			*comparison = observed
			return nil
		}
		if observed.Generation != "" {
			checks.retain(ctx, observed)
			return nil
		}
	}
	generation := common.GetUUID()
	if err := createDailyReportRows(ctx, db, 1, &usageReportDayRow{Generation: generation, UserID: -1}); err != nil {
		return err
	}
	if err := writeUsageReportModels(ctx, db, generation, modelTotals); err != nil {
		return err
	}
	if err := writeUsageReportRanks(ctx, db, generation, modelTotals, upstream.Upstream); err != nil {
		return err
	}
	ids := make([]int, 0, len(data))
	for id := range data {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	batchSize := dailyReportWriteBatchSize(ctx, 50)
	byteLimit := 2 * 1024 * 1024
	if lowPriorityDailyReport(ctx) {
		byteLimit = 128 * 1024
	}
	for start := 0; start < len(ids); start += batchSize {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		rows := make([]usageReportDayRow, 0, batchSize)
		bytes := 0
		for _, id := range ids[start:min(start+batchSize, len(ids))] {
			encoded, err := common.Marshal(data[id])
			if err != nil {
				return err
			}
			payload, err := writeDailyReportPayload(ctx, db, generation, reportUsagePayload, id, encoded)
			if err != nil {
				return err
			}
			row := usageReportDayRow{Generation: generation, UserID: id, Payload: payload}
			if acc := overview[id]; acc != nil {
				projected, err := common.Marshal(makeUsageReportMetrics(acc))
				if err != nil {
					return err
				}
				row.Overview = BillingStatementJSON(projected)
			}
			size := len(payload) + len(row.Overview)
			if len(rows) > 0 && bytes+size > byteLimit {
				if err := createDailyReportRows(ctx, db, len(rows), &rows); err != nil {
					return err
				}
				rows = rows[:0]
				bytes = 0
			}
			rows = append(rows, row)
			bytes += size
		}
		if err := createDailyReportRows(ctx, db, len(rows), &rows); err != nil {
			return err
		}
	}
	if err := usageReportBeforeBatch(ctx); err != nil {
		return err
	}
	coverage := dailyReportLogScanCoverage(ctx, agg.scannedLogRows, agg.logRevision)
	stage := dailyReportStage{OriginalReplayVersion: CustomerOriginalReplayVersion, UsageMeterVersion: usageReportMeterVersion, Start: period.StartTimestamp, Kind: DailyReportUsage, Generation: generation,
		Previous: prior.Generation, AsOf: now, UpperLogID: upper, SourceRows: coverage.Rows, SourceRevision: coverage.Revision, Dependencies: dependencies, Incomplete: incomplete, RankReady: true}
	if retained != nil && retained.HistoricalSource == dailyReportSourceSummary {
		stage.HistoricalSource, stage.HistoricalMeterVersion = dailyReportSourceSummary, usageReportMeterVersion
	}
	if prior.Generation == "" && incomplete && coverage.Rows == 0 && len(agg.customer) == 0 && len(agg.upstream) == 0 {
		stage.HistoricalSource = dailyReportSourceMissing
	}
	return saveDailyReportStage(ctx, db, stage, taskID, runnerID)
}

type usageReportBatchGateKey struct{}
type usageReportReferencesKey struct{}

func WithUsageReportReferences(ctx context.Context, refs []UsageReportDayReference) context.Context {
	return context.WithValue(ctx, usageReportReferencesKey{}, refs)
}

func reportDayHeads(ctx context.Context, period UsageAnalyticsPeriod, refs []UsageReportDayReference) ([]usageReportDay, error) {
	var heads []usageReportDay
	if len(refs) == 0 {
		err := DB.WithContext(ctx).Where("start >= ? AND start < ?", period.StartTimestamp, period.EndTimestamp).Find(&heads).Error
		return heads, err
	}
	if len(refs) > len(period.Days) {
		return nil, errors.New("invalid usage report versions")
	}
	days := make(map[int64]bool)
	gens := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.Start < period.StartTimestamp || ref.Start >= period.EndTimestamp || len(ref.Generation) != 32 || days[ref.Start] {
			return nil, errors.New("invalid usage report versions")
		}
		days[ref.Start] = true
		gens = append(gens, ref.Generation)
	}
	var rows []usageReportDayRow
	if err := DB.WithContext(ctx).Where("generation IN ? AND user_id = -1 AND payload <> ? AND COALESCE(unavailable_at, 0) = 0", gens, "").Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) != len(refs) {
		return nil, errors.New("usage report version is unavailable")
	}
	versions := make(map[int64]string, len(refs))
	for _, ref := range refs {
		versions[ref.Start] = ref.Generation
	}
	for _, row := range rows {
		var head usageReportDay
		if err := common.UnmarshalJsonStr(string(row.Payload), &head); err != nil {
			return nil, err
		}
		if versions[head.Start] != row.Generation || head.Generation != row.Generation {
			return nil, errors.New("invalid usage report version for the selected date")
		}
		heads = append(heads, head)
	}
	return heads, nil
}

func FreezeUsageReportReferences(ctx context.Context, period UsageAnalyticsPeriod, requested []UsageReportDayReference) ([]UsageReportDayReference, error) {
	_, meta, err := selectUsageReportDays(ctx, period, requested)
	if err != nil {
		return nil, err
	}
	if len(meta.References) == 0 {
		return nil, errors.New("usage report has not been published")
	}
	return meta.References, nil
}

func usageReportBeforeBatch(ctx context.Context) error {
	if noPark, _ := ctx.Value(dailyReportNoParkKey{}).(bool); noPark {
		if gate, ok := ctx.Value(dailyReportValidationGateKey{}).(func(context.Context) error); ok && gate != nil {
			return gate(ctx)
		}
	}
	if gate, ok := ctx.Value(usageReportBatchGateKey{}).(func(context.Context) error); ok && gate != nil {
		return gate(ctx)
	}
	return ctx.Err()
}

func loadPublishedUsageReport(ctx context.Context, period UsageAnalyticsPeriod, userID int, upstream, overview bool) (*usageAggregation, PublishedUsageReport, error) {
	agg := newUsageAggregation(period, usageViewOptions{UserID: userID, WantCustomer: !upstream && !overview, WantUpstream: upstream, WantOverview: overview})
	agg.bundle = &usageDiscountBundle{byMonth: make(map[int64]map[int]ProviderChannelBillingDiscount)}
	refs, _ := ctx.Value(usageReportReferencesKey{}).([]UsageReportDayReference)
	heads, result, err := selectUsageReportDays(ctx, period, refs)
	if err != nil {
		return nil, result, err
	}
	if agg.opts.WantCustomer && userID > 0 && len(result.refundOnlyGenerations) > 0 {
		result.PendingRefunds, err = historicalPendingRefunds(ctx, userID, result.refundOnlyGenerations)
		if err != nil {
			return nil, result, err
		}
	}
	for _, head := range heads {
		index := usageDayIndex(period, head.Start)
		query := DB.WithContext(ctx).Model(&usageReportDayRow{}).Where("generation = ?", head.Generation)
		if overview {
			query = query.Where("user_id > 0")
			if head.HistoricalSource == "" {
				query = query.Select("user_id, overview")
			}
		} else {
			query = query.Where("user_id = ?", userID)
		}
		var rows []usageReportDayRow
		if err := query.Find(&rows).Error; err != nil {
			return nil, result, err
		}
		for _, row := range rows {
			if overview && len(row.Overview) != 0 {
				var metrics usageReportMetrics
				if err := common.UnmarshalJsonStr(string(row.Overview), &metrics); err != nil {
					return nil, result, err
				}
				agg.overview[usageOverviewKey{user: row.UserID, day: index}] = metrics.publishedAccumulator(head)
				continue
			}
			if overview && head.HistoricalSource == "" {
				continue
			}
			var data usageReportDayData
			raw, err := dailyReportPayload(ctx, DB, row.Generation, reportUsagePayload, row.UserID, row.Payload)
			if err != nil {
				return nil, result, err
			}
			if raw != "" || head.HistoricalSource == "" {
				if err := common.UnmarshalJsonStr(raw, &data); err != nil {
					return nil, result, err
				}
			}
			if overview {
				if len(data.Customers) != 0 {
					totals := new(usageMetricsAcc)
					for _, leaf := range data.Customers {
						totals.merge(leaf.Metrics.publishedAccumulator(head))
					}
					agg.overview[usageOverviewKey{user: row.UserID, day: index}] = totals
				}
				continue
			}
			if agg.opts.WantCustomer {
				result.PendingRefunds = append(result.PendingRefunds, data.PendingRefunds...)
				if head.HistoricalSource != "" && len(data.Customers) == 0 && len(row.Overview) != 0 {
					var metrics usageReportMetrics
					if err := common.UnmarshalJsonStr(string(row.Overview), &metrics); err != nil {
						return nil, result, err
					}
					agg.overview[usageOverviewKey{user: row.UserID, day: index}] = metrics.publishedAccumulator(head)
				}
			}
			for _, leaf := range data.Customers {
				if agg.opts.WantCustomer {
					mode := leaf.BillingMode
					if mode == "" {
						mode = BillingReconciliationModeUnknown
					}
					key := usageCustomerKey{day: index, token: leaf.Token, model: leaf.Model, billingMode: mode}
					agg.mergeCustomer(row.UserID, key, leaf.Metrics.publishedAccumulator(head), false)
				}
			}
			for _, leaf := range data.Upstream {
				if upstream {
					key := usageUpstreamKey{day: index, channel: leaf.Channel, model: leaf.Model, mode: leaf.Mode, fallback: leaf.Fallback, urlKey: leaf.URLKey, urlName: leaf.URLName, name: leaf.Name}
					acc := leaf.Metrics.publishedAccumulator(head)
					meterVersion := head.MeterVersion
					if head.HistoricalSource != "" {
						meterVersion = head.HistoricalMeterVersion
					}
					if meterVersion < frozenBillingTokenMeterVersion {
						acc.m.InputTokens, acc.m.OutputTokens = 0, 0
						acc.m.CacheReadTokens, acc.m.CacheWriteTokens, acc.m.CacheWrites = 0, 0, nil
						acc.m.TokenDetails = nil
						if acc.m.BillingTokensApplicable || leaf.Mode == BillingReconciliationModeToken {
							acc.m.BillingTokensApplicable = true
							acc.m.RowsMissingTokens = acc.m.TotalCalls
						} else {
							acc.m.RowsMissingTokens = 0
						}
					}
					agg.upstream[key] = acc
				}
			}
			for month, coefficients := range data.Discounts {
				agg.bundle.byMonth[month] = coefficients
			}
		}
	}
	if agg.opts.WantCustomer && userID > 0 {
		result.PendingRefunds, err = reconcileHistoricalUsageRefunds(ctx, period, userID, heads, result)
		if err != nil {
			return nil, result, err
		}
	}
	return agg, result, nil
}

func GetPublishedUsageCustomer(ctx context.Context, period UsageAnalyticsPeriod, userID int, modelName string) (UsageCustomerView, PublishedUsageReport, error) {
	return getPublishedUsageCustomer(ctx, period, userID, modelName, false, false)
}

func GetPublishedUsageCustomerByBillingMode(ctx context.Context, period UsageAnalyticsPeriod, userID int, modelName string) (UsageCustomerView, PublishedUsageReport, error) {
	return getPublishedUsageCustomer(ctx, period, userID, modelName, false, true)
}

func GetPublishedAdminUsageCustomer(ctx context.Context, period UsageAnalyticsPeriod, userID int) (UsageCustomerView, PublishedUsageReport, error) {
	return getPublishedUsageCustomer(ctx, period, userID, "", true, false)
}

func getPublishedUsageCustomer(ctx context.Context, period UsageAnalyticsPeriod, userID int, modelName string, includeModelRanks, splitBillingMode bool) (UsageCustomerView, PublishedUsageReport, error) {
	view := UsageCustomerView{Keys: []UsageCustomerKeyGroup{}}
	agg, meta, err := loadPublishedUsageReport(ctx, period, userID, false, false)
	if err == nil {
		if modelName != "" {
			clear(agg.overview) // Historic overview has no model attribution.
			for key := range agg.customer {
				if key.model != modelName {
					delete(agg.customer, key)
				}
			}
		}
		agg.opts.SplitCustomerBillingMode = splitBillingMode
		finalizeUsageCustomerView(&view, agg)
		if includeModelRanks {
			modelTotals := make(map[usageReportModelKey]*usageMetricsAcc)
			for key, acc := range agg.customer {
				mergeUsageReportModel(modelTotals, usageReportModelKey{key.model, key.billingMode}, acc)
			}
			view.ModelRanks = make([]UsageReportRankItem, 0, len(modelTotals))
			for key, acc := range modelTotals {
				metrics := acc.finalize()
				item := usageReportCustomerRankItem(key, metrics)
				switch key.mode {
				case BillingReconciliationModeToken:
					item.TokenUsage = &UsageReportRankTokenUsage{
						InputTokens: metrics.InputTokens, OutputTokens: metrics.OutputTokens,
						CacheReadTokens: metrics.CacheReadTokens, CacheWriteTokens: metrics.CacheWriteTokens,
						TokenDetails:          metrics.TokenDetails,
						ImageInputMissingRows: metrics.ImageInputMissingRows, ImageOutputMissingRows: metrics.ImageOutputMissingRows,
						HistoricalImageCoverageUnknown: metrics.HistoricalImageCoverageUnknown,
					}
				case BillingReconciliationModeUnknown:
					item.MissingTokens = metrics.RowsMissingTokens
				}
				view.ModelRanks = append(view.ModelRanks, item)
			}
		}
	}
	return view, meta, err
}

func GetPublishedUsageOverview(ctx context.Context, period UsageAnalyticsPeriod, search string) (UsageCustomersOverview, PublishedUsageReport, error) {
	view := UsageCustomersOverview{Customers: []UsageCustomerOverviewRow{}}
	agg, meta, err := loadPublishedUsageReport(ctx, period, 0, false, true)
	if err == nil {
		err = finalizeUsageCustomersOverview(ctx, &view, agg, search)
	}
	return view, meta, err
}

func GetPublishedUsageUpstream(ctx context.Context, period UsageAnalyticsPeriod, scope UsageUpstreamScope) (UsageUpstreamView, PublishedUsageReport, error) {
	view := UsageUpstreamView{UrlGroups: []UsageUpstreamUrlGroup{}}
	agg, meta, err := loadPublishedUsageReport(ctx, period, 0, true, false)
	if err == nil {
		err = finalizeUsageUpstreamView(ctx, &view, agg, scope)
	}
	return view, meta, err
}

// Recheck after acquiring the same marker lock used by mail and export admission.
func unreferencedUsageMarkers(db *gorm.DB) *gorm.DB {
	exports := activeDailyReportExports(db).Select("1").Where("ref.generation = usage_report_day_rows.generation")
	mail := db.Table("resource_alert_deliveries AS delivery").Select("1").
		Joins("JOIN resource_alert_episodes AS episode ON episode.id = delivery.episode_id").
		Where("episode.usage_report_generation = usage_report_day_rows.generation AND delivery.status IN ?",
			[]string{MailDeliveryPending, MailDeliveryRetryWait, MailDeliverySending})
	return db.Model(&usageReportDayRow{}).Where("user_id = -1").
		Where("NOT EXISTS (SELECT 1 FROM usage_report_days head WHERE head.generation = usage_report_day_rows.generation)").
		Where("NOT EXISTS (SELECT 1 FROM daily_report_stages stage WHERE stage.generation = usage_report_day_rows.generation)").
		Where("NOT EXISTS (?) AND NOT EXISTS (?)", exports, mail)
}

// PruneUsageReportRows closes retired versions to new readers before physical removal.
func PruneUsageReportRows(ctx context.Context, now int64) (bool, error) {
	if BillingStatementsPaused() {
		return false, ErrBillingStatementMaintenanceActive
	}
	db := usageReportMainDB(ctx).WithContext(ctx)
	var marker usageReportDayRow
	err := unreferencedUsageMarkers(db).
		Where("retired_at > 0 OR (payload = ? AND created_at < ?)", "", now-dailyReportAbandonedGraceSeconds).
		Where("COALESCE(unavailable_at, 0) <= ?", now-60).
		Order("created_at").Take(&marker).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(marker.Payload) > 0 && marker.UnavailableAt == 0 {
		if err := beforeDailyReportWrite(ctx, 1); err != nil {
			return false, err
		}
		return false, db.Transaction(func(tx *gorm.DB) error {
			if err := lockForUpdate(tx).Where("generation = ? AND user_id = -1", marker.Generation).Take(&marker).Error; err != nil {
				return err
			}
			if marker.UnavailableAt != 0 {
				return nil
			}
			var eligible int64
			if err := unreferencedUsageMarkers(tx).Where("generation = ?", marker.Generation).Count(&eligible).Error; err != nil {
				return err
			}
			if eligible == 0 {
				return nil
			}
			if err := beforeDailyReportCleanupWrite(ctx, tx); err != nil {
				return err
			}
			return tx.Model(&marker).Update("unavailable_at", now).Error
		})
	}
	var userIDs []int
	if err := db.Model(&usageReportDayRow{}).Where("generation = ? AND user_id <> -1", marker.Generation).
		Limit(dailyReportWriteBatchSize(ctx, 200)).Pluck("user_id", &userIDs).Error; err != nil {
		return false, err
	}
	if len(userIDs) == 0 {
		userIDs = []int{-1}
	}
	if len(userIDs) == 1 && userIDs[0] == -1 {
		var rankIDs []int64
		if err := db.Model(&usageReportRank{}).Where("generation = ?", marker.Generation).Limit(dailyReportWriteBatchSize(ctx, 500)).Pluck("id", &rankIDs).Error; err != nil {
			return false, err
		}
		if len(rankIDs) > 0 {
			if err := beforeDailyReportWrite(ctx, len(rankIDs)); err != nil {
				return false, err
			}
			return true, db.Where("id IN ?", rankIDs).Delete(&usageReportRank{}).Error
		}
		if pruned, err := pruneDailyReportPayload(ctx, db, marker.Generation); err != nil || pruned {
			return pruned, err
		}
		if err := beforeDailyReportWrite(ctx, 2); err != nil {
			return false, err
		}
		return true, db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("generation = ?", marker.Generation).Delete(&dailyReportExportReference{}).Error; err != nil {
				return err
			}
			return tx.Delete(&marker).Error
		})
	}
	if err := beforeDailyReportWrite(ctx, len(userIDs)); err != nil {
		return false, err
	}
	return true, db.Where("generation = ? AND user_id IN ?", marker.Generation, userIDs).Delete(&usageReportDayRow{}).Error
}
