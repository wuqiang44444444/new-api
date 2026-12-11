package seedance

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
)

type jdTraceIDKey struct{}

func WithJDTraceID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, jdTraceIDKey{}, id)
}

func jdDeleteReceipt(resp *http.Response, task *model.Task) error {
	const maxReceipt = 8192
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReceipt+1))
	if resp.StatusCode != http.StatusOK {
		rejected := &channel.TaskLifecycleError{StatusCode: resp.StatusCode}
		var payload struct {
			Error struct{ Code, Message string }
		}
		if channel.IsDefinitiveTaskLifecycleRejection(rejected) && err == nil && len(body) <= maxReceipt && common.Unmarshal(body, &payload) == nil {
			rejected.Code = common.PublicTaskErrorCode(JDCloudVideoErrorMessage(payload.Error.Code))
			if payload.Error.Message != "" {
				rejected.Message = task.PublicVideoErrorMessage(JDCloudVideoErrorMessage(payload.Error.Message))
			}
		}
		return rejected
	}
	var receipt map[string]common.RawMessage
	if err != nil || len(body) > maxReceipt || common.Unmarshal(body, &receipt) != nil || receipt == nil || len(receipt) != 0 {
		return fmt.Errorf("unrecognized video deletion receipt")
	}
	return nil
}
