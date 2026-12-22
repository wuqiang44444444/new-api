package model

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// One durable fence per destination. A missing result after dispatch is not
// permission to POST again, even if a different page or node initiates a save.
type SeedanceGroupDispatch struct {
	Target          string `gorm:"primaryKey;size:64"`
	Nonce           string `gorm:"size:36"`
	Proof           string `gorm:"size:64"`
	Operation       string `gorm:"size:64"`
	ProviderGroupID string `gorm:"type:text"`
	CreatedAt       int64
}
type SeedanceSaveReceipt struct {
	Operation   string `gorm:"primaryKey;size:64"`
	Fingerprint string `gorm:"size:64"`
	ChannelID   int
	CreatedAt   int64
}
type SeedanceSave struct {
	assetRevision        string
	PendingOperation     string
	dispatchNonce        string
	dispatchKey          string
	Revision             string
	Scope                string
	GroupID              string
	Receipt              SeedanceSaveReceipt
	Credential           *ChannelAssetCredential
	ResolvedCredential   *ChannelAssetCredential
	PendingConfiguration *jsplugin.SeedanceChannelConfiguration
	Version              string
	Authorize            func() bool
}

var ErrSeedanceSaveConflict = errors.New("Seedance configuration changed, reload before saving")
var ErrSeedanceGroupUnconfirmed = errors.New("default group result unconfirmed, configuration not saved")

func SeedanceDigest(values ...string) string {
	data, _ := common.Marshal(values)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
func SeedanceWriteFingerprint(parts ...string) string {
	mac := hmac.New(sha256.New, []byte(common.CryptoSecret))
	_, _ = mac.Write([]byte(SeedanceDigest(parts...)))
	return fmt.Sprintf("%x", mac.Sum(nil))
}

// SeedanceSaveRevision covers channel configuration and excludes live counters.
func (ch *Channel) SeedanceSaveRevision() string {
	return SeedanceWriteFingerprint(ChannelAlertRevision(ch), ch.Name, ch.Group, fmt.Sprint(ch.Status), stringPointerValue(ch.Tag), stringPointerValue(ch.Remark), stringPointerValue(ch.TestModel), stringPointerValue(ch.StatusCodeMapping), fmt.Sprint(ch.GetAutoBan()), ch.ReviewStatus)
}

func (p *SeedanceSave) Result() (int, error) {
	var record SeedanceSaveReceipt
	res := DB.Where("operation = ?", p.Receipt.Operation).Limit(1).Find(&record)
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, nil
	}
	if p.Receipt.Fingerprint != record.Fingerprint {
		return 0, ErrSeedanceSaveConflict
	}
	return record.ChannelID, nil
}
func (ch *Channel) PreflightSeedanceSave(db *gorm.DB, original *Channel, unchanged, replacing bool, assetKey string) error {
	p := ch.SeedanceSave
	if ch.Status == 0 {
		ch.Status = common.ChannelStatusEnabled
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if original != nil {
			current, err := lockChannelForMutation(tx, ch.Id)
			if err != nil {
				return err
			}
			p.Revision = original.SeedanceSaveRevision()
			if current.SeedanceSaveRevision() != p.Revision {
				return ErrSeedanceSaveConflict
			}
			if err := validateChannelAssetTenantMutation(tx, current, ch, p.Credential, unchanged, replacing); err != nil {
				return err
			}
			p.Scope, err = getChannelAssetScopeIdentity(tx, ch.Id)
			if err != nil && !errors.Is(err, errChannelAssetScopeIdentityMissing) {
				return err
			}
			if assetKey != "" && p.Credential == nil {
				p.assetRevision = ChannelAlertRevisionWithAssetKey(original, assetKey)
				if err := p.check(tx, current); err != nil {
					return err
				}
			}
			if !replacing {
				existing, err := getChannelDefaultAssetGroup(tx, ch.Id)
				if err != nil {
					return err
				}
				if existing != nil {
					p.GroupID = existing.ProviderGroupID
				}
			}
		}
		if p.PendingConfiguration != nil {
			if err := validateSeedanceChannelConfiguration(tx, ch, p.PendingConfiguration); err != nil {
				return err
			}
		}
		return ValidateSeedanceChannelModelUniqueness(tx, ch)
	})
}

func (p *SeedanceSave) check(tx *gorm.DB, original *Channel) error {
	if p == nil {
		return nil
	}
	if p.Authorize != nil && !p.Authorize() {
		return ErrSeedanceSaveConflict
	}
	if original == nil {
		return nil
	}
	identity, err := getChannelAssetScopeIdentity(tx, original.Id)
	if err != nil && !errors.Is(err, errChannelAssetScopeIdentityMissing) {
		return err
	}
	if p.assetRevision != "" {
		credential, err := getChannelAssetCredential(tx, original.Id)
		if err != nil {
			return err
		}
		if credential == nil || ChannelAlertRevisionWithAssetKey(original, credential.AccessKeyID+"|"+credential.SecretAccessKey) != p.assetRevision {
			return ErrSeedanceSaveConflict
		}
	}
	if identity != p.Scope || original.SeedanceSaveRevision() != p.Revision {
		return ErrSeedanceSaveConflict
	}
	return nil
}

