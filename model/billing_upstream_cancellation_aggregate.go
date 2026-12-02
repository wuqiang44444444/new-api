package model

import (
	"cmp"
	"slices"
)

type upstreamCancellationFact struct {
	RequestID string
	LogID     int64
	Detail    UpstreamCancellationDetail
}

type groupedUpstreamCancellation struct {
	Key  providerBillingSummaryKey
	Fact upstreamCancellationFact
}

type upstreamCancellationFacts map[upstreamCancellationIdentity]groupedUpstreamCancellation

func (facts upstreamCancellationFacts) observe(key providerBillingSummaryKey, fact upstreamCancellationFact) {
	identity := cancellationIdentity(key.channelId, fact.RequestID, fact.LogID)
	old, found := facts[identity]
	if !found || preferCancellation(&fact.Detail, fact.LogID, &old.Fact.Detail, old.Fact.LogID) {
		// Receipt details are retained in the frozen line, not repeated in leaves.
		fact.Detail.Receipt = nil
		facts[identity] = groupedUpstreamCancellation{key, fact}
	}
}

func (facts upstreamCancellationFacts) apply(items map[providerBillingSummaryKey]*ProviderBillingPlatformSummary) {
	for _, row := range facts {
		accumulateUpstreamCancellation(&items[row.Key].Usage.Cancellation, upstreamCancellationTotal(&row.Fact.Detail))
	}
}

func (facts upstreamCancellationFacts) leaves() map[providerBillingSummaryKey][]upstreamCancellationFact {
	out := make(map[providerBillingSummaryKey][]upstreamCancellationFact)
	for _, row := range facts {
		out[row.Key] = append(out[row.Key], row.Fact)
	}
	for _, rows := range out {
		slices.SortFunc(rows, func(a, b upstreamCancellationFact) int { return cmp.Compare(a.LogID, b.LogID) })
	}
	return out
}
