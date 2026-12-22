package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

// 账单报表的维护控制、来源缺口登记与操作审计（ADR-0028）。日报、用量和月报
// 共用这里的维护状态与客户月来源缺口；系统不保存正式月账单版本。

// 来源覆盖状态。complete 只用于经确认的全站自然月范围。
type BillingStatementRetentionStatus string

const (
	BillingStatementRetentionPartial  BillingStatementRetentionStatus = "partial"
	BillingStatementRetentionComplete BillingStatementRetentionStatus = "complete"
)

var (
	ErrBillingStatementMaintenanceActive error = common.NewMessage("Billing records are under maintenance. Try again when maintenance ends.")
	ErrBillingStatementVersionTopology         = errors.New("billing report maintenance requires the same-database topology (LOG_DB == DB)")
	ErrBillingStatementVersionConflict         = errors.New("billing report state conflict")
	ErrBillingStatementSourceIncomplete        = errors.New("billing report source is not verified complete")
)

// BillingStatementAudit 账单维护操作审计：只追加，不更新不删除。
type BillingStatementAudit struct {
	ID             int64  `json:"id" gorm:"primary_key"`
	Action         string `json:"action" gorm:"type:varchar(32);index"`
	ActorId        int    `json:"actor_id" gorm:"index"`
	IdempotencyKey string `json:"idempotency_key" gorm:"type:varchar(64);index"`
	Reason         string `json:"reason" gorm:"type:text"`
	Result         string `json:"result" gorm:"type:text"`
	CreatedAt      int64  `json:"created_at" gorm:"bigint;index"`
}

func (BillingStatementAudit) TableName() string { return "billing_statement_audits" }

// BillingStatementRetention 记录归档或保留期造成的历史来源缺口。
type BillingStatementRetention struct {
	ID          int64                           `json:"id" gorm:"primary_key"`
	UserId      int                             `json:"user_id" gorm:"uniqueIndex:uidx_bsret_user_period,priority:1"`
	PeriodStart int64                           `json:"period_start" gorm:"bigint;uniqueIndex:uidx_bsret_user_period,priority:2"`
	Status      BillingStatementRetentionStatus `json:"status" gorm:"type:varchar(16);index"`
	Detail      BillingStatementJSON            `json:"-"`
	UpdatedAt   int64                           `json:"updated_at" gorm:"bigint"`
}

func (BillingStatementRetention) TableName() string { return "billing_statement_retentions" }

const (
	billingStatementSourceLogsCleaned    = "source logs cleaned"
	billingStatementSourceLogWriteFailed = "source log write failed; verification required"
)

// BillingStatementMaintenance 维护控制记录：固定单行（ID=1），维护期间暂停报表写入。
type BillingStatementMaintenance struct {
	ID         int64  `json:"id" gorm:"primary_key"`
	Enabled    bool   `json:"enabled"`
	Generation int64  `json:"generation" gorm:"bigint"`
	Reason     string `json:"reason" gorm:"type:text"`
	UpdatedAt  int64  `json:"updated_at" gorm:"bigint"`
}

func (BillingStatementMaintenance) TableName() string { return "billing_statement_maintenance" }

const billingStatementMaintenanceRowID = 1

func nowSeconds() int64 { return time.Now().Unix() }

// Startup only provisions live controls. Legacy evidence stays in place.
func migrateBillingEvidenceDB() error {
	if err := DB.AutoMigrate(&BillingStatementAudit{}, &BillingStatementRetention{}, &BillingStatementMaintenance{}); err != nil {
		return err
	}
	return ensureBillingStatementMaintenanceRow(context.Background())
}

