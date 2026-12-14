package model

import (
	"context"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Leave room for workers, administration and other clients on small PostgreSQL
// instances. Explicit per-instance sizing still takes precedence.
func sqlPoolLimit(db *gorm.DB) int {
	const normal = 1000
	if db.Dialector.Name() != "postgres" || os.Getenv("SQL_MAX_OPEN_CONNS") != "" {
		return common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", normal)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var available int
	if err := db.WithContext(ctx).Raw("SELECT CAST(current_setting('max_connections') AS integer) - CAST(current_setting('superuser_reserved_connections') AS integer)").Scan(&available).Error; err != nil || available <= 0 {
		common.SysError("could not read PostgreSQL connection limit")
		return normal
	}
	pools := 1
	if os.Getenv("LOG_SQL_DSN") != "" {
		pools++
	}
	return min(normal, max(1, available/(2*pools)))
}
