package model

import (
	"context"

	"github.com/QuantumNous/new-api/constant"
)

// ListUnfinishedSyncTaskPage selects shared polling candidates by status since
// an upstream can report full progress before the task reaches a terminal state.
func ListUnfinishedSyncTaskPage(ctx context.Context, afterID int64, limit int) ([]*Task, error) {
	var tasks []*Task
	err := DB.WithContext(ctx).
		Where("id > ?", afterID).
		Where("status NOT IN ?", TerminalTaskStatuses()).
		Where("client_protocol IS NULL OR client_protocol <> ?", TaskClientProtocolImageOpenAIV1).
		Where("platform <> ?", constant.TaskPlatformAzureBatch).
		Order("id").
		Limit(limit).
		Find(&tasks).Error
	return tasks, err
}
