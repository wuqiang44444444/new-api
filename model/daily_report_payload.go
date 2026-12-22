package model

type dailyReportPayloadPart struct {
	Generation string `gorm:"primaryKey;size:32"`
	Kind       string `gorm:"primaryKey;size:12"`
	ScopeID    int    `gorm:"primaryKey;autoIncrement:false"`
	Part       int    `gorm:"primaryKey;autoIncrement:false"`
	Payload    BillingStatementJSON
}
