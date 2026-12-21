package seedance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/seedance/assets"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/errgroup"
)

type videoImage struct {
	source, placeholder, reference string
	id, operation                  string
	expiresAt                      time.Time
	positions                      []int
}

const (
	videoImageParallelism = 3
	videoImageWaveBudget  = 25 * time.Second
	videoImageSetupBudget = 5 * time.Second
	videoImageMaxWaves    = 3
)

func videoImagePreparationBudget(sources int) time.Duration {
	waves := 1 + (sources-1)/videoImageParallelism
	return videoImageSetupBudget + time.Duration(min(waves, videoImageMaxWaves))*videoImageWaveBudget
}

// The host checks the complete plugin body against this copy (including every
// role and position). The original request remains the pricing input.
func videoImagePlaceholders(c *gin.Context, provider, original *dto.ModelArkVideoCreateRequest) (*dto.ModelArkVideoCreateRequest, []*videoImage, error) {
	result := *provider
	result.Content = append([]dto.ModelArkVideoContent(nil), provider.Content...)
	seen := map[string]*videoImage{}
	var images []*videoImage
	for i, item := range original.Content {
		if item.Type != "image_url" || item.ImageURL == nil {
			continue
		}
		key := item.ImageURL.URL
		ref := strings.TrimSpace(key)
		hosted := strings.HasPrefix(ref, "asset://"+model.FunCloudHostedAssetIDPrefix)
		if hosted {
			key = ref
		} else if len(ref) < 8 || !strings.EqualFold(ref[:8], "https://") {
			continue
		}
		image := seen[key]
		if image == nil {
			image = &videoImage{source: key, placeholder: "https://video-image.invalid/" + uuid.NewString()}
			if hosted {
				image.source, image.expiresAt = service.HostedVideoImageSource(c, ref)
				if image.source == "" || image.expiresAt.IsZero() {
					return nil, nil, errors.New("hosted video image is unavailable")
				}
			}
			seen[key] = image
			images = append(images, image)
		}
		image.positions = append(image.positions, i)
		result.Content[i].ImageURL = &dto.VideoMediaURL{URL: image.placeholder}
	}
	return &result, images, nil
}

