package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVideoResultObservationFillsProxyWithoutReplacingFrame(t *testing.T) {
	task := videoResultTestTask("task_late_source", constant.ChannelTypeSeedanceLink)
	task.PrivateData.VideoUpstreamProtocol = dto.VideoUpstreamProtocolModelArkV3Volcengine
	task.PrivateData.AsyncBilling = &TaskAsyncBillingContext{State: TaskBillingStatePending}
	task.PrivateData.ResultURL = "https://gateway.example/v1/videos/" + task.TaskID + "/content"
	insertVideoResultTaskForTest(t, task)

	finished, frame := task.FinishTime, task.VideoLastFrameURL()
	const video = "https://provider.example/video.mp4"
	task.FinishTime += 600
	task.PrivateData.ResultURL = video
	task.Data = []byte(`{"content":{"video_url":"https://provider.example/video.mp4","last_frame_url":"https://provider.example/changed.jpg"}}`)
	won, err := task.UpdateWithStatus(TaskStatusSuccess)
	require.NoError(t, err)
	require.True(t, won)
	var saved Task
	require.NoError(t, DB.First(&saved, task.ID).Error)
	assert.Equal(t, finished, saved.FinishTime)
	assert.Equal(t, video, saved.PrivateData.ResultURL)
	assert.Equal(t, frame, saved.VideoLastFrameURL())
}
