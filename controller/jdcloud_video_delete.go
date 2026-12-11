package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/seedance"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func modelArkDeleteJDTask(c *gin.Context, task *model.Task) {
	if task.CancellationState == model.JDTerminalDeleted {
		if task.BillingState == model.TaskBillingStateSettled {
			if _, err := model.MarkVideoTaskClientDeleted(task.UserId, task.AppID, task.TaskID, task.ClientProtocol); err != nil {
				modelArkVideoError(c, 500, "internal_error", "failed to update task visibility")
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{})
		return
	}
	if task.CancellationState == model.JDDeleteAccepted && !task.Status.IsTerminal() {
		c.JSON(http.StatusOK, gin.H{})
		return
	}
	provider, err := videoTaskProviderChannel(task)
	if err != nil || task.PrivateData.UpstreamTaskID == "" {
		modelArkVideoError(c, 503, "upstream_unavailable", "frozen video connection unavailable")
		return
	}
	claimed, err := model.ClaimJDVideoDelete(task)
	if err != nil {
		modelArkVideoError(c, 500, "internal_error", "failed to record delete request")
		return
	}
	if !claimed {
		modelArkVideoError(c, 409, "delete_outcome_unknown", "delete outcome pending confirmation")
		return
	}
	if task.Status.IsActive() || task.JDDeleteAwaitsUsage() {
		observation := *task
		observation.CancellationState = model.JDDeletePending
		refreshErr := service.RefreshVideoTask(c.Request.Context(), &observation)
		fresh, found, readErr := model.GetVideoTaskForProtocol(task.UserId, task.AppID, task.TaskID, task.ClientProtocol, false)
		awaitingUsage := found && fresh.JDDeleteAwaitsUsage()
		if refreshErr != nil || readErr != nil || !found || awaitingUsage {
			if err := model.ReleaseUnsentJDVideoDelete(task); err != nil {
				modelArkVideoError(c, 500, "internal_error", "failed to release unsent delete request")
			} else if awaitingUsage {
				modelArkVideoError(c, 409, "delete_awaiting_usage", "retry deletion after generation usage is confirmed")
			} else {
				modelArkVideoError(c, 503, "upstream_unavailable", "could not confirm task state before deletion")
			}
			return
		}
		task = fresh
	}
	ctx := seedance.WithJDTraceID(c.Request.Context(), c.GetHeader("Trace-Id"))
	err = relay.DeleteTerminalVideoTask(ctx, task, provider)
	state := model.JDDeleteAccepted
	if err != nil {
		if !channel.IsDefinitiveTaskLifecycleRejection(err) {
			modelArkVideoError(c, 503, "delete_outcome_unknown", "delete outcome pending confirmation")
			return
		}
		state = model.JDDeleteRejected
	} else if task.Status.IsTerminal() {
		state = model.JDTerminalDeleted
	}
	if saveErr := model.RecordJDVideoDelete(task, state); saveErr != nil {
		modelArkVideoError(c, 503, "delete_outcome_unknown", "delete outcome pending confirmation")
		return
	}
	var rejection *channel.TaskLifecycleError
	if errors.As(err, &rejection) {
		code, message := rejection.Code, rejection.Message
		if code == "" {
			code = "delete_rejected"
		}
		if message == "" {
			message = "video service rejected deletion"
		}
		modelArkVideoError(c, rejection.StatusCode, code, message)
		return
	}
	c.JSON(http.StatusOK, gin.H{})
}
