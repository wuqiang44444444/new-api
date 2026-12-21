package assets

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

var ErrGroupExists = errors.New("provider group exists without an ID")

func (a *PluginAssetAdapter) CreateManagementGroup(ctx context.Context, name string) (GroupResult, error) {
	copy := *a
	copy.managementGroup = name
	return copy.CreateGroup(ctx, GroupRequest{Name: name, GroupType: "AIGC"})
}

// Only the administrative request may interpret a typed duplicate. Do not
// classify HTTP status or vendor prose as evidence for an existing group.
func existingManagementGroup(protocol, name string, status int, body []byte) (string, bool) {
	if status != 200 && status != 409 && status != 400 {
		return "", false
	}
	var envelope struct {
		Code             string
		ResponseMetadata struct{ Error struct{ Code string } }
		Result           struct{ ID, GroupID, Name, GroupType string }
		Data             struct{ GroupID, GroupName string }
	}
	if common.Unmarshal(body, &envelope) != nil {
		return "", false
	}
	var id, actual, code string
	switch dto.AssetUpstreamProtocol(protocol) {
	case dto.AssetUpstreamProtocolJDCloud, dto.AssetUpstreamProtocolVolcengineAction, dto.AssetUpstreamProtocolBytePlusAction:
		code = envelope.ResponseMetadata.Error.Code
		id, actual = envelope.Result.ID, envelope.Result.Name
		if id != "" && envelope.Result.GroupID != "" && id != envelope.Result.GroupID {
			id = ""
			actual = "conflicting group IDs"
		}
		if id == "" {
			id = envelope.Result.GroupID
		}
		if envelope.Result.GroupType != "" && envelope.Result.GroupType != "AIGC" {
			return "", false
		}
	case dto.AssetUpstreamProtocolFunCloudMaterial:
		code, id, actual = envelope.Code, envelope.Data.GroupID, envelope.Data.GroupName
	default:
		return "", false
	}
	if code != "AssetGroupAlreadyExists" && code != "AssetGroupAlreadyExist" {
		return "", false
	}
	if actual != "" && actual != name || strings.TrimSpace(id) == "" || strings.ContainsAny(id, "\r\n") {
		return "", true
	}
	return id, true
}

// Unknown transport and conflict responses may follow an accepted POST.
// Only authenticated protocol rejections release a management dispatch.
func (a *PluginAssetAdapter) IsDefinitiveManagementGroupRejection(err error) bool {
	var status *upstreamHTTPError
	if errors.As(err, &status) {
		return status.StatusCode == http.StatusUnauthorized || status.StatusCode == http.StatusForbidden
	}
	var app *upstreamApplicationError
	return a.protocol == string(dto.AssetUpstreamProtocolFunCloudMaterial) && errors.As(err, &app) && app.definitive
}
