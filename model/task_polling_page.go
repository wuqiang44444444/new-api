package model

import (
	"context"
)

// ListUnfinishedSyncTaskPage selects shared polling candidates by status since
// an upstream can report full progress before the task reaches a terminal state.
func ListUnfinishedSyncTaskPage(ctx context.Context, afterID int64, limit int) ([]*Task, error) {
	var tasks []*Task
	err := DB.WithContext(ctx).
		Where("id > ?", afterID).
		Scopes(unfinishedTasks).
		Order("id").
		Limit(limit).
		Find(&tasks).Error
	return tasks, err
}
