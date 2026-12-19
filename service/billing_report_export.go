package service

import (
	"github.com/QuantumNous/new-api/model"
)

func customerExportFormatVersion(jobType string) int {
	if jobType == model.CustomerExportJobTypeConsumption {
		return 34
	}
	if jobType == model.CustomerExportJobTypeUsageLogs {
		return billingUnitPriceExportFieldVersion
	}
	return customerExportFieldVersion
}
