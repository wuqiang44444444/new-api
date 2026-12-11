package model

import (
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
)

const (
	JDDeleteRejected  = "jd_delete_rejected"
	JDDeletePending   = "jd_delete_pending"
	JDDeleteAccepted  = "jd_delete_accepted"
	JDTerminalDeleted = "jd_terminal_deleted"
)

var jdDeleteStates = []string{JDDeletePending, JDDeleteAccepted, JDDeleteRejected, JDTerminalDeleted}

func (t *Task) IsJDVideoTask() bool {
	return t.PrivateData.VideoUpstreamProtocol == dto.VideoUpstreamProtocolJDCloudModelArkV3
}

// An acknowledged DELETE is not a provider terminal observation. The same
// persisted intent also covers a lost response or a crash during the call.
func (t *Task) HasJDDeleteIntent() bool {
	return slices.Contains(jdDeleteStates, t.CancellationState)
}

func (t *Task) JDDeleteAwaitsUsage() bool {
	return t.Status == TaskStatusSuccess && t.BillingState != TaskBillingStateSettled &&
		(t.BillingState == TaskBillingStateAwaitingUsage || t.missingSeedanceSettlementUsage())
}

func ClaimJDVideoDelete(task *Task) (bool, error) {
	switch task.CancellationState {
	case "", TaskCancellationStateRejected, JDDeleteRejected:
	case JDDeleteAccepted:
		if !task.Status.IsTerminal() {
			return false, nil
		}
	default:
		return false, nil
	}
	result := DB.Model(&Task{}).
		Where("id = ? AND client_deleted_at = 0 AND COALESCE(cancellation_state, '') = ?", task.ID, task.CancellationState).
		Updates(map[string]any{"cancellation_state": JDDeletePending, "cancellation_requested_at": common.GetTimestamp(), "cancellation_completed_at": 0})
	return result.RowsAffected == 1, result.Error
}

// Restore the previous receipt only when this caller knows it never sent DELETE.
func ReleaseUnsentJDVideoDelete(previous *Task) error {
	return finishPendingJDVideoDelete(previous.ID, map[string]any{
		"cancellation_state":        previous.CancellationState,
		"cancellation_requested_at": previous.CancellationRequestedAt,
		"cancellation_completed_at": previous.CancellationCompletedAt,
	})
}

func RecordJDVideoDelete(task *Task, state string) error {
	now := common.GetTimestamp()
	updates := map[string]any{"cancellation_state": state, "cancellation_completed_at": now}
	if state == JDTerminalDeleted {
		updates["client_deleted_at"] = gorm.Expr("CASE WHEN billing_state = ? THEN ? ELSE client_deleted_at END", TaskBillingStateSettled, now)
	}
	return finishPendingJDVideoDelete(task.ID, updates)
}

func finishPendingJDVideoDelete(id int64, updates map[string]any) error {
	result := DB.Model(&Task{}).Where("id = ? AND cancellation_state = ?", id, JDDeletePending).Updates(updates)
	if result.Error == nil && result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

// Older receipt writers could leave an already-settled terminal delete visible.
func backfillSettledJDDeletes(db *gorm.DB) error {
	return db.Model(&Task{}).
		Where("cancellation_state = ? AND billing_state = ? AND client_deleted_at = 0 AND cancellation_completed_at > 0", JDTerminalDeleted, TaskBillingStateSettled).
		UpdateColumn("client_deleted_at", gorm.Expr("cancellation_completed_at")).Error
}

// UpdateAfterUnconfirmedObservation prevents a technical poll failure or
// timeout racing a DELETE from becoming a refundable terminal result.
func (t *Task) UpdateAfterUnconfirmedObservation(from TaskStatus) (bool, error) {
	if !t.IsJDVideoTask() {
		return t.UpdateWithStatus(from)
	}
	var won bool
	var err error
	if t.HasTypedVideoBillingFacts() {
		won, err = t.updateSeedanceObservation(from, true)
	} else {
		won, err = t.updateVideoFundObservation(&from, true)
	}
	if won {
		submitTaskFailureEvent(t, from, "task_lifecycle")
	}
	return won, err
}
