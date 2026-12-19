package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"time"

	"github.com/QuantumNous/new-api/model"
)

type usageReportMailHandler struct{}

func init() { RegisterSystemTaskHandler(usageReportMailHandler{}) }

func (usageReportMailHandler) Type() string            { return model.SystemTaskTypeUsageReportMail }
func (usageReportMailHandler) Enabled() bool           { return model.DailyReportSourceSupported() }
func (usageReportMailHandler) Interval() time.Duration { return time.Minute }
func (usageReportMailHandler) NewPayload() any         { return nil }
func (usageReportMailHandler) Run(ctx context.Context, task *model.SystemTask, runner string) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	queued, err := queueConsumptionMail(ctx, time.Now())
	if queued {
		queueResourceAlertDeliveries()
	}
	if err != nil {
		failSystemTask(task, runner, errors.New("could not prepare usage report emails"))
		return
	}
	if err := model.FinishSystemTask(task.TaskID, runner, model.SystemTaskStatusSucceeded, nil, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

func usageReportMailKey(kind string, start int64, userID int) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", kind, start, userID))))
}

type renderedUsageReportMail struct{ subject, body string }
