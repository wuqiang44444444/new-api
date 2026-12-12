package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelArkTaskIDProjections(t *testing.T) {
	for _, tc := range []struct {
		protocol                        dto.VideoUpstreamProtocol
		upstreamModel, creationID, want string
	}{
		{dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry", "cgt-official", "cgt-official"},
		{dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry", "", ""},
		{dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry", "private-jd-id", ""},
		{dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.0-ry", "cgt-confirmed", "cgt-confirmed"},
		{dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-hz", "cgt-confirmed", "cgt-confirmed"},
		{dto.VideoUpstreamProtocolViduModelArkV3, "sdan-2.5-ry", "cgt-unverified", ""},
	} {
		task := Task{TaskID: "task_public"}
		task.Properties.UpstreamModelName = tc.upstreamModel
		task.PrivateData.VideoUpstreamProtocol = tc.protocol
		task.PrivateData.UpstreamTaskID = tc.creationID
		task.Data = []byte(`{"id":"poll-id","upstream_task_id":"cgt-private"}`)
		for _, projection := range []any{task.ModelArkCreateResponse(), task.ToModelArkVideoTask()} {
			raw, err := common.Marshal(projection)
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, common.Unmarshal(raw, &body))
			assert.Equal(t, "task_public", body["id"])
			if tc.want == "" {
				assert.NotContains(t, body, "ark_task_id")
			} else {
				assert.Equal(t, tc.want, body["ark_task_id"])
			}
		}
	}
}

func TestJDObservationOptionalFields(t *testing.T) {
	task := Task{TaskID: "gateway"}
	task.PrivateData.VideoUpstreamProtocol = dto.VideoUpstreamProtocolJDCloudModelArkV3
	for _, raw := range []string{`{}`, `{"upstream_task_id":null,"execution_expires_after":null,"output_format":null}`, `{"upstream_task_id":{"id":"private"},"execution_expires_after":"unknown","output_format":42}`} {
		task.Data = []byte(raw)
		body, err := common.Marshal(task.ToModelArkVideoTask())
		require.NoError(t, err)
		var result map[string]any
		require.NoError(t, common.Unmarshal(body, &result))
		for _, key := range []string{"execution_expires_after", "upstream_task_id", "output_format"} {
			assert.NotContains(t, result, key)
		}
		assert.Equal(t, "gateway", result["id"])
	}
}
