package assets

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/google/uuid"
)

// VideoImageError carries private details only as far as the video host.
// Error must never interpolate untrusted response fields.
type VideoImageError struct {
	Status            int
	Code, Message, ID string
}

func (*VideoImageError) Error() string { return "video image operation rejected" }

// Each operation has a private adapter copy. Neither the JS request nor the
// response parser receives the actual fetch URL.
type videoImageOperation struct {
	fields     map[string]any
	source     string
	expiresAt  time.Time
	minimumTTL int64
}

func (a PluginAssetAdapter) CreateVideoImage(ctx context.Context, group, source string, expiresAt time.Time, minimumTTL int64) (AssetResult, error) {
	req := AssetRequest{GroupResourceID: group, MediaType: "image", Name: "video_" + uuid.NewString(), URL: "https://video-image.invalid/" + uuid.NewString()}
	a.videoImage = &videoImageOperation{
		fields: map[string]any{"GroupId": group, "Name": req.Name, "AssetType": "Image", "URL": req.URL},
		source: source, expiresAt: expiresAt, minimumTTL: minimumTTL,
	}
	return a.CreateAsset(ctx, req)
}

func (a PluginAssetAdapter) GetVideoImage(ctx context.Context, id string) (AssetResult, error) {
	a.videoImage = &videoImageOperation{fields: map[string]any{"Id": id}}
	return a.GetAsset(ctx, id)
}

func (a *PluginAssetAdapter) verifyVideoImageRequest(action string, descriptor map[string]any) error {
	op := a.videoImage
	expected := "GetAsset"
	if op.source != "" {
		expected = "CreateAsset"
	}
	if a.project != "" {
		op.fields["ProjectName"] = a.project
	}
	body, ok := descriptor["body"].(map[string]any)
	if !ok || a.protocol != string(dto.AssetUpstreamProtocolJDCloud) || action != expected ||
		descriptor["method"] != http.MethodPost || descriptor["path"] != "/v1/asset/"+expected+"?provider="+a.queryProvider ||
		!reflect.DeepEqual(body, op.fields) {
		return errors.New("invalid video image operation")
	}
	if expected == "CreateAsset" {
		if !op.expiresAt.IsZero() && int64(time.Until(op.expiresAt)/time.Second) < op.minimumTTL {
			return errors.New("insufficient hosted image lifetime")
		}
		body["URL"] = op.source
	}
	return nil
}
