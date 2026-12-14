package model

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// ErrLinkPluginReadUnavailable distinguishes a failed database observation from
// a missing artifact. Never propagate driver details into task diagnostics.
var ErrLinkPluginReadUnavailable = errors.New("plugin storage unavailable")

func linkPluginReadError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return gorm.ErrRecordNotFound
	}
	return ErrLinkPluginReadUnavailable
}

// GetLinkPluginMetadata selects the committed active version for publication
// or an exact version for history, including disabled versions.
func GetLinkPluginMetadata(key, version string) (*TaskPlugin, error) {
	filter := TaskPlugin{Key: key, Version: version, Active: version == ""}
	var row TaskPlugin
	if err := DB.Omit("source", "icon").Where(&filter).First(&row).Error; err != nil {
		return nil, linkPluginReadError(err)
	}
	// A case-insensitive database comparison must not redirect a frozen pin.
	if row.Key != key || row.Version == "" || (version != "" && row.Version != version) {
		return nil, errors.New("plugin identity mismatch")
	}
	return &row, nil
}

// LinkPluginSource loads only the immutable artifact selected by the snapshot.
// A deleted row must never be replaced with the current active version.
func (row *TaskPlugin) LinkPluginSource(publishing bool) (string, error) {
	source := string(row.Source)
	if source == "" {
		if row.Id == 0 {
			return "", errors.New("missing plugin artifact id")
		}
		filter := TaskPlugin{Id: row.Id, Key: row.Key, Version: row.Version}
		if publishing {
			// A concurrent disable or promotion must not republish this snapshot.
			filter.Active, filter.Enabled = true, true
		}
		var artifact TaskPlugin
		if err := DB.Select("source", "source_hash").Where(&filter).Take(&artifact).Error; err != nil {
			return "", linkPluginReadError(err)
		}
		if artifact.SourceHash != row.SourceHash {
			return "", errors.New("plugin digest changed during load")
		}
		source = string(artifact.Source)
	}
	if row.SourceHash != "" && fmt.Sprintf("%x", sha256.Sum256([]byte(source))) != row.SourceHash {
		return "", errors.New("plugin source digest mismatch")
	}
	return source, nil
}

// SeedancePluginAdmits checks a published row without reading its source.
// A stale node must stop admitting new operations after disable or rollback.
func SeedancePluginAdmits(id int64, version string) bool {
	var row TaskPlugin
	return DB.Select("id").Where(&TaskPlugin{
		Id: id, Key: seedanceExtensionPluginKey, Version: version, Active: true, Enabled: true,
	}).Take(&row).Error == nil
}
