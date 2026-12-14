package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// CustomerExportReuse describes a verified source revision and delivery store.
// It is internal: callers cannot supply a revision through the public API.
type CustomerExportReuse struct {
	SourceVersion string
	StoreIdentity string
	// Regeneration requests a particular frozen snapshot, not just its filters.
	RequireExactActiveFilters bool
}

// Reuse is restricted to pinned statement or daily manifests.
func CustomerStatementExportSourceVersion(ctx context.Context, userID int, jobType string, filters CustomerExportFilters) (string, error) {
	if StatementExportPaused(jobType) {
		return "", nil
	}
	if jobType != CustomerExportJobTypeStatementSummary && jobType != CustomerExportJobTypeStatementDetails {
		return "", nil
	}
	if filters.StatementDraftId != "" {
		return "statement:" + filters.StatementDraftId, nil
	}
	if filters.BillingReportVersion != "" {
		return fmt.Sprintf("daily:%x", sha256.Sum256([]byte(filters.BillingReportVersion))), nil
	}
	return "", nil
}

func findReusableCustomerExport(tx *gorm.DB, userID, targetID int, jobType string, filters CustomerExportFilters, filtersText string, reuse CustomerExportReuse) (*CustomerExportJob, error) {
	// The normalized filters already contain the exact immutable daily report generations.
	frozenSelfUsage := jobType == CustomerExportJobTypeUsageSummary && userID == targetID &&
		filters.UsageView == "self" && len(filters.UsageReportDays) > 0
	// Upstream exports require an immutable daily report manifest. Its version
	// and all output-affecting scope fields are part of the exact filter match.
	frozenUpstream := filters.BillingReportVersion != "" && filters.Upstream != nil &&
		(jobType == CustomerExportJobTypeUpstreamDetails || jobType == CustomerExportJobTypeUpstreamSummary)
	if reuse.StoreIdentity == "" || (!frozenSelfUsage && !frozenUpstream && reuse.SourceVersion == "") {
		return nil, nil
	}
	var jobs []CustomerExportJob
	if err := tx.Where("user_id = ? AND target_user_id = ? AND job_type = ? AND filters = ? AND status = ? AND expires_at > ?",
		userID, targetID, jobType, filtersText, CustomerExportJobStatusSucceeded, common.GetTimestamp()).Order("id DESC").Limit(20).Find(&jobs).Error; err != nil {
		return nil, err
	}
	for i := range jobs {
		artifact := jobs[i].DecodeArtifact()
		if jobs[i].Filters == filtersText && artifact != nil &&
			(frozenSelfUsage || frozenUpstream || artifact.SourceVersion == reuse.SourceVersion) &&
			artifact.StoreIdentity == reuse.StoreIdentity && artifact.ExpiresAt > common.GetTimestamp() {
			return &jobs[i], nil
		}
	}
	return nil, nil
}

// CompletedStatementExportCandidates returns the actor's matching snapshots.
// The service verifies the referenced files outside a DB transaction.
func CompletedStatementExportCandidates(ctx context.Context, actorID, targetID int, scopes []CustomerExportFilters, reuse CustomerExportReuse) ([]*CustomerExportJob, error) {
	if BillingStatementsPaused() {
		return nil, nil
	}
	if reuse.SourceVersion == "" || reuse.StoreIdentity == "" {
		return nil, nil
	}
	encoded := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		raw, err := common.Marshal(scope)
		if err != nil {
			return nil, err
		}
		encoded = append(encoded, string(raw))
	}
	var jobs []*CustomerExportJob
	now := common.GetTimestamp()
	if err := DB.WithContext(ctx).
		Where("user_id = ? AND target_user_id = ? AND job_type = ? AND status = ? AND expires_at > ? AND filters IN ?",
			actorID, targetID, CustomerExportJobTypeStatementDetails, CustomerExportJobStatusSucceeded, now, encoded).
		Order("id DESC").Limit(20).Find(&jobs).Error; err != nil {
		return nil, err
	}
	return slices.DeleteFunc(jobs, func(job *CustomerExportJob) bool {
		artifact := job.DecodeArtifact()
		return artifact == nil || len(artifact.Files) == 0 || artifact.ExpiresAt <= now ||
			artifact.SourceVersion != reuse.SourceVersion || artifact.StoreIdentity != reuse.StoreIdentity
	}), nil
}