// ensureBillingStatementMaintenanceRow 幂等创建维护控制行。
func ensureBillingStatementMaintenanceRow(ctx context.Context) error {
	var count int64
	if err := DB.WithContext(ctx).Model(&BillingStatementMaintenance{}).Where("id = ?", billingStatementMaintenanceRowID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	return DB.WithContext(ctx).Create(&BillingStatementMaintenance{
		ID: billingStatementMaintenanceRowID, Enabled: false, Generation: 1, UpdatedAt: nowSeconds(),
	}).Error
}

// BillingStatementVersionTopologyOK 报告当前是否为同库部署（LOG_DB == DB）。
// 既有维护记录与日志是否在同一数据库。
func BillingStatementVersionTopologyOK() bool { return LOG_DB == DB }

// lockBillingStatementMaintenanceTx 在事务内锁定维护控制行（固定主键），供报表写入与离线维护共用。
func lockBillingStatementMaintenanceTx(ctx context.Context, tx *gorm.DB) (*BillingStatementMaintenance, error) {
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if err := tx.WithContext(ctx).Model(&BillingStatementMaintenance{}).Where("id = ?", billingStatementMaintenanceRowID).Update("updated_at", nowSeconds()).Error; err != nil {
			return nil, err
		}
	}
	var m BillingStatementMaintenance
	if err := lockForUpdate(tx.WithContext(ctx)).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// BeginBillingStatementMaintenance 进入维护：锁定控制行、校验当前非维护中、递增代际并标记维护中。
func BeginBillingStatementMaintenance(ctx context.Context, reason string, actorID int) (*BillingStatementMaintenance, error) {
	if strings.TrimSpace(reason) == "" || actorID <= 0 {
		return nil, ErrBillingStatementVersionConflict
	}
	var out *BillingStatementMaintenance
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		m, err := lockBillingStatementMaintenanceTx(ctx, tx)
		if err != nil {
			return err
		}
		if m.Enabled {
			return errors.New("billing statement maintenance already in progress")
		}
		m.Enabled = true
		m.Generation++
		m.Reason = reason
		m.UpdatedAt = nowSeconds()
		if err := tx.Save(m).Error; err != nil {
			return err
		}
		if err := tx.Create(&BillingStatementAudit{Action: "maintenance_begin", ActorId: actorID, Reason: reason, Result: fmt.Sprint(m.Generation), CreatedAt: nowSeconds()}).Error; err != nil {
			return err
		}
		out = m
		return nil
	})
	return out, err
}

// EndBillingStatementMaintenance 退出维护：校验维护中、递增代际并清除维护标记。
func EndBillingStatementMaintenance(ctx context.Context, expectedGeneration int64, evidence string, actorID int) (*BillingStatementMaintenance, error) {
	if BillingStatementsPaused() {
		return nil, ErrBillingStatementMaintenanceActive
	}
	if strings.TrimSpace(evidence) == "" || actorID <= 0 {
		return nil, ErrBillingStatementVersionConflict
	}
	var out *BillingStatementMaintenance
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		m, err := lockBillingStatementMaintenanceTx(ctx, tx)
		if err != nil {
			return err
		}
		if !m.Enabled || expectedGeneration <= 0 || m.Generation != expectedGeneration {
			return errors.New("billing statement maintenance not in progress")
		}
		m.Enabled = false
		m.Generation++
		m.Reason = ""
		m.UpdatedAt = nowSeconds()
		if err := tx.Save(m).Error; err != nil {
			return err
		}
		if err := tx.Create(&BillingStatementAudit{Action: "maintenance_end", ActorId: actorID, Reason: evidence, Result: fmt.Sprint(m.Generation), CreatedAt: nowSeconds()}).Error; err != nil {
			return err
		}
		out = m
		return nil
	})
	return out, err
}

// --- 北京时间账期 ---

var billingStatementLocation = func() *time.Location {
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("Asia/Shanghai", 8*60*60)
	}
	return location
}()

// naturalMonthStartAt 返回给定秒级时间所在的 Asia/Shanghai 自然月起点。
func naturalMonthStartAt(ts int64) int64 {
	loc := billingStatementLocation
	tm := time.Unix(ts, 0).In(loc)
	return time.Date(tm.Year(), tm.Month(), 1, 0, 0, 0, 0, loc).Unix()
}
