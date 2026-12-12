package model

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/constant"
)

// IsVideoResultSelfLoop 识别本站内容代理占位地址。占位地址不能作为已确认的回源地址。
func (t *Task) IsVideoResultSelfLoop(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return parsed.Path == "/v1/videos/"+t.TaskID+"/content" ||
		(strings.HasPrefix(parsed.Path, "/v1/tasks/"+t.TaskID+"/artifacts/") && strings.HasSuffix(parsed.Path, "/content"))
}

// 用量补查可能省略尾帧或换发地址。以行锁内的成功记录为准，允许后来补齐缺失的部件。
func (t *Task) preserveSeedanceResult(stored *Task) error {
	if stored.Status != TaskStatusSuccess || stored.ClientProtocol != TaskClientProtocolModelArkV3 ||
		string(stored.Platform) != strconv.Itoa(constant.ChannelTypeSeedanceLink) {
		return nil
	}
	t.FinishTime = stored.FinishTime
	if main := stored.PrivateData.ResultURL; strings.TrimSpace(main) != "" && !stored.IsVideoResultSelfLoop(main) {
		t.PrivateData.ResultURL = main
	}
	doc := ojson.NewDoc(t.Data)
	for _, path := range []string{"content.video_url", "content.last_frame_url"} {
		source := ojson.GetBytesNoCopy(stored.Data, path)
		if source.Type != ojson.String || strings.TrimSpace(source.Str) == "" || stored.IsVideoResultSelfLoop(source.Str) {
			continue
		}
		if err := doc.SetRaw(path, source.Raw); err != nil {
			return err
		}
	}
	t.Data = doc.Bytes()
	return nil
}
