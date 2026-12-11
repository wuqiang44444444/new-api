package model

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackfillSettledJDDeletes(t *testing.T) {
	truncateTables(t)
	for i, tc := range []struct {
		receipt       string
		billing       TaskBillingState
		deleted, want int64
	}{
		{JDTerminalDeleted, TaskBillingStateSettled, 0, 100},
		{JDTerminalDeleted, TaskBillingStateSettled, 500, 500},
		{JDDeleteAccepted, TaskBillingStateSettled, 0, 0},
		{JDTerminalDeleted, TaskBillingStatePending, 0, 0},
	} {
		task := Task{TaskID: fmt.Sprintf("old-delete-%d", i), BillingState: tc.billing, CancellationState: tc.receipt, CancellationCompletedAt: 100, ClientDeletedAt: tc.deleted, Quota: 17}
		task.PrivateData.AsyncBilling = &TaskAsyncBillingContext{State: tc.billing}
		require.NoError(t, DB.Create(&task).Error)
		require.NoError(t, backfillSettledJDDeletes(DB))
		require.NoError(t, backfillSettledJDDeletes(DB))
		var saved Task
		require.NoError(t, DB.First(&saved, task.ID).Error)
		assert.Equal(t, tc.want, saved.ClientDeletedAt)
		assert.Equal(t, 17, saved.Quota)
	}
}
