package openai

import (
	"crypto/sha256"

	"github.com/MoeForge/moego/ojson"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func recordOpenAIImageCompletion(info *relaycommon.RelayInfo, body []byte) {
	count := openaiImageResponseCount(body)
	info.UpdateImageCount(count)
	if info == nil || count > int64(dto.MaxImageN) {
		return
	}
	data := ojson.GetBytesNoCopy(body, "data")
	if count > 0 || data.IsArray() && len(data.Array()) == 0 {
		info.ReportedImageCount = &count
	}
}

type imageStreamDelivery struct {
	images     map[[32]byte]struct{}
	incomplete bool
}

// Terminal frames can be repeated. Count each delivered payload once while
// leaving the existing settlement counter and disconnect rules untouched.
func (delivery *imageStreamDelivery) observe(raw []byte) {
	image := ojson.GetBytesNoCopy(raw, "b64_json")
	if image.Type != ojson.String || image.Raw == `""` {
		image = ojson.GetBytesNoCopy(raw, "url")
	}
	if image.Type != ojson.String || image.Raw == `""` || len(delivery.images) > dto.MaxImageN {
		delivery.incomplete = true
		return
	}
	if delivery.images == nil {
		delivery.images = make(map[[32]byte]struct{})
	}
	delivery.images[sha256.Sum256([]byte(image.Raw))] = struct{}{}
}

func (delivery *imageStreamDelivery) count() *int64 {
	count := int64(len(delivery.images))
	if delivery.incomplete || count == 0 || count > int64(dto.MaxImageN) {
		return nil
	}
	return &count
}
