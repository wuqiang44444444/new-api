//go:build yuan_gateway_local_dev

package model

import (
	"context"
	"fmt"
	"os"

	"github.com/QuantumNous/new-api/common"
	"github.com/jackc/pgx/v5"
)

// Only start.sh's ordinary, single-store development database is offline
// here. CN and deployed instances keep their existing handoff procedures.
func prepareLocalReportMonths() error {
	if os.Getenv("BILLING_MONTH_MIGRATION") != "1" || !common.IsMasterNode || DB.Dialector.Name() != "postgres" {
		return nil
	}
	cfg, err := pgx.ParseConfig(os.Getenv("SQL_DSN"))
	if err != nil || cfg.RuntimeParams["application_name"] != "yuan-gateway-dev" {
		return nil
	}
	if DB != LOG_DB || cfg.Host != "127.0.0.1" || len(cfg.Fallbacks) != 0 || cfg.Database != "yuan_gateway_dev" {
		return ErrBillingMonthGate
	}
	logs, err := managedLogParent(DB)
	if err != nil {
		return err
	}
	lines, err := managedBillingParent(DB)
	if err != nil || (logs && lines) {
		return err
	}
	// Leave one startup connection so our own idle sessions don't trip the
	// offline client check. Never disconnect another process.
	pool, err := DB.DB()
	if err != nil {
		return err
	}
	pool.SetMaxIdleConns(1)
	defer pool.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100))
	var safe bool
	if err := DB.Raw(`SELECT current_database()='yuan_gateway_dev' AND current_schema()='public'
 AND current_setting('application_name')='yuan-gateway-dev'
 AND NOT EXISTS (SELECT FROM pg_namespace WHERE nspname ~ '^billing_retained_[0-9]+$')
 AND NOT EXISTS (SELECT FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND backend_type='client backend')`).Scan(&safe).Error; err != nil {
		return err
	}
	if !safe {
		return ErrBillingMonthGate
	}
	progress := func(phase string, _ any) {
		if phase == "checked" || phase == "all_columns_equal" {
			common.SysLog("local report partitions: " + phase)
		}
	}
	ctx := context.Background()
	if !logs {
		common.SysLog("local report partitions: logs")
		if err := MaintainLogMonths(ctx, DB, "apply", progress); err != nil {
			return fmt.Errorf("logs: %w", err)
		}
	}
	if !lines {
		common.SysLog("local report partitions: billing_report_lines")
		if err := MaintainBillingMonths(ctx, DB, "apply", progress); err != nil {
			return fmt.Errorf("billing_report_lines: %w", err)
		}
	}
	return nil
}
