package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

var (
	errConsumptionEvidence  = errors.New("consumption identity, date or grouping evidence missing")
	errConsumptionConflict  = errors.New("conflicting consumption evidence")
	errConsumptionPartition = errors.New("consumption partition needs review")
)

// The natural key is independent of the attribution day. The unpartitioned
// registry binds it to exactly one day, including on PostgreSQL.
type consumptionIdentity struct {
	ID          int64
	Digest      string `gorm:"size:64;uniqueIndex;not null"`
	BusinessKey string `gorm:"type:text;not null"`
	Day         int64
}

type consumptionName struct {
	ID     int64
	Digest string `gorm:"size:64;uniqueIndex;not null"`
	Value  string `gorm:"type:text;not null"`
}

type consumptionPricingSnapshot struct {
	ID         int64
	Digest     string `gorm:"size:64;uniqueIndex;not null"`
	Expression string `gorm:"type:text;not null"`
	Current    bool
}

// The expression may already have weighted a token count. Provider counts,
// call counts, durations and quotas remain integers.
type billedTokens struct{ decimal.Decimal }

func (billedTokens) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == "mysql" {
		return "DECIMAL(65,30)"
	}
	return "NUMERIC"
}

type consumptionMeterSet[T int64 | billedTokens] struct {
	Calls                                                                  int64
	Input, Output, Read, Write, Write1h, Write12h                          *T
	ImageInput, ImageRead, ImageOutput, AudioInput, AudioRead, AudioOutput *T
	Write5m, Write30m, Reasoning                                           *int64
	Images, TokenHours, SecondsMicros, TaskTokens                          *int64
}
type consumptionMeters = consumptionMeterSet[int64]
type customerMeters = consumptionMeterSet[billedTokens]

// Customer summaries are integer counts from the consumption record.
// The existing decimal meters hold independent settlement components.
type customerUsageCounts struct {
	PromptTokens, CompletionTokens, CacheReadTokens, CacheWriteTokens        *int64
	CacheWrite1hTokens                                                       *int64 `gorm:"column:cache_write_1h_tokens"`
	CacheWrite12hTokens                                                      *int64 `gorm:"column:cache_write_12h_tokens"`
	ImageInputTokens, ImageOutputTokens, AudioInputTokens, AudioOutputTokens *int64
}

type consumptionGroup struct {
	CustomerNameID int64
	TokenNameID    int64
	UserID         int
	AppID          int
	TokenID        int
	ChannelID      int
	ModelID        int64
	ProviderID     int64
	AddressID      int64
	ProtocolID     int64
	ModeID         int64
	UnitID         int64
	Test           bool
}

type consumptionDetail struct {
	Usage                                    customerUsageCounts `gorm:"embedded;embeddedPrefix:customer_"`
	Interrupted                              bool
	ReceiptIncluded                          bool
	Day                                      int64            `gorm:"primaryKey;autoIncrement:false"`
	IdentityID                               int64            `gorm:"primaryKey;autoIncrement:false"`
	Group                                    consumptionGroup `gorm:"embedded"`
	FinishedAt, UpstreamFinishedAt, SourceID int64

	Waiting                     consumptionFields
	Customer                    customerMeters    `gorm:"embedded;embeddedPrefix:customer_"`
	Upstream                    consumptionMeters `gorm:"embedded;embeddedPrefix:upstream_"`
	FinalQuota, OriginalQuota   *int64
	PricingSnapshotID           *int64
	GroupRatio, ContractRatio   *float64
	ContractID, ContractVersion int64

	ChargedImages *int64
}

type consumptionDaily struct {
	Usage                                                      customerUsageCounts `gorm:"embedded;embeddedPrefix:customer_"`
	CustomerNameID, TokenNameID                                int64               `gorm:"primaryKey;autoIncrement:false"`
	Day                                                        int64               `gorm:"primaryKey;autoIncrement:false"`
	UserID, AppID, TokenID, ChannelID                          int                 `gorm:"primaryKey;autoIncrement:false"`
	ModelID, ProviderID, AddressID, ProtocolID, ModeID, UnitID int64               `gorm:"primaryKey;autoIncrement:false"`
	Test                                                       bool                `gorm:"primaryKey"`
	Customer                                                   customerMeters      `gorm:"embedded;embeddedPrefix:customer_"`
	Upstream                                                   consumptionMeters   `gorm:"embedded;embeddedPrefix:upstream_"`

	CustomerRows, UpstreamRows, PairedRows  int64
	ChargedImages                           *int64
	FinalQuota, OriginalQuota, StorageQuota *int64

	MissingAmount, MissingOriginal, Pending, UpstreamPending int64
	CustomerMissingUsage, UpstreamMissingUsage               int64
}