func (ch *Channel) commitSeedanceSave(tx *gorm.DB) error {
	p := ch.SeedanceSave
	if p == nil {
		return nil
	}
	if ch.Type != constant.ChannelTypeSeedanceLink || ch.Id <= 0 {
		return ErrSeedanceSaveConflict
	}
	if err := p.check(tx, nil); err != nil {
		return err
	}
	if p.GroupID != "" {
		binding, err := getChannelDefaultAssetGroup(tx, ch.Id)
		if err != nil {
			return err
		}
		if binding == nil {
			if err := ch.checkDefaultGroupOwnership(tx, p.GroupID); err != nil {
				return err
			}
			if err := tx.Session(&gorm.Session{Logger: tx.Logger.LogMode(logger.Silent)}).Create(&ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: p.GroupID}).Error; err != nil {
				return err
			}
		} else if binding.ProviderGroupID != p.GroupID {
			return ErrSeedanceSaveConflict
		}
	}
	p.Receipt.ChannelID = ch.Id
	return tx.Create(&p.Receipt).Error
}

// A pending destination cannot be bypassed by changing credentials. A
// confirmed result can only be reused with the same credentials and epoch.
func (p *SeedanceSave) Claim(conn *gorm.DB, target, proof string) (string, error) {
	p.dispatchKey = SeedanceDigest(target, proof, p.Scope)
	p.dispatchNonce = uuid.NewString()
	op := SeedanceGroupDispatch{Target: target, Operation: p.Receipt.Operation, Proof: proof, Nonce: p.dispatchNonce}
	db := conn.Session(&gorm.Session{Logger: conn.Logger.LogMode(logger.Silent)})
	var id string
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&op).Error; err != nil {
			return err
		}
		var current SeedanceGroupDispatch
		if err := lockForUpdate(tx).Where("target = ?", target).Take(&current).Error; err != nil {
			return err
		}
		if current.Nonce != op.Nonce {
			p.PendingOperation = current.Operation
			return ErrSeedanceGroupUnconfirmed
		}
		var confirmed SeedanceGroupDispatch
		res := lockForUpdate(tx).Where("target = ?", p.dispatchKey).Limit(1).Find(&confirmed)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		if confirmed.Proof != proof || confirmed.ProviderGroupID == "" {
			return ErrSeedanceSaveConflict
		}
		id = confirmed.ProviderGroupID
		return tx.Delete(&op).Error
	})
	return id, err
}

func (p *SeedanceSave) CompleteDispatch(conn *gorm.DB, target, id string, rejected bool) error {
	db := conn.WithContext(context.WithoutCancel(conn.Statement.Context)).Session(&gorm.Session{Logger: conn.Logger.LogMode(logger.Silent)}).Where("target = ? AND nonce = ? AND provider_group_id = ?", target, p.dispatchNonce, "")
	if rejected {
		return db.Delete(&SeedanceGroupDispatch{}).Error
	}
	if strings.TrimSpace(id) == "" {
		return ErrSeedanceGroupUnconfirmed
	}
	result := db.Model(&SeedanceGroupDispatch{}).Updates(map[string]any{"target": p.dispatchKey, "provider_group_id": id})
	if result.Error != nil || result.RowsAffected != 1 {
		return ErrSeedanceGroupUnconfirmed
	}
	return nil
}

// A complete authenticated search is independent evidence for this account.
func (p *SeedanceSave) ConfirmFound(conn *gorm.DB, target, proof, id string) error {
	key := SeedanceDigest(target, proof, p.Scope)
	result := conn.Session(&gorm.Session{Logger: conn.Logger.LogMode(logger.Silent)}).Model(&SeedanceGroupDispatch{}).Where("target = ? AND proof = ? AND provider_group_id = ?", target, proof, "").Updates(map[string]any{"target": key, "provider_group_id": id})
	if result.RowsAffected == 1 {
		p.dispatchKey = key
	}
	return result.Error
}

func SeedanceGroupProtocol(config *jsplugin.SeedanceChannelConfiguration, settings dto.ChannelOtherSettings) string {
	if config == nil {
		return ""
	}
	asset := string(settings.AssetUpstreamProtocol)
	if decl := config.Asset(asset); decl != nil && decl.GroupPolicy == "default_fallback" {
		return asset
	}
	return config.VideoImageAssetProtocol(string(settings.VideoUpstreamProtocol))
}

func SeedanceActivationCandidates(ids []int, tag string) ([]Channel, error) {
	var channels []Channel
	q := DB.Where("type IN ?", typedStandardVideoChannelTypes)
	if tag != "" {
		q = q.Where("tag = ?", tag)
	} else {
		q = q.Where("id IN ?", ids)
	}
	err := q.Find(&channels).Error
	return channels, err
}

func commitSeedanceActivation(tx *gorm.DB, ch *Channel, audit []ChannelStatusAudit) error {
	if len(audit) == 0 || audit[0].SeedanceSaves == nil {
		return nil
	}
	p := audit[0].SeedanceSaves[ch.Id]
	if ch.Type != constant.ChannelTypeSeedanceLink || ch.Status == common.ChannelStatusEnabled {
		return nil
	}
	if p == nil {
		return ErrSeedanceSaveConflict
	}
	if err := p.check(tx, ch); err != nil {
		return err
	}
	ch.SeedanceSave = p
	if err := validateSeedancePublishedChannelConfiguration(tx, ch); err != nil {
		return err
	}
	return ch.commitSeedanceSave(tx)
}
