package model

import (
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// updateChannelsAndAbilitiesByTag keeps channel changes and Ability rows in
// one transaction for bulk model, mapping, and group edits.
func updateChannelsAndAbilitiesByTag(tag, updatedTag string, updateData Channel, actorID int, saves ...map[int]*SeedanceSave) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if len(saves) > 0 && saves[0] != nil {
			var originals []Channel
			if err := lockForUpdate(tx).Where("tag = ? AND type = ?", tag, constant.ChannelTypeSeedanceLink).Order("id").Find(&originals).Error; err != nil {
				return err
			}
			if len(originals) != len(saves[0]) {
				return ErrSeedanceSaveConflict
			}
			for i := range originals {
				p := saves[0][originals[i].Id]
				if p == nil {
					return ErrSeedanceSaveConflict
				}
				if err := p.check(tx, &originals[i]); err != nil {
					return err
				}
			}
		}
		if err := tx.Model(&Channel{}).Where("tag = ?", tag).Updates(updateData).Error; err != nil {
			return err
		}
		var channels []Channel
		if err := tx.Where("tag = ?", updatedTag).Find(&channels).Error; err != nil {
			return err
		}
		for i := range channels {
			if channels[i].Type == constant.ChannelTypeSeedanceLink {
				if len(saves) > 0 && saves[0] != nil {
					channels[i].SeedanceSave = saves[0][channels[i].Id]
					if channels[i].SeedanceSave == nil && tag == updatedTag {
						return ErrSeedanceSaveConflict
					}
					if err := channels[i].commitSeedanceSave(tx); err != nil {
						return err
					}
				}
				settings, err := parsedChannelOtherSettings(&channels[i])
				if err != nil {
					return err
				}
				if err := validateSeedanceChannelSettingsTx(tx, &channels[i], &settings); err != nil {
					return err
				}
			}
			if err := channels[i].UpdateAbilitiesWithActor(tx, actorID); err != nil {
				return err
			}
		}
		return nil
	})
}
