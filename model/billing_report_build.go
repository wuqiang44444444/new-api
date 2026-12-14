package model

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type BillingReportExplain func(*Log, *CustomerExportRow)

var errDailyReportArchived = fmt.Errorf("daily report month archived: %w", errArchiveIntegrity)

func checkDailyReportArchive(db *gorm.DB, start int64) error {
	// Do not publish a replacement computed only from unsealed late events.
	if db.Dialector.Name() == "postgres" && start < time.Unix(naturalMonthStartAt(time.Now().Unix()), 0).In(UsageAnalyticsZone()).AddDate(0, -3, 0).Unix() {
		var installed bool
		if err := db.Raw("SELECT to_regclass('public.month_archive_routes') IS NOT NULL").Scan(&installed).Error; err != nil {
			return err
		}
		if installed {
			var cold bool
			if err := db.Raw("SELECT EXISTS(SELECT FROM month_archive_routes WHERE month=? AND state IN ('detached','released'))", naturalMonthStartAt(start)).Scan(&cold).Error; err != nil {
				return err
			}
			if cold {
				return errDailyReportArchived
			}
		}
	}
	return nil
}

func BuildBillingReportDay(ctx context.Context, start int64, taskID, runnerID string, gate func(context.Context) error, explain BillingReportExplain) error {
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	if check := restorationFor(ctx, DailyReportScope{Start: start, Kind: DailyReportBilling}); check != nil {
		if check.observed.Generation != "" {
			return nil
		}
		return projectBillingReportDay(ctx, start, taskID, runnerID, gate, explain, nil)
	}
	if same, err := recheckBillingDay(ctx, start, gate, explain); err != nil || same {
		return err
	}
	return projectBillingReportDay(ctx, start, taskID, runnerID, gate, explain, nil)
}

