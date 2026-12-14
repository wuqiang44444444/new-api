// Copies closed PostgreSQL months into a private SQLite file. This command
// cannot switch live readers or remove any source records.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	path := flag.String("archive", "", "absolute path of the private SQLite file")
	month := flag.String("month", "", "Shanghai month YYYY-MM")
	dataset := flag.String("dataset", "", "logs or billing")
	backup := flag.String("backup", "", "create a separate verified backup at this unused absolute path")
	restore := flag.String("restore", "", "restore a verified full backup or .parts directory to the unused archive path")
	verify := flag.String("verify", "", "verify against the saved JSON receipt at this path")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var err error
	switch {
	case *restore != "":
		err = restoreMonth(ctx, *restore, *path)
	case *backup != "" && *verify == "" && *month == "" && *dataset == "":
		err = model.BackupMonthArchive(ctx, *path, *backup)
	case *verify != "" && *backup == "" && *month == "" && *dataset == "":
		var expected model.ArchiveReceipt
		raw, readErr := os.ReadFile(*verify)
		err = readErr
		if err == nil {
			err = common.Unmarshal(raw, &expected)
		}
		if err == nil {
			err = model.VerifyArchiveMonth(ctx, *path, expected)
		}
	case *backup == "" && *verify == "" && *month != "" && *dataset != "":
		err = copyMonth(ctx, *path, *month, *dataset)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		// Never echo a driver error containing database or customer information.
		fmt.Fprintf(os.Stderr, "archive operation failed (%T), source records retained\n", err)
		os.Exit(1)
	}
}

func copyMonth(ctx context.Context, path, month, dataset string) error {
	date, err := time.ParseInLocation("2006-01", month, model.UsageAnalyticsZone())
	if err != nil {
		return err
	}
	dsn := os.Getenv("BILLING_INVENTORY_DSN")
	if dsn == "" {
		return fmt.Errorf("BILLING_INVENTORY_DSN is required")
	}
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
	receipt, err := model.CopyArchiveMonth(ctx, db, path, date.Unix(), dataset)
	if err != nil {
		return err
	}
	raw, err := common.Marshal(receipt)
	if err != nil {
		return err
	}
	_, err = fmt.Println(string(raw))
	return err
}

func restoreMonth(ctx context.Context, backup, path string) error {
	dsn := os.Getenv("BILLING_INVENTORY_DSN")
	if dsn == "" {
		return fmt.Errorf("BILLING_INVENTORY_DSN is required")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	return model.RestoreMonthArchive(ctx, db, backup, path)
}
