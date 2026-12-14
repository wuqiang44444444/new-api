package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

var errLogPartitionUnsafe = errors.New("log partition layout or contents require offline review")

// The PostgreSQL dialector alone owns this exception. Never let a normal
// startup recreate the single-column primary key on a partitioned parent.
func (m postgresSchemaMigrator) AutoMigrate(values ...any) error {
	models := make([]any, 0, len(values))
	for _, value := range values {
		if _, ok := value.(*Log); ok {
			partitioned, err := managedLogParent(m.DB)
			if err != nil {
				return err
			}
			if partitioned {
				continue
			}
		}
		if _, ok := value.(*billingReportLine); ok {
			partitioned, err := managedBillingParent(m.DB)
			if err != nil {
				return err
			}
			if partitioned {
				continue
			}
		}
		models = append(models, value)
	}
	if len(models) == 0 {
		return nil
	}
	return m.Migrator.AutoMigrate(models...)
}

func managedLogParent(db *gorm.DB) (bool, error) {
	if db.Dialector.Name() != "postgres" {
		return false, nil
	}
	var parent bool
	if err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_class WHERE oid=to_regclass('logs') AND relkind='p')").Scan(&parent).Error; err != nil || !parent {
		return false, err
	}
	var version int
	if err := db.Raw("SELECT current_setting('server_version_num')::int").Scan(&version).Error; err != nil {
		return false, err
	}
	if version < 120000 {
		return false, errLogPartitionUnsafe
	}
	var valid bool
	if err := db.Raw(`SELECT pg_get_partkeydef('logs'::regclass)='RANGE (created_at)'
 AND EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='logs'::regclass AND attname='id' AND attidentity='a')
 AND EXISTS (SELECT 1 FROM pg_catalog.pg_constraint WHERE conrelid='logs'::regclass AND contype='p'
 AND pg_get_constraintdef(oid)='PRIMARY KEY (id, created_at)')
 AND EXISTS (SELECT 1 FROM pg_catalog.pg_partitioned_table WHERE partrelid='logs'::regclass AND partdefid<>0)`).Scan(&valid).Error; err != nil {
		return false, err
	}
	if !valid {
		return false, errLogPartitionUnsafe
	}
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&Log{}); err != nil {
		return false, err
	}
	var columns []string
	if err := db.Raw("SELECT attname FROM pg_catalog.pg_attribute WHERE attrelid='logs'::regclass AND attnum>0 AND NOT attisdropped").Scan(&columns).Error; err != nil {
		return false, err
	}
	found := make(map[string]bool, len(columns))
	for _, name := range columns {
		found[name] = true
	}
	for _, field := range stmt.Schema.Fields {
		if field.Creatable && field.DBName != "" && !found[field.DBName] {
			return false, errLogPartitionUnsafe
		}
	}
	return true, nil
}

// Explicit offline operation. No application startup,
// scheduled task or log writer calls it. All DDL is transaction-scoped.
func prepareLogMonthCandidate(ctx context.Context, tx *gorm.DB, first time.Time, months int) error {
	if err := createLogMonthTree(ctx, tx, first, months); err != nil {
		return err
	}
	for _, ddl := range []string{
		"ALTER TABLE logs_month_candidate ADD PRIMARY KEY (id,created_at)",
		"CREATE INDEX ON logs_month_candidate (created_at,id)",
		"CREATE INDEX ON logs_month_candidate (user_id,id)",
		"CREATE INDEX ON logs_month_candidate (request_id)",
		"CREATE INDEX ON logs_month_candidate (upstream_request_id)",
	} {
		if err := tx.WithContext(ctx).Exec(ddl).Error; err != nil {
			return err
		}
	}
	return nil
}

func createLogMonthTree(ctx context.Context, tx *gorm.DB, first time.Time, months int) error {
	if tx.Dialector.Name() != "postgres" || months < 1 || months > 120 {
		return errLogPartitionUnsafe
	}
	first = first.In(UsageAnalyticsZone())
	if first.Day() != 1 || first.Hour() != 0 || first.Minute() != 0 || first.Second() != 0 || first.Nanosecond() != 0 {
		return errLogPartitionUnsafe
	}
	tx = tx.WithContext(ctx)
	var version int
	if err := tx.Raw("SELECT current_setting('server_version_num')::int").Scan(&version).Error; err != nil {
		return err
	}
	if version < 120000 {
		return errLogPartitionUnsafe
	}
	for _, ddl := range []string{
		"CREATE TABLE logs_month_candidate (LIKE logs INCLUDING DEFAULTS INCLUDING STORAGE INCLUDING COMMENTS) PARTITION BY RANGE (created_at)",
		"ALTER TABLE logs_month_candidate ALTER COLUMN id DROP DEFAULT",
		"ALTER TABLE logs_month_candidate ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY",
		"ALTER TABLE logs_month_candidate ALTER COLUMN created_at SET NOT NULL",
	} {
		if err := tx.Exec(ddl).Error; err != nil {
			return err
		}
	}
	for i := 0; i < months; i++ {
		at := first.AddDate(0, i, 0)
		ddl := fmt.Sprintf("CREATE TABLE logs_month_%s PARTITION OF logs_month_candidate FOR VALUES FROM (%d) TO (%d)", at.Format("200601"), at.Unix(), at.AddDate(0, 1, 0).Unix())
		if err := tx.Exec(ddl).Error; err != nil {
			return err
		}
	}
	return tx.Exec("CREATE TABLE logs_month_fallback PARTITION OF logs_month_candidate DEFAULT").Error
}

// Rescan the entire requested interval, even below previously seen IDs.
// Corrections and missing originals abort validation instead of discarding data.
func copyLogMonth(ctx context.Context, tx *gorm.DB, month int64) error {
	if tx.Dialector.Name() != "postgres" || month <= 0 || naturalMonthStartAt(month) != month {
		return errLogPartitionUnsafe
	}
	end := time.Unix(month, 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0).Unix()
	var last int64
	for {
		var ids []int64
		if err := tx.WithContext(ctx).Model(&Log{}).Where("created_at>=? AND created_at<? AND id>?", month, end, last).Order("id").Limit(500).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		upper := ids[len(ids)-1]
		if err := tx.WithContext(ctx).Exec(`INSERT INTO logs_month_candidate OVERRIDING SYSTEM VALUE SELECT * FROM logs
 WHERE created_at>=? AND created_at<? AND id>? AND id<=? ON CONFLICT (id,created_at) DO NOTHING`, month, end, last, upper).Error; err != nil {
			return err
		}
		last = upper
	}
}

func verifyLogMonthCandidate(ctx context.Context, tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return errLogPartitionUnsafe
	}
	var unsafe bool
	err := tx.WithContext(ctx).Raw(`SELECT EXISTS(SELECT 1 FROM logs_month_fallback)
 OR EXISTS(SELECT id FROM logs_month_candidate GROUP BY id HAVING count(*)>1)
 OR EXISTS(SELECT 1 FROM logs l FULL JOIN logs_month_candidate p USING (id,created_at)
 WHERE l.id IS NULL OR p.id IS NULL OR to_jsonb(l) IS DISTINCT FROM to_jsonb(p))`).Scan(&unsafe).Error
	if err != nil {
		return err
	}
	if unsafe {
		return errLogPartitionUnsafe
	}
	return nil
}
