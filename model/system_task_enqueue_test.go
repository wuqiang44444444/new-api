package model

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSystemTaskEnqueueConflictDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useSystemTaskMatrixDB(t, dialect)
			require.NoError(t, db.AutoMigrate(&TaskRequestEvidence{}))
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&TaskRequestEvidence{})) })
			t.Setenv("SQL_SLOW_THRESHOLD_MS", "0")
			var sqlLog bytes.Buffer
			DB = db.Session(&gorm.Session{Logger: newGormLogger(&sqlLog)})

			const cutoff int64 = 1_000_000
			selected := &TaskRequestEvidence{CreatedAt: cutoff - 1}
			preserved := &TaskRequestEvidence{CreatedAt: cutoff}
			require.NoError(t, CreateTaskRequestEvidence(selected))
			require.NoError(t, CreateTaskRequestEvidence(preserved))

			winner, err := CreateEvidenceCleanupSystemTask(cutoff, map[string]any{"trigger": "disk_pressure"})
			require.NoError(t, err)
			sqlLog.Reset()
			_, err = CreateSystemTask(SystemTaskTypeTaskRequestEvidenceRetention, nil, nil)
			assert.ErrorIs(t, err, ErrSystemTaskAlreadyActive)
			_, err = CreateEvidenceCleanupSystemTask(cutoff+1, map[string]any{"trigger": "manual"})
			assert.ErrorIs(t, err, ErrSystemTaskAlreadyActive)
			assert.Empty(t, sqlLog.String(), "expected deduplication should not produce a SQL error")

			active, err := GetActiveSystemTask(SystemTaskTypeTaskRequestEvidenceRetention)
			require.NoError(t, err)
			require.NotNil(t, active)
			assert.Equal(t, winner.TaskID, active.TaskID)
			assert.Equal(t, winner.Payload, active.Payload)
			var count int64
			require.NoError(t, DB.Model(&SystemTask{}).Count(&count).Error)
			assert.EqualValues(t, 1, count)
			for _, evidence := range []*TaskRequestEvidence{selected, preserved} {
				stored, found, err := GetTaskRequestEvidenceById(evidence.Id)
				require.NoError(t, err)
				require.True(t, found)
				assert.Equal(t, evidence == selected, stored.CleanupRequestedAt > 0)
			}

			otherType := SystemTaskTypeLogCleanup
			err = insertActiveSystemTask(DB, &SystemTask{
				TaskID:    winner.TaskID,
				Type:      otherType,
				Status:    SystemTaskStatusPending,
				ActiveKey: &otherType,
			})
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrSystemTaskAlreadyActive, "a task ID collision must remain an error")
			assert.NotEmpty(t, sqlLog.String(), "unexpected database errors should still be logged")
		})
	}
}