// A comparison consumes the very same projected lines as the publisher. It
// never allocates a stage or writes a generation, checkpoint or summary.
func projectBillingReportDay(ctx context.Context, start int64, taskID, runnerID string, gate func(context.Context) error, explain BillingReportExplain, comparison *billingDayComparison) error {
	db := usageReportMainDB(ctx).WithContext(ctx)
	buildTime := time.Now()
	now := buildTime.Unix()
	end := start + billingReportDaySeconds - 1
	day := time.Unix(start, 0).In(UsageAnalyticsZone())
	if day.Hour() != 0 || day.Minute() != 0 || day.Second() != 0 || start > now {
		return errors.New("invalid billing report date")
	}
	if err := checkDailyReportArchive(db, start); err != nil {
		return err
	}
	if gate == nil {
		gate = usageReportBeforeBatch
	} else {
		ctx = context.WithValue(ctx, usageReportBatchGateKey{}, gate)
	}
	upper, err := dailyReportLogUpperBound(ctx)
	if err != nil {
		return err
	}
	generation := billingReportGeneration{OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion, ID: common.GetUUID(), Start: start, AsOf: now, UpperLogID: upper}
	generation.Incomplete, err = dailyReportKnownLogCleanup(ctx, db, start)
	if err != nil {
		return err
	}
	dependencies, err := dailyReportDependencies(ctx, start, DailyReportBilling)
	if err != nil {
		return err
	}
	month := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, day.Location()).Unix()
	discounts, err := loadProviderChannelBillingDiscounts(ctx, month, nil)
	if err != nil {
		return err
	}
	upstreamNames, err := providerBillingChannelNames(ctx)
	if err != nil {
		return err
	}
	upstream := newUpstreamBillingAccumulator(start, end, discounts, 50000)
	upstream.coverage.preferLowestSourceID = true
	customers := make(map[int]*billingReportCustomerBuild)
	projections := make(map[int]*billingReportUpstreamProjection)
	bases := make(map[providerBillingSummaryKey]map[string]int64)
	upstream.observeBasis = func(key providerBillingSummaryKey, basis decimal.Decimal) {
		if bases[key] == nil {
			bases[key] = make(map[string]int64)
		}
		bases[key][basis.String()]++
	}
	var prior billingReportHead
	err = db.Where("start = ?", start).Take(&prior).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	attemptStarted := time.Now()
	detailStarted := attemptStarted
	var prefixRows int64
	var checkpoint *billingReportCheckpoint
	if comparison != nil {
		if err := comparison.baseline(ctx, db, prior, generation); err != nil {
			return err
		}
		if comparison.target != nil {
			comparison.Previous, comparison.previousRows = comparison.target.Generation, comparison.target.SourceRows
		}
	} else if lowPriorityDailyReport(ctx) {
		checkpoint, err = beginBillingReportCheckpoint(ctx, db, &generation, prior.Generation, dependencies, taskID, runnerID, buildTime)
		if err != nil {
			return err
		}
		prefixRows = checkpoint.stage.BillingBuildRows
		now, upper = generation.AsOf, generation.UpperLogID
		buildTime = time.Unix(0, checkpoint.stage.CopyingStartedAt)
		ctx = context.WithValue(ctx, dailyReportCandidateLeaseKey{}, checkpoint)
	} else if err := createDailyReportRows(ctx, db, 1, &generation); err != nil {
		return err
	}
	var previousRows []billingReportUpstreamDay
	if prior.Generation != "" {
		if err := db.Where("generation = ?", prior.Generation).Find(&previousRows).Error; err != nil {
			return err
		}
	}
	for _, row := range previousRows {
		var p billingReportUpstreamProjection
		raw, err := dailyReportPayload(ctx, db, row.Generation, reportBillingUpstreamPayload, row.ChannelID, row.Payload)
		if err != nil {
			return err
		}
		if err := common.UnmarshalJsonStr(raw, &p); err != nil {
			return err
		}
		// Keep each published day's URL membership during late-fact rebuilds.
		p.Leaves, p.Tasks = nil, nil
		projections[row.ChannelID] = &p
	}

	// The upstream evidence buffer drains the entire batch in order.
	// Reuse its companion rows instead of boxing a wide line per log.
	pending := make(map[int64]int)
	var buffered []billingReportLine
	var writes []billingReportLine
	var issueRows int64
	if checkpoint != nil && checkpoint.stage.IssueRows != nil {
		issueRows = *checkpoint.stage.IssueRows
	}
	writeBytes := 0
	const detailBatchBytes = 128 * 1024
	writeBatchSize := dailyReportWriteBatchSize(ctx, 100)
	if comparison != nil {
		// Keep comparison reads independent of the 25-row write budget.
		// Only isolated tests override the measured foreground-safe size.
		writeBatchSize = 128
		if limit, _ := ctx.Value(comparisonLimitKey{}).(int); limit > 0 && limit <= 256 {
			writeBatchSize = limit
		}
	}
	flushWrites := func() error {
		if len(writes) == 0 {
			return nil
		}
		if comparison != nil {
			err := comparison.compare(ctx, db, writes)
			clear(writes)
			writes = writes[:0]
			writeBytes = 0
			return err
		}
		if err := beforeDailyReportWrite(ctx, len(writes)); err != nil {
			return err
		}
		writeCtx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
		err := attachPreviousBillingOriginals(db.WithContext(writeCtx), prior.Generation, writes)
		cancel()
		if err != nil {
			return err
		}
		if checkpoint != nil {
			// The preceding read and this candidate commit are separate SQL
			// operations. A pressure change during the read can still stop the write.
			if err := usageReportBeforeBatch(ctx); err != nil {
				return err
			}
		}
		for i := range writes {
			writes[i].MonthStart = month
			if writes[i].hasDiagnosticIssue() {
				issueRows++
			}
		}
		if checkpoint != nil {
			err = executeDailyReportBatch(ctx, func(ctx context.Context) error {
				return checkpoint.commit(ctx, db, writes, issueRows, hex.EncodeToString(checkpoint.digest.Sum(nil)))
			})
		} else {
			writeCtx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
			err = db.WithContext(writeCtx).Create(&writes).Error
			cancel()
		}
		writes = writes[:0]
		writeBytes = 0
		return err
	}
	upstream.coverage.onRow = func(detail UpstreamBillingDetailItem, key providerBillingSummaryKey) error {
		index, found := pending[detail.RowId]
		if !found {
			return errors.New("billing report detail has no matching source")
		}
		delete(pending, detail.RowId)
		line := buffered[index]
		buffered[index] = billingReportLine{}
		if len(pending) == 0 {
			buffered = buffered[:0]
		}
		detail.ChannelName = projections[key.channelId].ChannelName
		line.OriginalExact = detail.OriginalExactQuota
		line.EvidenceTags = billingReportEvidenceTags(detail)
		rootTask := detail.UpstreamTaskId
		detail.UpstreamTaskId = ""
		raw, err := common.Marshal(billingReportUpstreamLine{detail, true})
		if err != nil {
			return err
		}
		line.Upstream = BillingStatementJSON(raw)
		if checkpoint != nil {
			size := len(line.Customer) + len(line.Upstream) + len(line.URLKey) + len(line.TokenName) + len(line.GroupName) + len(line.Username) +
				len(line.CustomerModel) + len(line.ProviderModel) + len(line.RequestID) + len(line.CustomerRequestID) + len(line.UpstreamRequestID) + 2*len(rootTask) + 256
			if len(writes) > 0 && writeBytes+size > detailBatchBytes {
				if err := flushWrites(); err != nil {
					return err
				}
			}
			reused, err := checkpoint.observe(ctx, db, line, rootTask)
			if err == nil && reused && checkpoint.processed == prefixRows {
				logDailyReportPhase(ctx, start, "prefix_recheck", attemptStarted, prefixRows)
				detailStarted = time.Now()
			}
			if err != nil || reused {
				return err
			}
			writeBytes += size
		}
		if comparison != nil {
			// The comparison is in memory only, before randomized encryption.
			line.RootTaskRef = rootTask
			// Bound variable-width candidate data independently of checkpoint
			// writes. A single oversized event must still be compared in full.
			const comparisonBytes = 1 << 20
			size := len(line.Customer) + len(line.Upstream) + len(line.Username) + len(line.TokenName) + len(line.GroupName) + len(line.URLKey) + len(line.RootTaskRef) + len(line.EvidenceTags) + len(line.OriginalExact) + len(line.RequestID) + len(line.CustomerRequestID) + len(line.UpstreamRequestID) + len(line.CustomerModel) + len(line.ProviderModel) + len(line.BillingMode) + len(line.FundGroup) + len(line.ReplayIssue) + len(line.PriceIssue) + 256
			if len(writes) > 0 && writeBytes+size > comparisonBytes {
				if err := flushWrites(); err != nil {
					return err
				}
			}
			writeBytes += size
		} else if rootTask != "" {
			line.RootTaskRef, err = common.EncryptShortLivedSecretForScope("billing-report-upstream-task", rootTask)
			if err != nil {
				return err
			}
		}
		writes = append(writes, line)
		if len(writes) >= writeBatchSize {
			return flushWrites()
		}
		return nil
	}

	priceDrafts := make(map[string]string)
	var sourceRevision int64
	policy := BillingStatementReadPolicy{UpperLogID: &upper, ReadOnlySource: true, BeforeBatch: gate, BatchTimeout: dailyReportBatchTimeout(ctx),
		ObserveLogRevision: func(revision int64) { sourceRevision += revision }}
	if comparison != nil && comparison.recheck == nil {
		// Independent evidence never publishes coverage or price summaries.
		policy.ObserveLogRevision = nil
		upstream.observeBasis = nil
	}
	err = scanUpstreamBillingFacts(withDailyReportLogOrder(ctx), UpstreamBillingDetailFilter{Start: start, End: end}, policy, func(log Log, fact billingReconciliationLog, parsed parsedBillingReconciliationLog) error {
		p := projections[log.ChannelId]
		if p == nil {
			channelCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			channels, err := fetchBillingURLChannelsById(db.WithContext(channelCtx), []int{log.ChannelId})
			stop()
			if err != nil {
				return err
			}
			channel, found := channels[log.ChannelId]
			key, _ := billingURLGroupIdentity(channel, found, log.ChannelId)
			p = &billingReportUpstreamProjection{ChannelID: log.ChannelId, ChannelName: channel.Name, Found: found, URLKey: key}
			projections[log.ChannelId] = p
		}
		if p.BuiltAt != buildTime.UnixNano() {
			p.BuiltAt = buildTime.UnixNano()
			p.UpstreamName = upstreamNames[log.ChannelId]
			if discount, known := providerChannelBillingDiscountFor(discounts, month, log.ChannelId); known {
				p.Discount = &discount
			} else {
				p.Discount = nil
			}
		}
		line := billingReportLine{Generation: generation.ID, SourceID: int64(log.Id), UserID: log.UserId, ChannelID: log.ChannelId,
			TokenID: log.TokenId, LogType: log.Type, CreatedAt: log.CreatedAt, RequestID: log.RequestId, UpstreamRequestID: log.UpstreamRequestId,
			CustomerModel: parsed.customerModel, ProviderModel: strings.TrimSpace(parsed.providerModel), BillingMode: parsed.billingMode,
			TokenName: log.TokenName, GroupName: log.Group, URLKey: p.URLKey, Username: log.Username}
		line.PriceIssue = historicalImagePriceIssue(log, parsed, priceDrafts)
		line.ReplayIssue = parsed.originalReplayReason
		if line.ProviderModel == "" {
			line.ProviderModel, line.ModelFallback = fact.ModelName, true
		}
		if log.UserId > 0 && !parsed.isChannelTest {
			c := customers[log.UserId]
			if c == nil {
				c = newBillingReportCustomerBuild()
				customers[log.UserId] = c
			}
			line.FundGroup = billingStatementFundIdentity(log, parsed)
			export := buildCustomerExportRow(customerBillingLogScanRow(&log), fact, parsed)
			if export.RequestId != log.RequestId {
				line.CustomerRequestID = export.RequestId
			}
			if explain != nil {
				explain(&log, &export)
			}
			parsed.unitPrices = export.summaryUnitPrices()
			if err := c.observe(fact, parsed, int64(log.Id)); err != nil {
				return err
			}
			record := billingReportCustomerLine{Export: export, UseTime: log.UseTime, IsStream: log.IsStream, RecordedInput: parsed.recordedInputTokens}
			raw, err := common.Marshal(record)
			if err != nil {
				return err
			}
			line.Customer = BillingStatementJSON(raw)
			line.CustomerCharge = max(export.Quota, 0)
			if line.LogType == LogTypeRefund {
				line.CustomerCharge = -line.CustomerCharge
			}
			line.BillableRequests, line.InputTokens, line.OutputTokens = export.RequestCount, export.InputTokens, export.OutputTokens
		}
		if _, duplicate := pending[line.SourceID]; duplicate {
			return errors.New("duplicate billing source")
		}
		pending[line.SourceID] = len(buffered)
		buffered = append(buffered, line)
		generation.Rows++
		return upstream.observe(ctx, log, fact, parsed)
	})
	if err != nil {
		return err
	}
	if err := upstream.coverage.flush(ctx, upstream.items); err != nil {
		return err
	}
	if len(pending) != 0 {
		return errors.New("billing report source has no matching detail")
	}
	if err := flushWrites(); err != nil {
		return err
	}
	if comparison != nil {
		if err := comparison.finish(ctx, generation.Rows); err != nil || comparison.recheck == nil {
			return err
		}
	}
	logDailyReportPhase(ctx, start, "detail_build", detailStarted, generation.Rows-prefixRows)
	coverage := dailyReportLogScanCoverage(ctx, generation.Rows, sourceRevision)
	if checkpoint != nil {
		if err := checkpoint.prepareSummaries(ctx, db, coverage); err != nil {
			return err
		}
	}
	cancellations := upstream.coverage.cancellations.leaves()
	for key, item := range upstream.items {
		p := projections[key.channelId]
		p.Leaves = append(p.Leaves, billingReportUpstreamLeaf{RecordedOriginalBasis: true, Model: key.model, Mode: key.mode, Fallback: key.fallback, Usage: item.Usage, Quality: item.DataQuality,
			Reasons: item.EstimateReasons, Models: item.customerModels, Original: item.originalQuota, Reference: item.referenceQuota, Known: item.originalQuotaKnown,
			Complete: item.originalComplete, TestRows: item.testMoneyRows, MoneyRows: item.moneyRows, SettlementRows: item.settlementRows, Basis: bases[key],
			UnitPrices: &item.unitPrices, Cancellations: cancellations[key]})
	}
	for key, bucket := range upstream.taskCache.buckets {
		p := projections[key.item.channelId]
		p.Tasks = append(p.Tasks, billingReportUpstreamTask{Model: key.item.model, Mode: key.item.mode, Fallback: key.item.fallback, UserID: key.userID, TaskID: key.taskID, Read: bucket.read, Write: bucket.write})
	}
	for key, recovery := range upstream.coverage.recovered {
		p := projections[key.item.channelId]
		p.Tasks = append(p.Tasks, billingReportUpstreamTask{Model: key.item.model, Mode: key.item.mode, Fallback: key.item.fallback, UserID: key.task.userID, TaskID: key.task.taskID, Recovered: &recovery})
	}
	if comparison != nil {
		if comparison.target != nil && comparison.Previous != prior.Generation {
			previousRows = nil
			if err := db.Where("generation=?", comparison.Previous).Find(&previousRows).Error; err != nil {
				return err
			}
		}
		same, err := comparison.sameSummaries(ctx, db, customers, projections, previousRows)
		if err != nil {
			return err
		}
		*comparison.recheck = dailyReportStage{Start: start, Kind: DailyReportBilling, Previous: prior.Generation, AsOf: now, UpperLogID: upper, SourceRows: coverage.Rows, SourceRevision: coverage.Revision, Dependencies: dependencies, OriginalReplayVersion: generation.OriginalReplayVersion, DetailProjectionVersion: generation.DetailProjectionVersion}
		if same {
			comparison.recheck.Generation = comparison.Previous
		}
		return nil
	}
	for id, p := range projections {
		if len(p.Leaves) == 0 {
			continue
		}
		if checkpoint != nil {
			reused, err := checkpoint.reuseSummary(ctx, db, &billingReportUpstreamDay{}, "channel_id", reportBillingUpstreamPayload, id)
			if err != nil {
				return err
			}
			if reused {
				continue
			}
		}
		raw, err := common.Marshal(p)
		if err != nil {
			return err
		}
		payload, err := writeDailyReportPayload(ctx, db, generation.ID, reportBillingUpstreamPayload, id, raw)
		if err != nil {
			return err
		}
		if err := writeBillingReportProjection(ctx, db, len(payload), &billingReportUpstreamDay{Generation: generation.ID, ChannelID: id, Payload: payload}); err != nil {
			return err
		}
	}
	for id, customer := range customers {
		if checkpoint != nil {
			reused, err := checkpoint.reuseSummary(ctx, db, &billingReportCustomerDay{}, "user_id", reportBillingCustomerPayload, id)
			if err != nil {
				return err
			}
			if reused {
				continue
			}
		}
		if err := writeBillingReportCustomerDay(ctx, db, generation.ID, id, customer); err != nil {
			return err
		}
	}
	if err := gate(ctx); err != nil {
		return err
	}
	stage := dailyReportStage{OriginalReplayVersion: generation.OriginalReplayVersion, DetailProjectionVersion: generation.DetailProjectionVersion, Start: start, Kind: DailyReportBilling, Generation: generation.ID,
		Previous: prior.Generation, AsOf: now, UpperLogID: upper, SourceRows: coverage.Rows, SourceRevision: coverage.Revision, Dependencies: dependencies,
		IssueRows: &issueRows, IssueRowsGeneration: generation.ID, Incomplete: generation.Incomplete}
	if checkpoint != nil {
		stage.BillingBuildVersion, stage.BillingBuildSummaries = checkpoint.stage.BillingBuildVersion, checkpoint.stage.BillingBuildSummaries
		stage.BillingBuildRows, stage.BillingBuildDigest = checkpoint.stage.BillingBuildRows, checkpoint.stage.BillingBuildDigest
		stage.CopyingStartedAt = checkpoint.stage.CopyingStartedAt
		// The funding comparison validates its own boundary and generation.
		stage.ComparisonKey, stage.ComparisonAfter, stage.ComparisonRows = checkpoint.stage.ComparisonKey, checkpoint.stage.ComparisonAfter, checkpoint.stage.ComparisonRows
	}
	if prior.Generation == "" && generation.Incomplete && coverage.Rows == 0 {
		stage.HistoricalSource = dailyReportSourceMissing
	}
	return saveDailyReportStage(ctx, db, stage, taskID, runnerID)
}

func writeBillingReportProjection(ctx context.Context, db *gorm.DB, size int, row any) error {
	if size > 2*1024*1024 {
		return fmt.Errorf("billing report projection exceeds size budget: %d bytes", size)
	}
	return createDailyReportRows(ctx, db, 1, row)
}
