package email

// BaseData 包含所有邮件模板的基础数据
type BaseData struct {
	Docs        string
	Svc         string
	Api         string
	Admin       string
	Manage      string
	ManageLabel string
	Year        int
	Title       string
}

// WelcomeData 欢迎邮件数据
type WelcomeData struct {
	BaseData
	Name           string
	ID             uint
	CreditGranted  float64
	Balance        float64
	SecretKey      string
	SingleTenant   bool
	UserApiBalance float64
	QrCode         string
}

// BalanceData 余额提醒邮件数据
type BalanceData struct {
	BaseData
	Name           string
	ID             uint
	Balance        float64
	UserApiBalance float64
	Remind         bool
	QrCode         string
}

// FundedData 充值邮件数据
type FundedData struct {
	BaseData
	Name           string
	ID             uint
	CreditGranted  float64
	Balance        float64
	Expiry         string
	UserApiBalance float64
	IsPositive     bool
	CanCreateSubs  bool
	ShowPausedNote bool
	ThresholdLabel string
	Reference      string
	QrCode         string
}

// DeleteData 删除账户邮件数据
type DeleteData struct {
	BaseData
	Name       string
	ID         uint
	CreditUsed float64
	QrCode     string
}

// SuspendedData 账户暂停邮件数据
type SuspendedData struct {
	BaseData
	Name           string
	ID             uint
	Balance        float64
	UserMinBalance float64
	QrCode         string
}

// InfoData 信息邮件数据
type InfoData struct {
	BaseData
	Name        string
	ID          uint
	UserLevel   int
	KeyLevel    int
	KeyID       uint
	KeyProvider string
	XModel      string
	RequestURL  string
	RequestBody string
	Times       int64
}

// FailoverData 模型/分组切换通知数据
type FailoverData struct {
	BaseData
	Name        string
	ID          uint
	Scope       string
	Model       string
	From        string
	To          string
	Threshold   int
	TriggeredAt string
	TTLMinutes  int
}

// ExpiryData 过期提醒邮件数据
type ExpiryData struct {
	BaseData
	Name    string
	ID      uint
	Balance float64
	QrCode  string
}

// RotationData API Key 轮换邮件数据
type RotationData struct {
	BaseData
	Name       string
	ID         uint
	Email      string
	NewKey     string
	Balance    float64
	ParentName string
	PID        uint
	Timestamp  string
	QrCode     string
}

// NewCallerIPData is the notice that a key was used from addresses it had not
// been used from before. Last marks the notice after which no more are sent.
type NewCallerIPData struct {
	BaseData
	Name      string
	ID        uint
	IPs       []NewCallerIP
	Last      bool
	Timestamp string
}

// NewCallerIP is one address of the notice, with the user agent it was last
// used by.
type NewCallerIP struct {
	IP        string
	UserAgent string
}

// VerificationData 验证码邮件数据
type VerificationData struct {
	BaseData
	ActivationURL string
	Token         string
}

// GroupBuyFormedData 拼车成团待发车通知数据
type GroupBuyFormedData struct {
	BaseData
	TenantLabel           string
	GroupID               int64
	ProductKind           string
	ProductCode           string
	Progress              string
	LeaderUserID          string
	GroupLevel            string
	Gear                  int
	TotalPrice            string
	PerMemberPrice        string
	TotalCreditAmount     string
	PerMemberCreditAmount string
	FormedAt              string
	ExpiresAt             string
	AdminURL              string
	EventKey              string
}

// GroupBuyAutoRefundOrderData 超期拼车自动退款订单明细
type GroupBuyAutoRefundOrderData struct {
	OrderID      int64
	OutTradeNo   string
	GroupID      int64
	Amount       string
	RefundAmount string
	OutRefundNo  string
	Status       string
	Error        string
}

// GroupBuyAutoRefundData 超期拼车自动退款通知数据
type GroupBuyAutoRefundData struct {
	BaseData
	TenantLabel    string
	RunDate        string
	RunAt          string
	AttemptedCount int
	SubmittedCount int
	FailedCount    int
	TotalRefund    string
	Orders         []GroupBuyAutoRefundOrderData
	AdminURL       string
	EventKey       string
}

// FulfillmentDeadData 支付履约任务进入 dead 状态的管理员告警
type FulfillmentDeadData struct {
	BaseData
	TenantLabel string
	JobID       int64
	JobType     string
	OrderID     int64
	UserID      int64
	OutTradeNo  string
	Amount      string
	ProductCode string
	Attempt     int
	MaxAttempts int
	LastError   string
	DeadAt      string
	AdminURL    string
	EventKey    string
}

