package model

import (
	"errors"

	"gorm.io/gorm"
)

var ErrBillingMonthGate = errors.New("billing month migration requires review")

func managedBillingParent(db *gorm.DB) (bool, error) {
	var parent bool
	if err := db.Raw("SELECT EXISTS(SELECT FROM pg_class WHERE oid=to_regclass('billing_report_lines') AND relkind='p')").Scan(&parent).Error; err != nil || !parent {
		return false, err
	}
	var valid bool
	if err := db.Raw(`SELECT current_setting('server_version_num')::int>=120000 AND pg_get_partkeydef(partrelid)='RANGE (month_start)' AND partdefid=0
 AND EXISTS(SELECT FROM pg_constraint WHERE conrelid=partrelid AND pg_get_constraintdef(oid)='PRIMARY KEY (generation, source_id, month_start)')
 AND EXISTS(SELECT FROM pg_constraint WHERE conrelid=partrelid AND convalidated AND conname='billing_lines_generation_month' AND confrelid='public.billing_report_generations'::regclass AND pg_get_constraintdef(oid)='FOREIGN KEY (generation, month_start) REFERENCES billing_report_generations(id, month_start)')
 AND EXISTS(SELECT FROM pg_constraint WHERE conrelid='public.billing_report_generations'::regclass AND conname='billing_month_date' AND contype='c' AND convalidated)
 AND EXISTS(SELECT FROM pg_attribute WHERE attrelid='public.billing_report_generations'::regclass AND attname='month_start' AND attnotnull)
 AND EXISTS(SELECT FROM pg_trigger WHERE tgrelid='public.billing_report_generations'::regclass AND tgname='billing_month_immutable' AND tgenabled='O')
 AND (SELECT count(*) FROM pg_index WHERE indrelid=partrelid AND indisready AND indisvalid)=4
 FROM pg_partitioned_table WHERE partrelid='public.billing_report_lines'::regclass`).Scan(&valid).Error; err != nil {
		return false, err
	}
	if !valid {
		return false, ErrBillingMonthGate
	}
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&billingReportLine{}); err != nil {
		return false, err
	}
	var found int64
	if err := db.Raw("SELECT count(*) FROM pg_attribute WHERE attrelid='public.billing_report_lines'::regclass AND attnum>0 AND NOT attisdropped AND attname IN ?", stmt.Schema.DBNames).Scan(&found).Error; err != nil {
		return false, err
	}
	if found != int64(len(stmt.Schema.DBNames)) {
		return false, ErrBillingMonthGate
	}
	return true, nil
}
