package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/joho/godotenv"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const monthMigrationUsage = `/new-api migrate-months --inspect | --apply --backup-confirmed | --verify
Use the gateway's PostgreSQL SQL_DSN. Stop all clients and verify a full backup before applying. Verify before restarting.
沿用网关的 PostgreSQL SQL_DSN。执行前停止所有客户端并核实完整备份，重启前复验。`

// Do not initialize the gateway, run AutoMigrate, or print driver errors containing DSN or row data.
func runMonthMigrationCLI(args []string, out, stderr io.Writer) int {
	var action string
	switch {
	case len(args) == 1 && args[0] == "--help":
		fmt.Fprintln(out, monthMigrationUsage)
		return 0
	case len(args) == 1 && (args[0] == "--inspect" || args[0] == "--verify"):
		action = args[0][2:]
	case len(args) == 2 && args[0] == "--apply" && args[1] == "--backup-confirmed":
		action = "apply"
	default:
		fmt.Fprintln(stderr, monthMigrationUsage)
		return 2
	}
	if err := godotenv.Load(".env"); err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(stderr, "Cannot load .env / 无法读取 .env")
		return 2
	}
	dsn := os.Getenv("SQL_DSN")
	if (!strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://")) || os.Getenv("LOG_SQL_DSN") != "" {
		fmt.Fprintln(stderr, "Requires PostgreSQL SQL_DSN and unset LOG_SQL_DSN / 仅支持 PostgreSQL 主库与日志同库")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}),
		&gorm.Config{Logger: logger.Discard, DisableAutomaticPing: true})
	if err != nil {
		fmt.Fprintln(stderr, "Invalid PostgreSQL configuration / PostgreSQL 连接配置无效")
		return 1
	}
	pool, err := db.DB()
	if err != nil {
		fmt.Fprintln(stderr, "Database unavailable / 数据库不可用")
		return 1
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	progress := func(phase string, value any) {
		if data, err := common.Marshal(value); err == nil {
			fmt.Fprintln(out, time.Now().Format(time.RFC3339), phase, string(data))
		}
	}
	if err := model.RunOfflineMonthMigration(ctx, db, action, progress); err != nil {
		var pg *pgconn.PgError
		switch {
		case errors.As(err, &pg):
			fmt.Fprintln(stderr, "SQLSTATE", pg.Code)
		case errors.Is(err, model.ErrLogMonthGate), errors.Is(err, model.ErrBillingMonthGate), errors.Is(err, model.ErrDailyReportResourcePressure):
			fmt.Fprintln(stderr, err)
		case ctx.Err() != nil:
			fmt.Fprintln(stderr, ctx.Err())
		default:
			fmt.Fprintf(stderr, "Database error / 数据库错误 (%T)\n", err)
		}
		fmt.Fprintln(stderr, "Stopped. Check both tables with --inspect before retrying / 已停止，重试前请检查两张表")
		return 1
	}
	progress("migrate-months.completed", action)
	return 0
}
