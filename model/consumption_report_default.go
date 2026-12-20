//go:build !yuan_gateway_local_dev || !yuan_gateway_fast_reports

package model

// FastLocalConsumptionReports reports whether the local development build opted in.
const FastLocalConsumptionReports = false
