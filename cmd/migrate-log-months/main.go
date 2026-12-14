// Offline maintenance only. This command never boots the gateway or runs seeders.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	action := flag.String("action", "inspect", "inspect, apply, verify, coverage, repair-YYYYMM, rollback or billing-inspect/apply/verify/rollback")
	flag.Parse()
	if err := run(*action); err != nil {
		var pg *pgconn.PgError
		switch {
		case errors.As(err, &pg):
			fmt.Fprintf(os.Stderr, "migration stopped: SQLSTATE %s (%s)\n", pg.Code, pg.Routine)
		case errors.Is(err, model.ErrLogMonthGate), errors.Is(err, model.ErrBillingMonthGate):
			fmt.Fprintln(os.Stderr, err)
		default:
			fmt.Fprintf(os.Stderr, "migration stopped (%T)\n", err)
		}
		os.Exit(1)
	}
}
func run(action string) error {
	dsn := os.Getenv("LOG_MONTH_CN_DSN")
	c, err := pgx.ParseConfig(dsn)
	if err != nil || dsn == "" || c.Host != "127.0.0.1" || c.Port != 54331 || c.Database != "yuan_gateway_dev_cn" || len(c.Fallbacks) > 0 || flag.NArg() != 0 {
		return fmt.Errorf("%w: local cn connection required", model.ErrLogMonthGate)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	progress := func(phase string, result any) {
		raw, err := common.Marshal(result)
		if err == nil {
			fmt.Println(time.Now().Format(time.RFC3339), phase, string(raw))
		}
	}
	if strings.HasPrefix(action, "billing-") {
		return model.MaintainBillingMonths(ctx, db, strings.TrimPrefix(action, "billing-"), progress)
	}
	return model.MaintainLogMonths(ctx, db, action, progress)
}