func (consumptionDaily) TableName() string { return "consumption_daily" }

func consumptionPartitioned(db *gorm.DB) (bool, error) {
	if db.Dialector.Name() != "postgres" {
		return false, nil
	}
	var version int
	err := db.Raw("SHOW server_version_num").Scan(&version).Error
	return version >= 120000, err
}

func checkConsumptionLayout(tx *gorm.DB, dependencies []any, upgrade bool) error {
	m := tx.Migrator()
	type addition struct {
		table any
		name  string
	}
	var add []addition
	for _, t := range dependencies {
		if !m.HasTable(t) {
			return errConsumptionPartition
		}
	}
	if !m.HasTable(&ProviderURLGroupDisplayName{}) || m.HasTable("consumption_reviews") || m.HasTable("consumption_revisits") {
		return errConsumptionPartition
	}
	// A table that lacks a column the worker reads is never ready.
	required := append(slices.Clone(dependencies), &consumptionDetail{})
	if m.HasTable(&consumptionRebuild{}) {
		required = append(required, &consumptionRebuild{})
	}
	for _, t := range required {
		columns, err := m.ColumnTypes(t)
		if err != nil {
			return err
		}
		stmt := &gorm.Statement{DB: tx}
		if err := stmt.Parse(t); err != nil {
			return err
		}
		for _, field := range stmt.Schema.Fields {
			name := field.DBName
			if name == "" || slices.ContainsFunc(columns, func(c gorm.ColumnType) bool { return c.Name() == name }) {
				continue
			}
			_, daily := t.(*consumptionDaily)
			_, detail := t.(*consumptionDetail)
			metric, customer := strings.CutPrefix(name, "customer_")
			usageColumn := (daily || detail) && customer && slices.Contains(customerCountNames[:], metric)
			quotaColumn := (detail || daily) && (name == "final_quota" || name == "original_quota") || daily && name == "storage_quota"
			if !upgrade || !(usageColumn || quotaColumn) {
				return fmt.Errorf("%w: %s.%s missing", errConsumptionPartition, stmt.Schema.Table, name)
			}
			add = append(add, addition{t, name})
		}
	}
	for _, t := range []any{&consumptionIdentity{}, &consumptionName{}, &consumptionPricingSnapshot{}} {
		if !m.HasIndex(t, "Digest") {
			return errConsumptionPartition
		}
	}

	for _, col := range add {
		if err := m.AddColumn(col.table, col.name); err != nil {
			return err
		}
	}
	if len(add) > 0 {
		return checkConsumptionLayout(tx, dependencies, false)
	}
	return nil
}

func prepareConsumptionSchema(db *gorm.DB, first, last int64, extend bool) error {
	return prepareConsumptionLayout(db, first, last, extend, true)
}

