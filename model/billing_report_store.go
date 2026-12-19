package model

const billingReportDaySeconds int64 = 86400

type billingReportHead struct {
	Start      int64  `gorm:"primaryKey;autoIncrement:false"`
	Generation string `gorm:"size:32;not null"`
	AsOf       int64
	CheckedAt  int64 `json:"-"`
}

type billingReportGeneration struct {
	MonthStart              int64 `json:"-" gorm:"->:false;<-:create"`
	OriginalReplayVersion   int
	DetailProjectionVersion int
	ID                      string `gorm:"size:32;primaryKey"`
	Start                   int64
	AsOf                    int64
	UpperLogID              int64
	Rows                    int64
	Incomplete              bool
	Published               bool
	RetiredAt               int64 `gorm:"index"`
	CreatedAt               int64

	IssueRows                  int64
	HistoricalSource           string `gorm:"size:24"`
	HistoricalCoverageComplete bool
}

type billingReportCustomerDay struct {
	Generation string `gorm:"size:32;primaryKey"`
	UserID     int    `gorm:"primaryKey;autoIncrement:false;index"`
	Summary    BillingStatementJSON
	Leaves     BillingStatementJSON
}

type billingReportUpstreamDay struct {
	// Keep the frozen routing identity readable without loading task evidence.
	FrozenURL   string `gorm:"type:text"`
	FrozenName  string `gorm:"type:text"`
	FrozenFound *bool
	Generation  string `gorm:"size:32;primaryKey"`
	ChannelID   int    `gorm:"primaryKey;autoIncrement:false"`
	Payload     BillingStatementJSON
}

type billingReportLine struct {
	MonthStart        int64  `json:"-" gorm:"->:false;<-:create"`
	Generation        string `gorm:"size:32;primaryKey;index:idx_brl_customer,priority:1;index:idx_brl_channel,priority:1;index:idx_brl_fund,priority:1"`
	SourceID          int64  `gorm:"primaryKey;autoIncrement:false;index:idx_brl_customer,priority:3;index:idx_brl_channel,priority:3;index:idx_brl_fund,priority:4"`
	UserID            int    `gorm:"index:idx_brl_customer,priority:2;index:idx_brl_fund,priority:2"`
	ChannelID         int    `gorm:"index:idx_brl_channel,priority:2"`
	TokenID           int
	LogType           int
	CreatedAt         int64
	RequestID         string `gorm:"size:64"`
	CustomerRequestID string `gorm:"size:64"`
	UpstreamRequestID string `gorm:"size:128"`
	CustomerModel     string `gorm:"size:255"`
	ProviderModel     string `gorm:"size:255"`
	ModelFallback     bool
	BillingMode       string `gorm:"size:32"`
	TokenName         string
	GroupName         string
	FundGroup         string `gorm:"size:75;index:idx_brl_fund,priority:3"`
	Customer          BillingStatementJSON
	Upstream          BillingStatementJSON
	OriginalExact     string
	URLKey            string
	Username          string
	RootTaskRef       string
	CustomerCharge    int64
	BillableRequests  int64
	InputTokens       int64
	OutputTokens      int64
	EvidenceTags      string

	ReplayIssue             string `gorm:"size:64"`
	PriceIssue              string `gorm:"size:40"`
	PreviousOriginalMissing bool
	PreviousOriginal        string `gorm:"size:32"`
}
