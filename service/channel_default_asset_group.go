package service

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	assetadapter "github.com/QuantumNous/new-api/relay/channel/task/seedance/assets"
)

const DefaultAssetGroupName = "aigctokenaigeneraltokenai"

const (
	defaultAssetGroupPageSize = 100
	defaultAssetGroupMaxPages = 100
)

type ChannelDefaultAssetGroupStatus struct {
	Supported  bool   `json:"supported"`
	Configured bool   `json:"configured"`
	Name       string `json:"name"`
}

func GetChannelDefaultAssetGroupStatus(channel *model.Channel) (ChannelDefaultAssetGroupStatus, error) {
	status := ChannelDefaultAssetGroupStatus{Name: DefaultAssetGroupName}
	if channel == nil || channel.Type != constant.ChannelTypeSeedanceLink {
		return status, ErrAssetUpstreamUnavailable
	}
	adapter, err := seedanceAssetAdapterWithRevision(channel, 0, "", nil, true)
	if err == ErrAssetLibraryUnsupported {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	policy, err := seedanceAssetGroupPolicy(adapter)
	if err != nil {
		return status, err
	}
	if policy != dto.GeneralAssetGroupPolicyDefaultFallback {
		return status, nil
	}
	if _, ok := adapter.(assetadapter.GroupAdapter); !ok {
		return status, nil
	}
	status.Supported = true
	record, err := channel.DefaultAssetGroup(context.Background())
	if err != nil {
		return status, err
	}
	status.Configured = record != nil && strings.TrimSpace(record.ProviderGroupID) != ""
	return status, nil
}

func findDefaultAssetGroup(ctx context.Context, channel *model.Channel, adapter assetadapter.GroupAdapter) (string, error) {
	startedAt := time.Now()
	search, canSearch := adapter.(assetadapter.GroupSearchAdapter)
	if declared, ok := adapter.(interface{ CanSearchGroups() bool }); ok {
		canSearch = canSearch && declared.CanSearchGroups()
	}
	match := ""
	if canSearch {
		seen := 0
		for page := 1; page <= defaultAssetGroupMaxPages; page++ {
			items, total, err := search.ListGroups(ctx, assetadapter.GroupListRequest{
				GroupType: "AIGC",
				Name:      DefaultAssetGroupName,
				Page:      page,
				PageSize:  defaultAssetGroupPageSize,
			})
			if err != nil {
				return "", normalizeAssetAdapterError(ctx, "default_asset_group", "", channel, time.Since(startedAt), err)
			}
			for _, item := range items {
				name := item.Name
				if strings.TrimSpace(name) == "" {
					return "", ErrAssetUpstreamError
				}
				if name == DefaultAssetGroupName {
					if strings.TrimSpace(item.ResourceID) == "" {
						return "", ErrAssetUpstreamError
					}
					if match == "" {
						match = item.ResourceID
					}
				}
			}
			seen += len(items)
			if total < seen {
				return "", ErrAssetUpstreamError
			}
			if seen >= total {
				break
			}
			if len(items) == 0 || len(items) < defaultAssetGroupPageSize {
				return "", ErrAssetUpstreamError
			}
			if page == defaultAssetGroupMaxPages {
				return "", ErrAssetUpstreamError
			}
		}
	}

	if match != "" {
		return match, nil
	}
	return "", nil
}