// SubscriptionLevelResetData 订阅履约导致 Level 变化并清空旧额度的管理员告警。
// 金额在 handler 中预先格式化，避免模板渲染时使用变更后的费率/币种产生歧义。
type SubscriptionLevelResetData struct {
	BaseData
	TargetName          string
	TargetEmail         string
	TargetID            uint
	OrderRef            string
	EventKey            string
	TriggeredAt         string
	OldLevel            int
	NewLevel            int
	OldRole             int
	NewRole             int
	OldGear             int
	NewGear             int
	OldFactor           string
	NewFactor           string
	OldCreditUsed       string
	NewCreditUsed       string
	OldChargeAmount     string
	NewChargeAmount     string
	OldTier             int
	NewTier             int
	BeforeBalance       string
	BeforeSubscription  string
	BeforePayg          string
	ClearedBalance      string
	GrantedSubscription string
	AfterBalance        string
	AfterSubscription   string
	AfterPayg           string
}

// RefundReconcileStaleData 长期无法确认退款状态的管理员告警
type RefundReconcileStaleData struct {
	BaseData
	TenantLabel      string
	RefundID         int64
	OrderID          int64
	UserID           int64
	OutTradeNo       string
	OutRefundNo      string
	RequestedRefund  string
	ActualRefund     string
	RequestedAt      string
	ReconcileAttempt int
	StaleAfterHours  int64
	LastError        string
	DetectedAt       string
	AdminURL         string
	EventKey         string
}

// InvoiceCompletedData 发票下载提醒邮件数据
type InvoiceCompletedData struct {
	BaseData
	Name        string
	ID          uint
	OrderID     int64
	OutTradeNo  string
	Amount      string
	InvoiceType string
	CompanyName string
	TaxNo       string
	InvoiceURL  string
	CompletedAt string
	TenantLabel string
	EventKey    string
}

// DigitalDeliveryData 数字商品交付邮件数据
type DigitalDeliveryData struct {
	BaseData
	Name            string
	ID              uint
	OrderID         int64
	OutTradeNo      string
	Amount          string
	ProductName     string
	ProductCode     string
	DeliveryContent string
	DeliveredAt     string
	TenantLabel     string
	EventKey        string
}

// RevenueReportSummaryData 收入报表摘要
type RevenueReportSummaryData struct {
	GrossPaid      string
	Refunded       string
	RefundFee      string
	NetPaid        string
	PaidOrders     string
	RefundedOrders string
	AverageOrder   string
}

// RevenueReportDailyRowData 收入日报每日明细
type RevenueReportDailyRowData struct {
	Date           string
	GrossPaid      string
	Refunded       string
	NetPaid        string
	PaidOrders     string
	RefundedOrders string
}

// RevenueReportBreakdownRowData 收入日报商品/类型维度
type RevenueReportBreakdownRowData struct {
	Label          string
	Kind           string
	Code           string
	GrossPaid      string
	Refunded       string
	NetPaid        string
	PaidOrders     string
	RefundedOrders string
}

// RevenueReportMethodRowData 收入日报支付方式维度
type RevenueReportMethodRowData struct {
	Method     string
	GrossPaid  string
	Refunded   string
	NetPaid    string
	PaidOrders string
}

// RevenueReportTenantRowData 收入日报店铺维度
type RevenueReportTenantRowData struct {
	Tenant       string
	GrossPaid    string
	Refunded     string
	NetPaid      string
	PaidOrders   string
	AverageOrder string
}

// RevenueReportUserRowData 收入日报用户排行
type RevenueReportUserRowData struct {
	Rank         int
	User         string
	Tenant       string
	GrossPaid    string
	Refunded     string
	NetPaid      string
	PaidOrders   string
	AverageOrder string
}

// RevenueDailyReportData 支付网关收入日报邮件数据
type RevenueDailyReportData struct {
	BaseData
	Source               string
	ScopeLabel           string
	TenantLabel          string
	ReportDate           string
	MonthRange           string
	TimezoneLabel        string
	GeneratedAt          string
	CurrencyLabel        string
	Yesterday            RevenueReportSummaryData
	Month                RevenueReportSummaryData
	DailyRows            []RevenueReportDailyRowData
	TenantRows           []RevenueReportTenantRowData
	ProductRows          []RevenueReportBreakdownRowData
	KindRows             []RevenueReportBreakdownRowData
	MethodRows           []RevenueReportMethodRowData
	UserRows             []RevenueReportUserRowData
	AdminURL             string
	EventKey             string
	HasMonthCompleteDays bool
}
