package service

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type HistoricalUpstreamUsageBindingRequest struct {
	Evidence    string                           `json:"evidence"`
	EvidenceRef string                           `json:"evidence_ref"`
	KeySlot     int                              `json:"key_slot"`
	Bindings    []HistoricalUpstreamUsageBinding `json:"bindings"`
}

type HistoricalUpstreamUsageBinding struct {
	LogID     int64  `json:"log_id,string"`
	RequestID string `json:"request_id"`
	CallID    string `json:"call_id"`
}

var upstreamBindingEvidenceRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./:-]{0,127}$`)

func BindHistoricalUpstreamUsage(ctx context.Context, filter model.UpstreamBillingDetailFilter, actorID int, request HistoricalUpstreamUsageBindingRequest) (int, error) {
	if len(filter.ChannelIds) != 1 || actorID <= 0 || len(request.Bindings) == 0 || len(request.Bindings) > 1000 ||
		(request.Evidence != "supplier_mapping" && request.Evidence != "original_response_header") ||
		!upstreamBindingEvidenceRef.MatchString(request.EvidenceRef) || strings.Contains(request.EvidenceRef, "://") {
		return 0, common.NewMessage("Invalid historical upstream usage mapping")
	}
	channel, err := model.GetChannelById(filter.ChannelIds[0], true)
	if err != nil {
		return 0, err
	}
	base := model.UpstreamUsageBaseURL(channel.GetBaseURL())
	keys := channel.GetKeys()
	slot := request.KeySlot
	if slot == 0 && len(keys) == 1 {
		slot = 1
	}
	if base == nil || slot < 1 || slot > len(keys) || keys[slot-1] == "" {
		return 0, common.NewMessage("Select the original upstream credential slot")
	}
	key := keys[slot-1]
	scope := model.UpstreamUsageCredentialScope(base, key)
	legacy := model.LegacyUpstreamUsageCredentialScope(base, key)
	input := make(map[int64]HistoricalUpstreamUsageBinding, len(request.Bindings))
	callLogs := make(map[string]int64, len(request.Bindings))
	for _, row := range request.Bindings {
		if row.LogID <= 0 || len(row.RequestID) == 0 || len(row.RequestID) > 64 || row.RequestID != strings.TrimSpace(row.RequestID) ||
			!model.ValidUpstreamUsageCallID(row.CallID) || input[row.LogID].LogID != 0 || callLogs[row.CallID] != 0 {
			return 0, common.NewMessage("Invalid historical upstream usage mapping")
		}
		input[row.LogID], callLogs[row.CallID] = row, row.LogID
	}

	var bindings []model.UpstreamUsageBinding
	err = model.ScanUpstreamCancellations(ctx, filter, func(candidate model.UpstreamCancellationCandidate) error {
		if id := callLogs[candidate.Call.ID]; id != 0 && id != candidate.LogID &&
			(candidate.Call.Scope == scope || candidate.Call.Scope == legacy) {
			return model.ErrUpstreamUsageBindingConflict
		}
		row, found := input[candidate.LogID]
		if !found {
			return nil
		}
		if model.BillingReportFromContext(ctx) != nil && !model.UpstreamUsageAddressMatchesReport(base, candidate.ReportURL) {
			return common.NewMessage("The original upstream address is unavailable")
		}
		if row.RequestID != candidate.RequestID || !candidate.SourceRetained || candidate.Detail.Source == "reported" {
			return common.NewMessage("A mapping row does not match a retained interrupted request in this report")
		}
		if candidate.Call.ID != "" {
			if candidate.Call.ID != row.CallID || (candidate.Call.Version >= 2 && candidate.Call.Scope != scope && candidate.Call.Scope != legacy) {
				return model.ErrUpstreamUsageBindingConflict
			}
		} else if candidate.Detail.Confirmed != nil {
			return model.ErrUpstreamUsageBindingConflict
		}
		bindings = append(bindings, model.UpstreamUsageBinding{
			LogID: row.LogID, ChannelID: candidate.ChannelID, RequestID: row.RequestID, Scope: scope, CallID: row.CallID,
			Evidence: request.Evidence, EvidenceRef: request.EvidenceRef, ActorID: actorID, BoundAt: common.GetTimestamp(),
		})
		return nil
	})
	if errors.Is(err, model.ErrUpstreamUsageBindingConflict) {
		return 0, common.NewMessage("A mapping row conflicts with an existing upstream call identity")
	}
	if err != nil {
		return 0, err
	}
	if len(bindings) != len(input) {
		return 0, common.NewMessage("A mapping row does not match a retained interrupted request in this report")
	}
	added, err := model.SaveUpstreamUsageBindings(ctx, bindings, legacy)
	if errors.Is(err, model.ErrUpstreamUsageBindingConflict) {
		return 0, common.NewMessage("A mapping row conflicts with an existing upstream call identity")
	}
	return added, err
}