// PrepareVideoImages is the only remote image preparation step. It runs after
// pricing, before any video attempt, and never reselects a channel or plugin.
func PrepareVideoImages(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.TaskAdaptor) (failure *dto.TaskError) {
	a, ok := adaptor.(*TaskAdaptor)
	if !ok {
		return nil
	}
	configuration, err := PinnedSeedanceConfiguration(c)
	if err != nil {
		return localVideoImageFailure(c.Request.Context(), "plugin_configuration_unavailable", http.StatusServiceUnavailable, "internal_error")
	}
	protocol := configuration.VideoImageAssetProtocol(string(a.protocol))
	if protocol == "" {
		return nil
	}
	conversion, err := a.ensureSeedanceCreateConversion(c, info)
	if err != nil {
		return localVideoImageFailure(c.Request.Context(), "image_conversion_failed", http.StatusBadRequest, "invalid_video_parameter")
	}
	images := conversion.images
	if len(images) == 0 {
		return nil
	}
	var outgoing imageClient
	start := time.Now()
	budget := videoImagePreparationBudget(len(images))
	ctx, cancel := context.WithTimeout(c.Request.Context(), budget)
	defer cancel()
	defer func() {
		var items int
		for _, img := range images {
			items += len(img.positions)
		}
		outcome := "ready"
		if err := ctx.Err(); err != nil {
			failure = imageFailure(http.StatusGatewayTimeout, "upstream_unavailable")
			outcome = "cancelled"
			if errors.Is(err, context.DeadlineExceeded) {
				outcome = "timeout"
			}
			clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "video_image_preparation", Reason: outcome})
		} else if failure != nil {
			outcome = failure.Code
		}
		logger.LogInfo(c, fmt.Sprintf("video image preparation items=%d sources=%d creates=%d queries=%d budget_ms=%d elapsed_ms=%d outcome=%s", items, len(images), outgoing.creates.Load(), outgoing.queries.Load(), budget.Milliseconds(), time.Since(start).Milliseconds(), outcome))
	}()
	settings := info.ChannelOtherSettings
	if settings.AssetMinURLTTLSeconds <= 0 || strings.TrimSpace(settings.AssetProvider) == "" || a.apiKey == "" {
		return localVideoImageFailure(ctx, "invalid_asset_configuration", http.StatusServiceUnavailable, "internal_error")
	}
	selected := model.Channel{Id: info.ChannelId, Type: info.ChannelType, BaseURL: &a.baseURL, Key: a.apiKey}
	selected.SetOtherSettings(settings)
	record, err := selected.DefaultAssetGroup(ctx)
	if ctx.Err() != nil {
		return imageFailure(http.StatusGatewayTimeout, "upstream_unavailable")
	}
	if err != nil {
		return localVideoImageFailure(ctx, "default_asset_group_lookup_failed", http.StatusServiceUnavailable, "internal_error")
	}
	if record == nil || strings.TrimSpace(record.ProviderGroupID) == "" {
		return localVideoImageFailure(ctx, "default_asset_group_not_configured", http.StatusConflict, "conflict")
	}
	for _, img := range images {
		if img.expiresAt.IsZero() {
			if err := service.ValidateVideoImageSource(ctx, img.source); err != nil {
				return imageFailure(http.StatusBadRequest, "invalid_video_parameter")
			}
		} else if int64(time.Until(img.expiresAt)/time.Second) < settings.AssetMinURLTTLSeconds {
			return localVideoImageFailure(ctx, "insufficient_source_ttl", http.StatusServiceUnavailable, "internal_error")
		}
	}
	fundingError := service.CheckVideoImageFunding(ctx, info)
	if ctx.Err() != nil {
		return imageFailure(http.StatusGatewayTimeout, "upstream_unavailable")
	}
	if fundingError != nil {
		fundingError.NoRetry = true
		return fundingError
	}
	client, err := service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if err != nil || client == nil {
		return localVideoImageFailure(ctx, "asset_client_unavailable", http.StatusServiceUnavailable, "internal_error")
	}
	direct := *client
	direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	outgoing.Client = &direct
	adapter, err := assets.NewPluginAssetAdapter(conversion.plugin, configuration.Asset(protocol),
		dto.AssetUpstreamProtocol(protocol), a.baseURL, a.apiKey, assets.AssetLocation{
			Provider: settings.AssetProvider, Project: settings.AssetProviderProject, Region: settings.AssetRegion,
		}, &outgoing)
	if err != nil {
		return localVideoImageFailure(ctx, "asset_adapter_unavailable", http.StatusServiceUnavailable, "internal_error")
	}
	err = prepareVideoImageBatch(ctx, images, adapter, record.ProviderGroupID, settings.AssetMinURLTTLSeconds)
	private := []string{record.ProviderGroupID, settings.AssetProviderProject, a.apiKey, settings.AssetProvider}
	for _, img := range images {
		private = append(private, img.id)
	}
	if err != nil {
		return videoImageFailure(c, info, err, private)
	}
	if err = conversion.applyVideoImageReferences(ctx); err != nil {
		return localVideoImageFailure(ctx, "invalid_image_replacement", http.StatusBadGateway, "upstream_unavailable")
	}
	c.Set(videoImagePrivateKey, private)
	return nil
}

func prepareVideoImageBatch(ctx context.Context, images []*videoImage, adapter *assets.PluginAssetAdapter, group string, ttl int64) error {
	workers, workCtx := errgroup.WithContext(ctx)
	workers.SetLimit(videoImageParallelism)
	for _, img := range images {
		if workCtx.Err() != nil {
			break
		}
		workers.Go(func() error {
			err := img.prepare(workCtx, adapter, group, ttl)
			if err != nil {
				return &imageOperationFailure{img.operation, err}
			}
			return nil
		})
	}
	if err := workers.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}

