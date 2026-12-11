package seedance

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/service"
)

func (*TaskAdaptor) TaskLifecycleCapabilities(task *model.Task) channel.TaskLifecycleCapabilities {
	supportsDelete := task != nil &&
		task.PrivateData.VideoUpstreamProtocol != dto.VideoUpstreamProtocolNexhinaModelArkV3 &&
		(task.PrivateData.VideoUpstreamProfile == "" || task.PrivateData.VideoUpstreamProfile == dto.VideoUpstreamProfileOfficial)
	return channel.TaskLifecycleCapabilities{
		SupportsContent:        true,
		SupportsCancelQueued:   supportsDelete,
		SupportsDeleteTerminal: supportsDelete,
	}
}

func (a *TaskAdaptor) CancelQueuedTask(ctx context.Context, task *model.Task, providerChannel *model.Channel) error {
	return a.deleteOfficialTask(ctx, task, providerChannel)
}

func (a *TaskAdaptor) DeleteTerminalTask(ctx context.Context, task *model.Task, providerChannel *model.Channel) error {
	return a.deleteOfficialTask(ctx, task, providerChannel)
}

func (*TaskAdaptor) deleteOfficialTask(ctx context.Context, task *model.Task, providerChannel *model.Channel) error {
	baseURL := task.PrivateData.VideoUpstreamQueryBaseURL
	key := task.PrivateData.Key
	proxy := task.PrivateData.VideoUpstreamProxy
	frozen := model.TaskUsesFrozenVideoConnection(task)
	if frozen && (baseURL == "" || key == "") {
		return fmt.Errorf("frozen upstream connection details are unavailable")
	}
	if providerChannel != nil {
		if baseURL == "" {
			baseURL = providerChannel.GetBaseURL()
		}
		if key == "" {
			key = providerChannel.Key
		}
		if !frozen {
			proxy = providerChannel.GetSetting().Proxy
		}
	}
	path, err := seedanceTaskPath(task, dto.VideoUpstreamProfileOfficial, task.GetUpstreamTaskID(), baseURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, joinVideoUpstreamURL(baseURL, path), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if trace, ok := ctx.Value(jdTraceIDKey{}).(string); task.IsJDVideoTask() && ok {
		req.Header.Set("Trace-Id", trace)
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return err
	}
	if task.IsJDVideoTask() {
		// A redirect may change DELETE into GET. Only the frozen target can acknowledge it.
		direct := *client
		direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &direct
	}
	resp, err := client.Do(req)
	service.WatchTaskHTTPBalance(ctx, task, "video_cancel", resp)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if task.IsJDVideoTask() {
		return jdDeleteReceipt(resp, task)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return &channel.TaskLifecycleError{StatusCode: resp.StatusCode}
	}
	return nil
}
