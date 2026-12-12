package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"gorm.io/gorm"
)

// Switch the stored spelling of the same RY tenant in the plugin publication
// transaction. Never change scope identity, default groups or unrelated settings.
func migrateJDAssetProtocol(tx *gorm.DB, channel *Channel, settings seedanceChannelConfigurationInput, target *jsplugin.SeedanceChannelConfiguration) error {
	if settings.VideoUpstreamProtocol != string(dto.VideoUpstreamProtocolJDCloudModelArkV3) {
		return nil
	}
	const current = string(dto.AssetUpstreamProtocolJDCloud)
	const legacy = string(dto.AssetUpstreamProtocolJDCloudRY)
	var protocol string
	switch {
	case settings.AssetUpstreamProtocol == legacy && target.Asset(current) != nil && target.Asset(legacy) == nil:
		if settings.AssetProvider != "" && settings.AssetProvider != "ry" {
			return errors.New("inconsistent JD RY asset provider")
		}
		protocol = current
	case settings.AssetUpstreamProtocol == current && settings.AssetProvider == "ry" && target.Asset(legacy) != nil && target.Asset(current) == nil:
		protocol = legacy
	default:
		// Activation validation rejects non-RY channels on RY-only plugins.
		return nil
	}
	var fields map[string]common.RawMessage
	if err := common.UnmarshalJsonStr(channel.OtherSettings, &fields); err != nil {
		return err
	}
	raw, err := common.Marshal(protocol)
	if err != nil {
		return err
	}
	fields["asset_upstream_protocol"] = raw
	if protocol == current {
		fields["asset_provider"] = common.RawMessage(`"ry"`)
	} else {
		delete(fields, "asset_provider")
	}
	encoded, err := common.Marshal(fields)
	if err != nil {
		return err
	}
	result := tx.Model(&Channel{}).Where("id = ? AND settings = ?", channel.Id, channel.OtherSettings).UpdateColumn("settings", string(encoded))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("JD asset settings changed during plugin activation")
	}
	channel.OtherSettings = string(encoded)
	return nil
}
