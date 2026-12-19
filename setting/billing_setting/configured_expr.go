package billing_setting

// ConfiguredBillingExpr returns only the administrator's exact entry.
func ConfiguredBillingExpr(model string) string { return billingSetting.BillingExpr[model] }
