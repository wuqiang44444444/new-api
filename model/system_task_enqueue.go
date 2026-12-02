package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

var ErrSystemTaskAlreadyActive = errors.New("system task already active")

// insertActiveSystemTask preserves the active-key guard for every enqueue path.
// A collision on any other unique key remains a database error.
func insertActiveSystemTask(db *gorm.DB, task *SystemTask) error {
	if db.Dialector.Name() == "mysql" {
		// MySQL cannot target a single index with ON DUPLICATE KEY UPDATE.
		table := db.NamingStrategy.TableName("SystemTask")
		insertLogger := systemTaskInsertLogger{
			Interface:      db.Logger,
			activeKeyIndex: db.NamingStrategy.IndexName(table, "active_key"),
		}
		err := db.Session(&gorm.Session{Logger: insertLogger}).Create(task).Error
		if insertLogger.isActiveKeyConflict(err) {
			return ErrSystemTaskAlreadyActive
		}
		return err
	}
	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "active_key"}},
		DoNothing: true,
	}).Create(task)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrSystemTaskAlreadyActive
	}
	return nil
}

type systemTaskInsertLogger struct {
	logger.Interface
	activeKeyIndex string
}

func (l systemTaskInsertLogger) isActiveKeyConflict(err error) bool {
	var duplicate *mysql.MySQLError
	if !errors.As(err, &duplicate) || duplicate.Number != 1062 {
		return false
	}
	// MySQL 5.7 reports the index name. MySQL 8 can qualify it with the table.
	return strings.HasSuffix(duplicate.Message, "'"+l.activeKeyIndex+"'") ||
		strings.HasSuffix(duplicate.Message, "."+l.activeKeyIndex+"'")
}

func (l systemTaskInsertLogger) Trace(ctx context.Context, start time.Time, query func() (string, int64), err error) {
	if l.isActiveKeyConflict(err) {
		err = nil
	}
	l.Interface.Trace(ctx, start, query, err)
}

func (l systemTaskInsertLogger) ParamsFilter(ctx context.Context, query string, args ...any) (string, []any) {
	if filter, ok := l.Interface.(gorm.ParamsFilter); ok {
		return filter.ParamsFilter(ctx, query, args...)
	}
	return query, args
}