// Only startup may upgrade columns. Adding a monthly partition requires a complete layout.
func prepareConsumptionLayout(db *gorm.DB, first, last int64, extend, upgrade bool) error {
	if first <= 0 || last < first {
		return errConsumptionPartition
	}
	partitioned, err := consumptionPartitioned(db)
	if err != nil {
		return err
	}
	dependencies := []any{&consumptionIdentity{}, &consumptionName{}, &consumptionPricingSnapshot{}, &consumptionDaily{},
		&consumptionDay{}, &consumptionOpen{}, &consumptionRevision{}, &consumptionException{},
		&consumptionProgress{}}

	// MySQL ALTER TABLE implicitly commits. Upgrade only after validating the old layout.
	if upgrade && db.Dialector.Name() == "mysql" && db.Migrator().HasTable(&consumptionDetail{}) {
		if err := checkConsumptionLayout(db, dependencies, true); err != nil {
			return err
		}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if partitioned {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('consumption_details.layout'))").Error; err != nil {
				return err
			}
		}
		m := tx.Migrator()
		exists := m.HasTable(&consumptionDetail{})
		if m.HasTable("consumption_reviews") || m.HasTable("consumption_revisits") {
			return errConsumptionPartition
		}
		for _, table := range dependencies {
			if m.HasTable(table) != exists {
				return errConsumptionPartition
			}
		}
		if !m.HasTable(&ProviderURLGroupDisplayName{}) {
			if exists {
				return errConsumptionPartition
			}
			if err := m.CreateTable(&ProviderURLGroupDisplayName{}); err != nil {
				return err
			}
		}
		if exists {
			if err := checkConsumptionLayout(tx, dependencies, upgrade && db.Dialector.Name() != "mysql"); err != nil {
				return err
			}
		}
		if !exists {
			if err := m.CreateTable(dependencies...); err != nil {
				return err
			}
		}
		if !m.HasTable(&consumptionRebuild{}) {
			if !upgrade {
				return errConsumptionPartition
			}
			if exists {
				var withdrawn consumptionDay
				if err := tx.Where("source=?", consumptionWithdrawn).Limit(1).Find(&withdrawn).Error; err != nil {
					return err
				}
				if withdrawn.Day != 0 {
					return errConsumptionPartition
				}
			}
			if err := m.CreateTable(&consumptionRebuild{}); err != nil {
				return err
			}
		}
		if !m.HasIndex(&consumptionRebuild{}, "ActiveDay") {
			return errConsumptionPartition
		}
		if !partitioned {
			if exists {
				return nil
			}
			return m.CreateTable(&consumptionDetail{})
		}
		if !exists {
			if err := tx.Set("gorm:table_options", "PARTITION BY RANGE (day)").Migrator().CreateTable(&consumptionDetail{}); err != nil {
				return err
			}
		}
		for start := time.Unix(naturalMonthStartAt(first), 0).In(billingStatementLocation); start.Unix() <= last; start = start.AddDate(0, 1, 0) {
			leaf := "consumption_details_" + start.Format("200601")
			low, high := start.Unix(), start.AddDate(0, 1, 0).Unix()
			create := !exists
			if exists && extend && !m.HasTable(leaf) {
				// Page writes and the day checkpoint are atomic. Once processing
				// started, a lost partition is never replaced with an empty one.
				var days []int64
				if err := tx.Model(&consumptionDay{}).Where("day>=? AND day<?", low, high).Limit(1).Pluck("day", &days).Error; err != nil {
					return err
				}
				if len(days) > 0 {
					return errConsumptionPartition
				}
				create = true
			}
			if create {
				ddl := fmt.Sprintf("CREATE TABLE %s PARTITION OF consumption_details FOR VALUES FROM (%d) TO (%d)", leaf, low, high)
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			var bound string
			if err := tx.Raw(`SELECT pg_get_expr(c.relpartbound,c.oid) FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid
 WHERE i.inhparent='consumption_details'::regclass AND c.oid=to_regclass(?)`, leaf).Scan(&bound).Error; err != nil {
				return err
			}
			if bound != consumptionMonthBound(low, high) {
				return errConsumptionPartition
			}
		}
		return nil
	})
}

type consumptionFact struct {
	CustomerName, TokenName                        string
	Key                                            []any
	Receipt                                        bool
	Model, Provider, Address, Protocol, Mode, Unit string
	Expression, Plugin                             string
	ExpressionRecorded                             bool
	SkipCharge                                     bool
	Line                                           consumptionDetail
}

func consumptionDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// Batch the immutable dictionaries. A digest locates candidates only. Verify
// the full value even when another writer won a concurrent insertion.
func internConsumption[T any](tx *gorm.DB, column string, wanted map[string]T, key func(T) string, same func(T, T) bool) error {
	if len(wanted) == 0 {
		return nil
	}
	missing := maps.Clone(wanted)
	for pass := 0; pass < 2; pass++ {
		query := tx
		if pass == 1 {
			rows := slices.Collect(maps.Values(missing))
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
				return err
			}
			query = lockForUpdate(tx)
		}
		var got []T
		if err := query.Where(column+" IN ?", slices.Collect(maps.Keys(missing))).Find(&got).Error; err != nil {
			return err
		}
		for _, row := range got {
			k := key(row)
			if !same(wanted[k], row) {
				return errConsumptionConflict
			}
			wanted[k] = row
			delete(missing, k)
		}
		if len(missing) == 0 {
			return nil
		}
	}
	return errConsumptionConflict
}

func consumptionDate(at int64) int64 {
	t := time.Unix(at, 0).In(billingStatementLocation)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, billingStatementLocation).Unix()
}

func (f consumptionFact) identity() (consumptionIdentity, error) {
	g := f.Line.Group
	if len(f.Key) == 0 || f.Line.FinishedAt <= 0 || (g.Test && g.ChannelID <= 0) ||
		(!g.Test && (g.UserID <= 0 || g.AppID <= 0)) {
		return consumptionIdentity{}, errConsumptionEvidence
	}
	key, err := common.Marshal(f.Key)
	if err != nil {
		return consumptionIdentity{}, err
	}
	return consumptionIdentity{Digest: consumptionDigest(string(key)), BusinessKey: string(key), Day: consumptionDate(f.Line.FinishedAt)}, nil
}

