// Read-only PostgreSQL application for comparing local snapshots. The output
// can be retained as a baseline without exposing log rows or credentials.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	from := flag.String("from", "", "first Shanghai date (inclusive)")
	until := flag.String("until", "", "last Shanghai date (exclusive)")
	baseline := flag.String("baseline", "", "previous inventory to compare exactly")
	heads := flag.Bool("handoff-heads", false, "compare retained daily pointers separately from publications since handoff")
	worker := flag.Bool("worker", false, "show aggregate PostgreSQL comparison task progress only")
	database := flag.Bool("database", false, "sample PostgreSQL counters, active transactions and lock waits only")
	reads := flag.Bool("log-reads", false, "sample log relation reads and counters only")
	flag.Parse()
	if !verify(*from, *until, *baseline, *worker, *database, *reads, *heads) {
		fmt.Fprintln(os.Stderr, "billing inventory unavailable, inconsistent or changed")
		os.Exit(1)
	}
}
func verify(from, until, baseline string, worker, database, reads, heads bool) bool {
	start, e1 := time.ParseInLocation("2006-01-02", from, model.UsageAnalyticsZone())
	end, e2 := time.ParseInLocation("2006-01-02", until, model.UsageAnalyticsZone())
	dsn := os.Getenv("BILLING_INVENTORY_DSN")
	probe := worker || database || reads || heads
	if dsn == "" || (heads && (worker || database || reads)) || (reads && (worker || database)) || (worker && database) || (!probe && (e1 != nil || e2 != nil)) || (probe && (from != "" || until != "" || baseline != "")) {
		return false
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return false
	}
	pool, err := db.DB()
	if err != nil {
		return false
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if probe {
		ctx, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		var status any
		if heads {
			status, err = model.InspectStatementHandoffHeads(ctx, db)
		} else if reads {
			status, err = inspectLogReads(ctx, db)
		} else if database {
			status, err = model.InspectBillingDatabase(ctx, db)
		} else {
			status, err = model.InspectBillingWorker(ctx, db)
		}
		if err != nil {
			return false
		}
		raw, err := common.Marshal(status)
		if err != nil {
			return false
		}
		fmt.Println(string(raw))
		return true
	}
	out, err := model.InspectBillingInventory(ctx, db, start.Unix(), end.Unix())
	if err != nil {
		fmt.Fprintf(os.Stderr, "inventory failed (%T)\n", err)
		return false
	}
	data, err := common.Marshal(out)
	if err != nil {
		return false
	}
	fmt.Println(string(data))
	if baseline != "" {
		prior, err := os.ReadFile(baseline)
		if err != nil || !bytes.Equal(bytes.TrimSpace(prior), data) {
			return false
		}
	}
	for _, day := range out.Days {
		if !day.Consistent() {
			return false
		}
	}
	return true
}
