package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
)

// ReceiptCandidates is an internal authorization step for the existing
// binding/sync jobs only. No call identifiers enter a report DTO. Only
// interrupted V2 identities can select retained evidence, never a log range.
func (r ConsumptionReader) ReceiptCandidates(ctx context.Context, actor int, s ConsumptionSelection, after int64, binding bool) ([]UpstreamCancellationCandidate, int64, error) {
	f := s.Filter
	if f.View != "upstream" || f.ChannelID <= 0 || f.AddressID <= 0 || f.End-f.Start != billingReportDaySeconds || after < 0 {
		return nil, after, ErrConsumptionScope
	}
	var candidates []UpstreamCancellationCandidate
	next := after
	err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
		ctx, cancel := withDailyReportReadDeadline(ctx)
		defer cancel()
		if err := r.Validate(ctx, actor, s, true); err != nil {
			return err
		}
		db := r.db.WithContext(ctx)
		if binding {
			var roots int64
			if err := db.Model(&User{}).Where("id=? AND role=? AND status=?", actor, common.RoleRootUser, common.UserStatusEnabled).Count(&roots).Error; err != nil {
				return err
			}
			if roots != 1 {
				return ErrConsumptionScope
			}
		}
		var address ProviderURLGroupDisplayName
		if err := db.Select("id,url_key").Take(&address, f.AddressID).Error; err != nil {
			return err
		}
		var channel Channel
		if err := db.Select("id", "type", "base_url", "key").Take(&channel, f.ChannelID).Error; err != nil {
			return err
		}
		base := UpstreamUsageBaseURL(channel.GetBaseURL())
		if base == nil || !UpstreamUsageAddressMatchesReport(base, address.URLKey) {
			return ErrConsumptionScope
		}
		scopes := map[string]bool{}
		for _, key := range channel.GetKeys() {
			if key != "" {
				scopes[UpstreamUsageCredentialScope(base, key)] = true
				scopes[LegacyUpstreamUsageCredentialScope(base, key)] = true
			}
		}
		if len(scopes) == 0 {
			return ErrConsumptionScope
		}
		var lines []struct {
			IdentityID, SourceID, FinishedAt int64
			UserID, AppID, TokenID           int
			BusinessKey                      string
		}
		limit := dailyReportReadBatchSize(ctx, 250)
		q := s.factScope(db, "consumption_details").Where("interrupted=? AND identity_id>?", true, after)
		q = q.Where("(waiting & ?)<>0", int64(waitReceipt)).Where("NOT EXISTS (SELECT 1 FROM upstream_usage_receipts r WHERE r.log_id=consumption_details.source_id)")
		err := db.Table("(?) AS d", q.Select("identity_id,source_id,finished_at,user_id,app_id,token_id").Order("identity_id").Limit(limit)).
			Select("d.*,i.business_key").Joins("JOIN consumption_identities i ON i.id=d.identity_id AND i.day=?", f.Start).Order("identity_id").Scan(&lines).Error
		if err != nil || len(lines) == 0 {
			return err
		}
		ids := make([]int64, 0, len(lines))
		for _, line := range lines {
			ids = append(ids, line.SourceID)
		}
		scope := archiveLogScope{sourceIDs: ids, filter: LogFilter{Type: LogTypeConsume}}
		logs, closeRead, err := archiveReadDB(context.WithValue(ctx, archiveLogScopeKey{}, scope), usageReportLogDB(ctx), f.Start, f.End-1, 0)
		if err != nil {
			return err
		}
		var retained []Log
		err = logs.Where("id IN ? AND created_at>=? AND created_at<? AND channel_id=? AND type=?", ids, f.Start, f.End, f.ChannelID, LogTypeConsume).Find(&retained).Error
		closeRead()
		if err != nil {
			return err
		}
		byID := map[int64]Log{}
		for _, l := range retained {
			byID[int64(l.Id)] = l
		}
		bindings, err := upstreamUsageBindings(ctx, ids)
		if err != nil {
			return err
		}
		for _, line := range lines {
			next = line.IdentityID
			l, ok := byID[line.SourceID]
			if !ok {
				continue
			}
			key, err := common.Marshal([]any{"sync", l.UserId, line.AppID, l.RequestId})
			if err != nil {
				return err
			}
			evidence, ok := decodeUpstreamCancellation(l)
			if !ok || string(key) != line.BusinessKey || l.CreatedAt != line.FinishedAt || l.UserId != line.UserID || l.TokenId != line.TokenID {
				return ErrConsumptionScope
			}
			call := evidence.AdminInfo.Call
			b, bound := bindings[line.SourceID]
			if bound {
				if b.RequestID != l.RequestId || b.ChannelID != l.ChannelId || b.Identity != upstreamUsageIdentity(b.call()) || (call.ID != "" && (call.ID != b.CallID || call.Version >= 2 && call.Scope != b.Scope)) {
					return ErrUpstreamUsageBindingConflict
				}
				call = b.call()
			}
			if !binding && !bound && call.ID == "" || call.ID != "" && (!ValidUpstreamUsageCallID(call.ID) || !scopes[call.Scope]) {
				return ErrConsumptionScope
			}
			candidate := UpstreamCancellationCandidate{ChannelID: l.ChannelId, RequestID: l.RequestId, LogID: line.SourceID, ReportURL: address.URLKey, Call: call}
			candidates = append(candidates, candidate)
		}
		return r.Validate(ctx, actor, s, true)
	})
	if err != nil {
		return nil, after, err
	}
	return candidates, next, nil
}