func resolveConsumption(tx *gorm.DB, facts []consumptionFact) error {
	names := map[string]consumptionName{}
	urls := map[string]ProviderURLGroupDisplayName{}
	prices := map[string]consumptionPricingSnapshot{}
	priceKeys := make([]string, len(facts))
	var storage map[string]string
	for i, f := range facts {
		g := f.Line.Group
		address := normalizeBillingURLGroupKey(f.Address)
		if !validBillingURLGroupKey(address) {
			address = ""
			if g.ChannelID > 0 {
				address = fmt.Sprintf("%s%d", billingURLGroupChannelFallbackPrefix, g.ChannelID)
			}
		}
		facts[i].Address = address
		if address != "" {
			hash := providerURLGroupHash(address)
			if u, ok := urls[hash]; ok && u.URLKey != address {
				return errConsumptionConflict
			}
			urls[hash] = ProviderURLGroupDisplayName{URLHash: hash, URLKey: address}
		}
		for _, value := range []string{f.CustomerName, f.TokenName, f.Model, f.Provider, f.Protocol, f.Mode, f.Unit} {
			if value == "" {
				continue
			}
			digest := consumptionDigest(value)
			if n, ok := names[digest]; ok && n.Value != value {
				return errConsumptionConflict
			}
			names[digest] = consumptionName{Digest: digest, Value: value}
		}
		if !f.Line.customerRow() {
			continue
		}
		expr := f.Expression
		current := !f.ExpressionRecorded && expr == "" && f.Model != ""
		if current {
			switch f.Key[0] {
			case "storage":
				if storage == nil {
					var option Option
					if err := tx.Where(commonKeyCol+" = ?", ModelStorageHourlyExprOption).Limit(1).Find(&option).Error; err != nil {
						return err
					}
					storage = map[string]string{}
					if option.Value != "" {
						if err := common.UnmarshalJsonStr(option.Value, &storage); err != nil {
							return err
						}
					}
				}
				expr = storage[f.Model]
			case "batch":
				expr, _ = billing_setting.GetBatchBillingExpr(f.Model)
			default:
				if f.Plugin != "" {
					expr, _ = billing_setting.GetPluginBillingExpr(f.Plugin, f.Model)
				} else {
					expr = billing_setting.ConfiguredBillingExpr(f.Model)
				}
			}
		}
		if expr != "" {
			digest := consumptionDigest(fmt.Sprintf("%t/%s", current, expr))
			priceKeys[i] = digest
			prices[digest] = consumptionPricingSnapshot{Digest: digest, Current: current, Expression: expr}
		}
	}
	if err := internConsumption(tx, "url_hash", urls, func(u ProviderURLGroupDisplayName) string { return u.URLHash }, func(a, b ProviderURLGroupDisplayName) bool { return a.URLKey == b.URLKey }); err != nil {
		return err
	}
	if err := internConsumption(tx, "digest", names, func(n consumptionName) string { return n.Digest }, func(a, b consumptionName) bool { return a.Value == b.Value }); err != nil {
		return err
	}
	if err := internConsumption(tx, "digest", prices, func(p consumptionPricingSnapshot) string { return p.Digest }, func(a, b consumptionPricingSnapshot) bool {
		return a.Current == b.Current && a.Expression == b.Expression
	}); err != nil {
		return err
	}
	id := func(s string) int64 { return names[consumptionDigest(s)].ID }
	for i, f := range facts {
		line := &facts[i].Line
		g := &line.Group
		g.AddressID = urls[providerURLGroupHash(f.Address)].Id
		g.CustomerNameID, g.TokenNameID = id(f.CustomerName), id(f.TokenName)
		g.ModelID, g.ProviderID, g.ProtocolID = id(f.Model), id(f.Provider), id(f.Protocol)
		g.ModeID, g.UnitID = id(f.Mode), id(f.Unit)
		if priceKeys[i] != "" {
			line.PricingSnapshotID = common.GetPointer(prices[priceKeys[i]].ID)
		}
	}
	return nil
}

func consumptionMonthBound(low, high int64) string {
	return fmt.Sprintf("FOR VALUES FROM ('%d') TO ('%d')", low, high)
}
