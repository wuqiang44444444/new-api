package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJDCloudDecimalObservationSettlesOriginalTask(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "Sdan-2.5-vy")
	fx.engine.GET(jdVideoTasks+"/:task_id", middleware.VideoTaskReadTokenAuth(), ModelArkVideoGet)
	id := decodeSeedanceFundsCreateID(t, fx.submitCreate())
	const fields = `"id":"prov-task-1","duration":"4","seed":"0","frames_per_second":"24","created_at":"1795012800","execution_expires_after":"172800"`
	fx.queryBodyRes.Store(`{` + fields + `,"status":"running","content":null,"usage":null}`)
	fx.pollOnce(id)
	require.Equal(t, model.TaskStatus(model.TaskStatusInProgress), fx.loadTask(id).Status)
	fx.queryBodyRes.Store(`{` + fields + `,"status":"succeeded","volcengine_id":"private-value","content":{"video_url":"https://fixture.example/video.mp4","last_frame_url":""},"usage":{"completion_tokens":"100","total_tokens":"107","prompt_tokens":"7"}}`)
	fx.pollOnce(id)
	task := fx.loadTask(id)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), task.Status)
	require.Equal(t, model.TaskBillingStateSettled, task.BillingState)
	r := jdVideoRequest(fx, http.MethodGet, jdVideoTasks+"/"+id, "")
	require.Equal(t, http.StatusOK, r.Code)
	var result map[string]common.RawMessage
	require.NoError(t, common.Unmarshal(r.Body.Bytes(), &result))
	assert.Equal(t, "4", string(result["duration"]))
	assert.Equal(t, "0", string(result["seed"]))
	assert.NotContains(t, result, "volcengine_id")
	assert.NotContains(t, string(result["content"]), "last_frame_url")
	var usage map[string]int
	require.NoError(t, common.Unmarshal(result["usage"], &usage))
	assert.Equal(t, 100, usage["completion_tokens"])
	assert.Equal(t, 7, usage["prompt_tokens"])
	assert.Equal(t, 107, usage["total_tokens"])
}
