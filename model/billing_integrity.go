package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// BillingInventory contains no customer identifiers or row payloads. A matching
// inventory only establishes stability since the first observation.
type BillingInventory struct {
	LogCount, FirstLog, LastLog, CleanedScopes int64
	Tasks, Deliveries                          int64
	LogIdentities                              string
}

// InspectBillingInventory runs offline on a single consistent snapshot, without
// gateway startup, migrations, cleanup, callbacks or maintenance acquisition.
func InspectBillingInventory(ctx context.Context, db *gorm.DB, start, end int64) (*BillingInventory, error) {
	if db == nil || start <= 0 || end <= start || end-start > 366*billingReportDaySeconds ||
		(end-start)%billingReportDaySeconds != 0 || time.Unix(start, 0).In(UsageAnalyticsZone()).Format("15:04:05") != "00:00:00" {
		return nil, errors.New("invalid billing inspection range")
	}
	opts := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	if db.Dialector.Name() == "sqlite" {
		opts = &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	var result BillingInventory
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, entry := range []struct {
			source any
			count  *int64
		}{
			{&Task{}, &result.Tasks}, {&TaskBillingDelivery{}, &result.Deliveries},
		} {
			if err := tx.Model(entry.source).Count(entry.count).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&BillingStatementRetention{}).Where("detail = ?", "source logs cleaned").Count(&result.CleanedScopes).Error; err != nil {
			return err
		}
		return result.scanLogIdentities(tx, start, end)
	}, opts)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (out *BillingInventory) scanLogIdentities(tx *gorm.DB, start, end int64) error {
	rows, err := tx.Model(&Log{}).Where("created_at >= ? AND created_at < ?", start, end).Select("id, created_at").Order("id, created_at").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	h := sha256.New()
	var key [16]byte
	for rows.Next() {
		var id, at int64
		if err := rows.Scan(&id, &at); err != nil {
			return err
		}
		binary.BigEndian.PutUint64(key[:8], uint64(id))
		binary.BigEndian.PutUint64(key[8:], uint64(at))
		h.Write(key[:])
		if out.LogCount == 0 || at < out.FirstLog {
			out.FirstLog = at
		}
		if out.LogCount == 0 || at > out.LastLog {
			out.LastLog = at
		}
		out.LogCount++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	out.LogIdentities = fmt.Sprintf("%x", h.Sum(nil))
	return nil
}
