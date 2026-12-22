package service

import (
	"github.com/QuantumNous/new-api/model"
)

const consumptionExportWithCoverageVersion = 34 // Download only, for already sealed files.

func customerExportFormatVersion(jobType string) int {
	if jobType == model.CustomerExportJobTypeConsumption {
		return 37
	}
	if jobType == model.CustomerExportJobTypeUsageLogs {
		return billingUnitPriceExportFieldVersion
	}
	return customerExportFieldVersion
}