// The validated ModelArk body includes only whole-string placeholders in
// image_url.url slots. Replace them in one pass without re-encoding extensions.
func (conversion *seedancePluginCreateConversion) applyVideoImageReferences(ctx context.Context) error {
	slots := make(map[int]*videoImage)
	for _, img := range conversion.images {
		if img.reference == "" || len(img.positions) == 0 {
			return errVideoImageInvalid
		}
		for _, position := range img.positions {
			if slots[position] != nil {
				return errVideoImageInvalid
			}
			slots[position] = img
		}
	}
	var body bytes.Buffer
	offset := 0
	for index, item := range gjson.GetBytes(conversion.body, "content").Array() {
		img := slots[index]
		if img == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		marker := item.Get("image_url.url")
		if item.Get("type").Str != "image_url" || marker.Str != img.placeholder || marker.Index <= offset {
			return errVideoImageInvalid
		}
		replacement, err := common.Marshal(img.reference)
		if err != nil {
			return err
		}
		body.Write(conversion.body[offset:marker.Index])
		body.Write(replacement)
		offset = marker.Index + len(marker.Raw)
		delete(slots, index)
	}
	if len(slots) != 0 {
		return errVideoImageInvalid
	}
	body.Write(conversion.body[offset:])
	if err := ctx.Err(); err != nil {
		return err
	}
	conversion.body, conversion.images = body.Bytes(), nil
	return nil
}

func localVideoImageFailure(ctx context.Context, reason string, status int, code string) *dto.TaskError {
	if ctx.Err() == nil {
		clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "video_image_preparation", Reason: reason, PublicCode: code})
	}
	return imageFailure(status, code)
}

func imageFailure(status int, code string) *dto.TaskError {
	failure := service.TaskErrorWrapperLocal(errors.New("Video image preparation failed"), code, status)
	failure.NoRetry = true
	return failure
}

var errVideoImageInvalid = errors.New("untrusted video image result")

func (img *videoImage) prepare(ctx context.Context, adapter *assets.PluginAssetAdapter, group string, ttl int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	img.operation = "create_asset"
	created, err := adapter.CreateVideoImage(ctx, group, img.source, img.expiresAt, ttl)
	if err != nil {
		return err
	}
	id := created.ResourceID
	img.id = id
	if created.ErrorCode != "" || created.ErrorMessage != "" || strings.TrimSpace(id) == "" {
		return errVideoImageInvalid
	}
	if created.Status != "processing" && created.Status != "active" {
		return errVideoImageInvalid
	}
	for ctx.Err() == nil {
		img.operation = "get_asset"
		result, err := adapter.GetVideoImage(ctx, id)
		if err != nil {
			diagnostic, _ := assets.UpstreamDiagnosticFields(err)
			switch diagnostic.Class {
			case assets.AssetClassConnect, assets.AssetClassReset, assets.AssetClassTimeout, assets.AssetClassTransport:
			default:
				return err
			}
		} else {
			if result.ResourceID != id {
				return errVideoImageInvalid
			}
			if result.ErrorCode != "" || result.ErrorMessage != "" {
				return errVideoImageInvalid
			}
			switch result.Status {
			case "active":
				if result.ReferenceType != "asset_uri_id" || result.ReferenceValue != id {
					return errVideoImageInvalid
				}
				img.reference = "asset://" + id
				return nil
			case "processing":
				if result.ReferenceValue != "" || result.ReferenceType != "" {
					return errVideoImageInvalid
				}
			default:
				return errVideoImageInvalid
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return ctx.Err()
}

// Only this exact line, provider model and media shape have direct URL evidence.
// The conversion stores no image work for direct inputs, so preparation cannot
// switch delivery modes or leave an unresolved placeholder.
func directJDReferencePair(info *relaycommon.RelayInfo, upstream string, req *dto.ModelArkVideoCreateRequest) bool {
	if info == nil || info.ChannelMeta == nil || info.ChannelOtherSettings.AssetProvider != "tdapi" || upstream != "sdan-2.5-tdapi" {
		return false
	}
	n := 0
	for _, item := range req.Content {
		if item.Type == "text" {
			continue
		}
		if item.Type != "image_url" || item.Role == nil || *item.Role != "reference_image" || item.ImageURL == nil || !strings.HasPrefix(item.ImageURL.URL, "https://") {
			return false
		}
		n++
	}
	return n == 2
}
