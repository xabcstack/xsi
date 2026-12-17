package handler

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"xsi/conf"
	"xsi/internal/email"
	"xsi/internal/queue"
	"xsi/internal/xstring"
	"xsi/models"
)

const groupBuyFormedIdempotencyTTL = 30 * 24 * time.Hour
const invoiceCompletedNewsTTL = 14 * 24 * time.Hour
const digitalDeliveryNewsTTL = 14 * 24 * time.Hour
const digitalDeliveryContentMaxLength = 20000
const revenueDailyReportTopLimit = 10
const criticalNotificationMaxBodyBytes = 64 << 10
const criticalNotificationIdempotencyKeyMaxLength = 255
const criticalNotificationIdempotencyTTL = 30 * 24 * time.Hour

type groupBuyFormedNotifyRequest struct {
	IdempotencyKey        string  `json:"idempotency_key"`
	Source                string  `json:"source"`
	TenantCode            string  `json:"tenant_code"`
	TenantName            string  `json:"tenant_name"`
	GroupID               int64   `json:"group_id"`
	ProductKind           string  `json:"product_kind"`
	ProductCode           string  `json:"product_code"`
	TargetCount           int64   `json:"target_count"`
	PaidCount             int64   `json:"paid_count"`
	TotalPriceFen         int64   `json:"total_price_fen"`
	PerMemberPriceFen     int64   `json:"per_member_price_fen"`
	TotalCreditAmount     float64 `json:"total_credit_amount"`
	PerMemberCreditAmount float64 `json:"per_member_credit_amount"`
	LeaderUserID          *int64  `json:"leader_user_id"`
	GroupLevel            *int    `json:"group_level"`
	Gear                  int     `json:"gear"`
	FormedAt              *string `json:"formed_at"`
	ExpiresAt             string  `json:"expires_at"`
	AdminURL              string  `json:"admin_url"`
}

type groupBuyAutoRefundOrderNotifyRequest struct {
	OrderID         int64   `json:"order_id"`
	OutTradeNo      string  `json:"out_trade_no"`
	GroupID         int64   `json:"group_id"`
	AmountFen       int64   `json:"amount_fen"`
	RefundAmountFen *int64  `json:"refund_amount_fen"`
	OutRefundNo     *string `json:"out_refund_no"`
	Status          string  `json:"status"`
	Error           *string `json:"error"`
}

type groupBuyAutoRefundNotifyRequest struct {
	IdempotencyKey string                                 `json:"idempotency_key"`
	Source         string                                 `json:"source"`
	TenantCode     string                                 `json:"tenant_code"`
	TenantName     string                                 `json:"tenant_name"`
	RunDate        string                                 `json:"run_date"`
	RunAt          string                                 `json:"run_at"`
	AttemptedCount int                                    `json:"attempted_count"`
	SubmittedCount int                                    `json:"submitted_count"`
	FailedCount    int                                    `json:"failed_count"`
	TotalRefundFen int64                                  `json:"total_refund_fen"`
	Orders         []groupBuyAutoRefundOrderNotifyRequest `json:"orders"`
	AdminURL       string                                 `json:"admin_url"`
}

type invoiceCompletedNotifyRequest struct {
	IdempotencyKey   string             `json:"idempotency_key"`
	Source           string             `json:"source"`
	TenantCode       string             `json:"tenant_code"`
	TenantName       string             `json:"tenant_name"`
	InvoiceRequestID int64              `json:"invoice_request_id"`
	OrderID          int64              `json:"order_id"`
	UserID           int64              `json:"user_id"`
	OutTradeNo       string             `json:"out_trade_no"`
	AmountFen        int64              `json:"amount_fen"`
	InvoiceURL       string             `json:"invoice_url"`
	InvoiceInfo      models.InvoiceInfo `json:"invoice_info"`
	CompletedAt      string             `json:"completed_at"`
}

type digitalDeliveredNotifyRequest struct {
	IdempotencyKey  string `json:"idempotency_key"`
	Source          string `json:"source"`
	TenantCode      string `json:"tenant_code"`
	TenantName      string `json:"tenant_name"`
	OrderID         int64  `json:"order_id"`
	UserID          int64  `json:"user_id"`
	OutTradeNo      string `json:"out_trade_no"`
	AmountFen       int64  `json:"amount_fen"`
	ProductCode     string `json:"product_code"`
	ProductName     string `json:"product_name"`
	DeliveryContent string `json:"delivery_content"`
	DeliveredAt     string `json:"delivered_at"`
}

type revenueReportSummaryNotifyRequest struct {
	GrossPaidFen         int64 `json:"gross_paid_fen"`
	RefundedFen          int64 `json:"refunded_fen"`
	RefundFeeFen         int64 `json:"refund_fee_fen"`
	NetPaidFen           int64 `json:"net_paid_fen"`
	PaidOrders           int64 `json:"paid_orders"`
	RefundedOrders       int64 `json:"refunded_orders"`
	AverageOrderValueFen int64 `json:"average_order_value_fen"`
}

type revenueReportDailyRowNotifyRequest struct {
	Date           string `json:"date"`
	GrossPaidFen   int64  `json:"gross_paid_fen"`
	RefundedFen    int64  `json:"refunded_fen"`
	RefundFeeFen   int64  `json:"refund_fee_fen"`
	NetPaidFen     int64  `json:"net_paid_fen"`
	PaidOrders     int64  `json:"paid_orders"`
	RefundedOrders int64  `json:"refunded_orders"`
}

type revenueReportBreakdownRowNotifyRequest struct {
	Kind           string `json:"kind"`
	Code           string `json:"code"`
	Name           string `json:"name"`
	GrossPaidFen   int64  `json:"gross_paid_fen"`
	RefundedFen    int64  `json:"refunded_fen"`
	RefundFeeFen   int64  `json:"refund_fee_fen"`
	NetPaidFen     int64  `json:"net_paid_fen"`
	PaidOrders     int64  `json:"paid_orders"`
	RefundedOrders int64  `json:"refunded_orders"`
}

type revenueReportMethodRowNotifyRequest struct {
	PayMethod      string `json:"pay_method"`
	GrossPaidFen   int64  `json:"gross_paid_fen"`
	RefundedFen    int64  `json:"refunded_fen"`
	RefundFeeFen   int64  `json:"refund_fee_fen"`
	NetPaidFen     int64  `json:"net_paid_fen"`
	PaidOrders     int64  `json:"paid_orders"`
	RefundedOrders int64  `json:"refunded_orders"`
}

type revenueReportTenantRowNotifyRequest struct {
	TenantCode           string `json:"tenant_code"`
	TenantName           string `json:"tenant_name"`
	GrossPaidFen         int64  `json:"gross_paid_fen"`
	RefundedFen          int64  `json:"refunded_fen"`
	RefundFeeFen         int64  `json:"refund_fee_fen"`
	NetPaidFen           int64  `json:"net_paid_fen"`
	PaidOrders           int64  `json:"paid_orders"`
	RefundedOrders       int64  `json:"refunded_orders"`
	AverageOrderValueFen int64  `json:"average_order_value_fen"`
}

type revenueReportUserRowNotifyRequest struct {
	TenantCode           string `json:"tenant_code"`
	TenantName           string `json:"tenant_name"`
	UserID               int64  `json:"user_id"`
	GrossPaidFen         int64  `json:"gross_paid_fen"`
	RefundedFen          int64  `json:"refunded_fen"`
	RefundFeeFen         int64  `json:"refund_fee_fen"`
	NetPaidFen           int64  `json:"net_paid_fen"`
	PaidOrders           int64  `json:"paid_orders"`
	RefundedOrders       int64  `json:"refunded_orders"`
	AverageOrderValueFen int64  `json:"average_order_value_fen"`
}

type revenueDailyReportNotifyRequest struct {
	IdempotencyKey         string                                   `json:"idempotency_key"`
	Source                 string                                   `json:"source"`
	Scope                  string                                   `json:"scope"`
	TenantCode             string                                   `json:"tenant_code"`
	TenantName             string                                   `json:"tenant_name"`
	ReportDate             string                                   `json:"report_date"`
	MonthStartDate         string                                   `json:"month_start_date"`
	MonthEndDate           string                                   `json:"month_end_date"`
	MonthHasCompleteDays   bool                                     `json:"month_has_complete_days"`
	TimezoneOffsetMinutes  int                                      `json:"timezone_offset_minutes"`
	Currency               string                                   `json:"currency"`
	CurrencySymbol         string                                   `json:"currency_symbol"`
	GeneratedAt            string                                   `json:"generated_at"`
	Yesterday              revenueReportSummaryNotifyRequest        `json:"yesterday"`
	Month                  revenueReportSummaryNotifyRequest        `json:"month"`
	Daily                  []revenueReportDailyRowNotifyRequest     `json:"daily"`
	Tenants                []revenueReportTenantRowNotifyRequest    `json:"tenants"`
	ProductBreakdown       []revenueReportBreakdownRowNotifyRequest `json:"product_breakdown"`
	KindBreakdown          []revenueReportBreakdownRowNotifyRequest `json:"kind_breakdown"`
	PaymentMethodBreakdown []revenueReportMethodRowNotifyRequest    `json:"payment_method_breakdown"`
	UserBreakdown          []revenueReportUserRowNotifyRequest      `json:"user_breakdown"`
	AdminURL               string                                   `json:"admin_url"`
}

type fulfillmentDeadNotifyRequest struct {
	IdempotencyKey   string `json:"idempotency_key"`
	Source           string `json:"source"`
	TenantCode       string `json:"tenant_code"`
	TenantName       string `json:"tenant_name"`
	FulfillmentJobID int64  `json:"fulfillment_job_id"`
	JobType          string `json:"job_type"`
	OrderID          int64  `json:"order_id"`
	UserID           int64  `json:"user_id"`
	OutTradeNo       string `json:"out_trade_no"`
	AmountFen        int64  `json:"amount_fen"`
	ProductCode      string `json:"product_code"`
	Attempt          int    `json:"attempt"`
	MaxAttempts      int    `json:"max_attempts"`
	LastError        string `json:"last_error"`
	DeadAt           string `json:"dead_at"`
	AdminURL         string `json:"admin_url"`
}

type refundReconcileStaleNotifyRequest struct {
	IdempotencyKey     string `json:"idempotency_key"`
	Source             string `json:"source"`
	TenantCode         string `json:"tenant_code"`
	TenantName         string `json:"tenant_name"`
	RefundID           int64  `json:"refund_id"`
	OrderID            int64  `json:"order_id"`
	UserID             int64  `json:"user_id"`
	OutTradeNo         string `json:"out_trade_no"`
	OutRefundNo        string `json:"out_refund_no"`
	RequestedRefundFen int64  `json:"requested_refund_fen"`
	ActualRefundFen    int64  `json:"actual_refund_fen"`
	RequestedAt        string `json:"requested_at"`
	ReconcileAttempt   int    `json:"reconcile_attempt"`
	StaleAfterHours    int64  `json:"stale_after_hours"`
	LastError          string `json:"last_error"`
	DetectedAt         string `json:"detected_at"`
	AdminURL           string `json:"admin_url"`
}

// XPayNotificationHandler receives the payment gateways' events (ypay, spay).
// They call it with the tenant's root key, and the payload decides the mail's
// text, links and extra recipients, so every event requires an owner key that
// also passes the management checks.
func XPayNotificationHandler(p *ProxyHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/x-notify/group-buy-formed" &&
			r.URL.Path != "/x-notify/group-buy-auto-refund" &&
			r.URL.Path != "/x-notify/invoice-completed" &&
			r.URL.Path != "/x-notify/digital-delivered" &&
			r.URL.Path != "/x-notify/revenue-daily-report" &&
			r.URL.Path != "/x-notify/fulfillment-dead" &&
			r.URL.Path != "/x-notify/refund-reconcile-stale" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/x-notify/group-buy-auto-refund" {
			notifyGroupBuyAutoRefund(w, r, p)
			return
		}
		if r.URL.Path == "/x-notify/invoice-completed" {
			notifyInvoiceCompleted(w, r, p)
			return
		}
		if r.URL.Path == "/x-notify/digital-delivered" {
			notifyDigitalDelivered(w, r, p)
			return
		}
		if r.URL.Path == "/x-notify/revenue-daily-report" {
			notifyRevenueDailyReport(w, r, p)
			return
		}
		if r.URL.Path == "/x-notify/fulfillment-dead" {
			notifyFulfillmentDead(w, r, p)
			return
		}
		if r.URL.Path == "/x-notify/refund-reconcile-stale" {
			notifyRefundReconcileStale(w, r, p)
			return
		}
		notifyGroupBuyFormed(w, r, p)
	}
}

func notifyGroupBuyFormed(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}

	var req groupBuyFormedNotifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	if req.GroupID <= 0 || req.TargetCount <= 0 || req.PaidCount <= 0 {
		http.Error(w, "group_id, target_count and paid_count are required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.ProductCode) == "" {
		http.Error(w, "product_code is required", http.StatusBadRequest)
		return
	}

	eventKey := strings.TrimSpace(req.IdempotencyKey)
	if eventKey == "" {
		eventKey = fmt.Sprintf("group_buy_formed:%s:%d", strings.TrimSpace(req.TenantCode), req.GroupID)
	}
	redisKey := notificationIdempotencyKey(r.URL.Path, ctx.User.OID, eventKey)
	acquired := true
	if conf.Redis != nil {
		var setErr error
		acquired, setErr = conf.Redis.SetIfAbsent(redisKey, "1", groupBuyFormedIdempotencyTTL)
		if setErr != nil {
			log.Printf("group buy notification idempotency check failed: key=%s err=%v", redisKey, setErr)
			acquired = true
		}
	}
	if !acquired {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success":   true,
			"duplicate": true,
		})
		return
	}

	ownerEmail := getOwnerNotificationEmail(ctx.User.OID)
	to := xstring.EmailStrings(ownerEmail)
	if len(to) == 0 {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "No system notification email configured", http.StatusBadRequest)
		return
	}

	adminURL := strings.TrimSpace(req.AdminURL)
	if adminURL == "" && strings.TrimSpace(conf.XAIAdmin) != "" {
		adminURL = "https://" + strings.TrimSpace(conf.XAIAdmin)
	}
	data := email.GroupBuyFormedData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Admin:  conf.XAIAdmin,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		TenantLabel:           groupBuyTenantLabel(req),
		GroupID:               req.GroupID,
		ProductKind:           valueOrDash(req.ProductKind),
		ProductCode:           valueOrDash(req.ProductCode),
		Progress:              fmt.Sprintf("%d/%d", req.PaidCount, req.TargetCount),
		LeaderUserID:          formatOptionalID(req.LeaderUserID),
		GroupLevel:            formatOptionalInt(req.GroupLevel),
		Gear:                  req.Gear,
		TotalPrice:            formatFen(req.TotalPriceFen),
		PerMemberPrice:        formatFen(req.PerMemberPriceFen),
		TotalCreditAmount:     formatCredit(req.TotalCreditAmount),
		PerMemberCreditAmount: formatCredit(req.PerMemberCreditAmount),
		FormedAt:              formatOptionalNotifyTime(req.FormedAt),
		ExpiresAt:             formatNotifyTime(req.ExpiresAt),
		AdminURL:              adminURL,
		EventKey:              eventKey,
	}

	subject := fmt.Sprintf("拼车已成团待发车 #%d %s", req.GroupID, strings.TrimSpace(req.ProductCode))
	if err := SendTemplateEmail(p, ctx.User, to, subject, "groupBuyFormed", data); err != nil {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "Failed to enqueue notification email", http.StatusInternalServerError)
		return
	}

	appendEmailEnqueuedLog(10000, "GroupBuyFormed owner=%d group=%d product=%s to=%s",
		ctx.User.OID, req.GroupID, req.ProductCode, strings.Join(to, ","))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
	})
}

func notifyGroupBuyAutoRefund(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}

	var req groupBuyAutoRefundNotifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	if req.AttemptedCount <= 0 || len(req.Orders) == 0 {
		http.Error(w, "attempted_count and orders are required", http.StatusBadRequest)
		return
	}

	eventKey := strings.TrimSpace(req.IdempotencyKey)
	if eventKey == "" {
		eventKey = fmt.Sprintf("group_buy_auto_refund:%s:%s", strings.TrimSpace(req.TenantCode), strings.TrimSpace(req.RunDate))
	}
	redisKey := notificationIdempotencyKey(r.URL.Path, ctx.User.OID, eventKey)
	acquired := true
	if conf.Redis != nil {
		var setErr error
		acquired, setErr = conf.Redis.SetIfAbsent(redisKey, "1", groupBuyFormedIdempotencyTTL)
		if setErr != nil {
			log.Printf("group buy auto-refund notification idempotency check failed: key=%s err=%v", redisKey, setErr)
			acquired = true
		}
	}
	if !acquired {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success":   true,
			"duplicate": true,
		})
		return
	}

	ownerEmail := getOwnerNotificationEmail(ctx.User.OID)
	to := xstring.EmailStrings(ownerEmail)
	if len(to) == 0 {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "No system notification email configured", http.StatusBadRequest)
		return
	}

	adminURL := strings.TrimSpace(req.AdminURL)
	if adminURL == "" && strings.TrimSpace(conf.XAIAdmin) != "" {
		adminURL = "https://" + strings.TrimSpace(conf.XAIAdmin)
	}
	data := email.GroupBuyAutoRefundData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Admin:  conf.XAIAdmin,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		TenantLabel:    groupBuyAutoRefundTenantLabel(req),
		RunDate:        valueOrDash(req.RunDate),
		RunAt:          formatNotifyTime(req.RunAt),
		AttemptedCount: req.AttemptedCount,
		SubmittedCount: req.SubmittedCount,
		FailedCount:    req.FailedCount,
		TotalRefund:    formatFen(req.TotalRefundFen),
		Orders:         groupBuyAutoRefundEmailOrders(req.Orders),
		AdminURL:       adminURL,
		EventKey:       eventKey,
	}

	subject := fmt.Sprintf("超期团购自动退款日报 %s 成功%d 失败%d", valueOrDash(req.RunDate), req.SubmittedCount, req.FailedCount)
	if err := SendTemplateEmail(p, ctx.User, to, subject, "groupBuyAutoRefund", data); err != nil {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "Failed to enqueue notification email", http.StatusInternalServerError)
		return
	}

	appendEmailEnqueuedLog(10000, "GroupBuyAutoRefund owner=%d run=%s submitted=%d failed=%d to=%s",
		ctx.User.OID, req.RunDate, req.SubmittedCount, req.FailedCount, strings.Join(to, ","))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
	})
}

// notificationTarget loads the user a notification is addressed to. Like any
// other management action it may only reach the caller and its descendants.
func notificationTarget(w http.ResponseWriter, p *ProxyHandler, caller *models.User, userID int64) (*models.User, bool) {
	user, err := p.user.Get(uint(userID))
	if err != nil || user == nil {
		http.Error(w, "User not found", http.StatusNotFound)
		return nil, false
	}
	if !canManageUser(caller, user) {
		http.Error(w, "cannot notify user outside current account tree", http.StatusForbidden)
		return nil, false
	}
	return user, true
}

func notifyInvoiceCompleted(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}

	var req invoiceCompletedNotifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	if req.InvoiceRequestID <= 0 || req.OrderID <= 0 || req.UserID <= 0 {
		http.Error(w, "invoice_request_id, order_id and user_id are required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.OutTradeNo) == "" {
		http.Error(w, "out_trade_no is required", http.StatusBadRequest)
		return
	}
	if _, err := xstring.ParseHTTPURL(req.InvoiceURL); err != nil {
		http.Error(w, "invoice_url must be a valid http(s) URL", http.StatusBadRequest)
		return
	}

	user, ok := notificationTarget(w, p, ctx.User, req.UserID)
	if !ok {
		return
	}

	eventKey := strings.TrimSpace(req.IdempotencyKey)
	if eventKey == "" {
		eventKey = fmt.Sprintf("invoice_completed:%s:%d", strings.TrimSpace(req.TenantCode), req.InvoiceRequestID)
	}
	redisKey := notificationIdempotencyKey(r.URL.Path, ctx.User.OID, eventKey)
	acquired := true
	if conf.Redis != nil {
		var setErr error
		acquired, setErr = conf.Redis.SetIfAbsent(redisKey, "1", groupBuyFormedIdempotencyTTL)
		if setErr != nil {
			log.Printf("invoice notification idempotency check failed: key=%s err=%v", redisKey, setErr)
			acquired = true
		}
	}
	if !acquired {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success":   true,
			"duplicate": true,
		})
		return
	}

	invoiceType := "普通发票"
	if strings.EqualFold(req.InvoiceInfo.Type, "special") {
		invoiceType = "增值税专用发票"
	}
	to := xstring.EmailStrings(req.InvoiceInfo.Email, user.Email, user.BillingEmail)
	if len(to) == 0 {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "No user notification email configured", http.StatusBadRequest)
		return
	}

	data := email.InvoiceCompletedData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Admin:  conf.XAIAdmin,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:        user.Alias,
		ID:          user.ID,
		OrderID:     req.OrderID,
		OutTradeNo:  valueOrDash(req.OutTradeNo),
		Amount:      formatFen(req.AmountFen),
		InvoiceType: invoiceType,
		CompanyName: valueOrDash(req.InvoiceInfo.CompanyName),
		TaxNo:       valueOrDash(req.InvoiceInfo.TaxNo),
		InvoiceURL:  strings.TrimSpace(req.InvoiceURL),
		CompletedAt: formatNotifyTime(req.CompletedAt),
		TenantLabel: invoiceTenantLabel(req),
		EventKey:    eventKey,
	}
	if strings.TrimSpace(data.Name) == "" {
		data.Name = user.Name
	}

	subject := fmt.Sprintf("%s发票下载", formatFenForSubject(req.AmountFen))
	if err := SendTemplateEmail(p, user, to, subject, "invoiceCompleted", data); err != nil {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "Failed to enqueue invoice email", http.StatusInternalServerError)
		return
	}
	if err := addInvoiceCompletedNews(p, user, req, invoiceType); err != nil {
		log.Printf("invoice completed news notification failed: user=%d invoice=%d err=%v",
			user.ID, req.InvoiceRequestID, err)
	}

	appendEmailEnqueuedLog(10000, "InvoiceCompleted owner=%d user=%d order=%s invoice=%d to=%s",
		ctx.User.OID, user.ID, req.OutTradeNo, req.InvoiceRequestID, strings.Join(to, ","))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
	})
}

func notifyDigitalDelivered(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}

	var req digitalDeliveredNotifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	if req.OrderID <= 0 || req.UserID <= 0 {
		http.Error(w, "order_id and user_id are required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.OutTradeNo) == "" {
		http.Error(w, "out_trade_no is required", http.StatusBadRequest)
		return
	}
	deliveryContent := strings.TrimSpace(req.DeliveryContent)
	if deliveryContent == "" {
		http.Error(w, "delivery_content is required", http.StatusBadRequest)
		return
	}
	if len(deliveryContent) > digitalDeliveryContentMaxLength {
		http.Error(w, "delivery_content is too long", http.StatusBadRequest)
		return
	}

	user, ok := notificationTarget(w, p, ctx.User, req.UserID)
	if !ok {
		return
	}

	eventKey := strings.TrimSpace(req.IdempotencyKey)
	if eventKey == "" {
		eventKey = fmt.Sprintf("digital_delivery:%s:%d", strings.TrimSpace(req.TenantCode), req.OrderID)
	}
	redisKey := notificationIdempotencyKey(r.URL.Path, ctx.User.OID, eventKey)
	acquired := true
	if conf.Redis != nil {
		var setErr error
		acquired, setErr = conf.Redis.SetIfAbsent(redisKey, "1", groupBuyFormedIdempotencyTTL)
		if setErr != nil {
			log.Printf("digital delivery notification idempotency check failed: key=%s err=%v", redisKey, setErr)
			acquired = true
		}
	}
	if !acquired {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success":   true,
			"duplicate": true,
		})
		return
	}

	to := xstring.EmailStrings(user.Email, user.BillingEmail)
	if len(to) == 0 {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "No user notification email configured", http.StatusBadRequest)
		return
	}

	productName := valueOrDash(req.ProductName)
	data := email.DigitalDeliveryData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Admin:  conf.XAIAdmin,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Name:            user.Alias,
		ID:              user.ID,
		OrderID:         req.OrderID,
		OutTradeNo:      valueOrDash(req.OutTradeNo),
		Amount:          formatFen(req.AmountFen),
		ProductName:     productName,
		ProductCode:     valueOrDash(req.ProductCode),
		DeliveryContent: deliveryContent,
		DeliveredAt:     formatNotifyTime(req.DeliveredAt),
		TenantLabel:     digitalDeliveryTenantLabel(req),
		EventKey:        eventKey,
	}
	if strings.TrimSpace(data.Name) == "" {
		data.Name = user.Name
	}

	subject := "数字商品交付"
	if productName != "-" {
		subject = fmt.Sprintf("%s交付正文", productName)
	}
	if err := SendTemplateEmail(p, user, to, subject, "digitalDelivery", data); err != nil {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "Failed to enqueue digital delivery email", http.StatusInternalServerError)
		return
	}
	if err := addDigitalDeliveryNews(p, user, req); err != nil {
		log.Printf("digital delivery news notification failed: user=%d order=%d err=%v",
			user.ID, req.OrderID, err)
	}

	appendEmailEnqueuedLog(10000, "DigitalDelivery owner=%d user=%d order=%s to=%s",
		ctx.User.OID, user.ID, req.OutTradeNo, strings.Join(to, ","))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
	})
}

func notifyRevenueDailyReport(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}

	var req revenueDailyReportNotifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.ReportDate) == "" {
		http.Error(w, "report_date is required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Source) == "" {
		http.Error(w, "source is required", http.StatusBadRequest)
		return
	}
	if req.TimezoneOffsetMinutes < -840 || req.TimezoneOffsetMinutes > 840 {
		http.Error(w, "timezone_offset_minutes is invalid", http.StatusBadRequest)
		return
	}

	eventKey := strings.TrimSpace(req.IdempotencyKey)
	if eventKey == "" {
		tenantKey := strings.TrimSpace(req.TenantCode)
		if tenantKey == "" {
			tenantKey = "unknown"
		}
		eventKey = fmt.Sprintf(
			"revenue_daily_report:%s:%s:%s:%s",
			strings.TrimSpace(req.Source),
			strings.TrimSpace(req.Scope),
			tenantKey,
			strings.TrimSpace(req.ReportDate),
		)
	}
	redisKey := notificationIdempotencyKey(r.URL.Path, ctx.User.OID, eventKey)
	acquired := true
	if conf.Redis != nil {
		var setErr error
		acquired, setErr = conf.Redis.SetIfAbsent(redisKey, "1", groupBuyFormedIdempotencyTTL)
		if setErr != nil {
			log.Printf("revenue daily report idempotency check failed: key=%s err=%v", redisKey, setErr)
			acquired = true
		}
	}
	if !acquired {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success":   true,
			"duplicate": true,
		})
		return
	}

	ownerEmail := getOwnerNotificationEmail(ctx.User.OID)
	to := xstring.EmailStrings(ownerEmail)
	if len(to) == 0 {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "No system notification email configured", http.StatusBadRequest)
		return
	}

	adminURL := strings.TrimSpace(req.AdminURL)
	if adminURL == "" && strings.TrimSpace(conf.XAIAdmin) != "" {
		adminURL = "https://" + strings.TrimSpace(conf.XAIAdmin)
	}
	currencySymbol := strings.TrimSpace(req.CurrencySymbol)
	if currencySymbol == "" {
		currencySymbol = "¥"
	}
	currencyLabel := strings.TrimSpace(req.Currency)
	if currencyLabel == "" {
		currencyLabel = currencySymbol
	} else if currencySymbol != "" && currencySymbol != currencyLabel {
		currencyLabel = fmt.Sprintf("%s (%s)", currencyLabel, currencySymbol)
	}
	data := email.RevenueDailyReportData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Admin:  conf.XAIAdmin,
			Manage: conf.XAIManage,
			Year:   time.Now().Year(),
		},
		Source:               strings.TrimSpace(req.Source),
		ScopeLabel:           revenueReportScopeLabel(req.Scope),
		TenantLabel:          revenueReportTenantLabel(req),
		ReportDate:           valueOrDash(req.ReportDate),
		MonthRange:           revenueReportMonthRange(req),
		TimezoneLabel:        formatTimezoneOffset(req.TimezoneOffsetMinutes),
		GeneratedAt:          formatNotifyTime(req.GeneratedAt),
		CurrencyLabel:        currencyLabel,
		Yesterday:            revenueSummaryEmailData(req.Yesterday, currencySymbol),
		Month:                revenueSummaryEmailData(req.Month, currencySymbol),
		DailyRows:            revenueDailyEmailRows(req.Daily, currencySymbol),
		TenantRows:           revenueTenantEmailRows(req.Tenants, currencySymbol),
		ProductRows:          revenueBreakdownEmailRows(req.ProductBreakdown, currencySymbol),
		KindRows:             revenueKindBreakdownEmailRows(req.KindBreakdown, currencySymbol),
		MethodRows:           revenueMethodEmailRows(req.PaymentMethodBreakdown, currencySymbol),
		UserRows:             revenueUserEmailRows(req.UserBreakdown, currencySymbol),
		AdminURL:             adminURL,
		EventKey:             eventKey,
		HasMonthCompleteDays: req.MonthHasCompleteDays,
	}

	subject := fmt.Sprintf(
		"收入日报 %s %s %s 净收入 %s",
		valueOrDash(req.Source),
		valueOrDash(data.TenantLabel),
		valueOrDash(req.ReportDate),
		data.Yesterday.NetPaid,
	)
	if err := SendTemplateEmail(p, ctx.User, to, subject, "revenueDailyReport", data); err != nil {
		if conf.Redis != nil {
			_ = conf.Redis.DelKeys(redisKey)
		}
		http.Error(w, "Failed to enqueue revenue report email", http.StatusInternalServerError)
		return
	}

	appendEmailEnqueuedLog(10000, "RevenueDailyReport owner=%d source=%s report_date=%s net=%s to=%s",
		ctx.User.OID, req.Source, req.ReportDate, data.Yesterday.NetPaid, strings.Join(to, ","))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
	})
}

func notifyFulfillmentDead(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}

	var req fulfillmentDeadNotifyRequest
	if !decodeCriticalNotificationJSON(w, r, &req) {
		return
	}
	eventKey, err := validatedCriticalNotificationKey(r, req.IdempotencyKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.IdempotencyKey = eventKey
	if strings.TrimSpace(req.Source) == "" || strings.TrimSpace(req.TenantCode) == "" {
		http.Error(w, "source and tenant_code are required", http.StatusBadRequest)
		return
	}
	if req.FulfillmentJobID <= 0 || req.OrderID <= 0 || req.UserID <= 0 {
		http.Error(w, "fulfillment_job_id, order_id and user_id are required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.JobType) == "" || strings.TrimSpace(req.OutTradeNo) == "" {
		http.Error(w, "job_type and out_trade_no are required", http.StatusBadRequest)
		return
	}
	// Historical workers could persist an attempt count above the new cap. Keep
	// accepting those alerts so migration-time dirty data is still surfaced.
	if req.AmountFen < 0 || req.Attempt < 0 || req.MaxAttempts <= 0 {
		http.Error(w, "amount_fen, attempt and max_attempts are invalid", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.LastError) == "" {
		http.Error(w, "last_error is required", http.StatusBadRequest)
		return
	}
	if !validNotificationTime(req.DeadAt) {
		http.Error(w, "dead_at must be an RFC3339 timestamp", http.StatusBadRequest)
		return
	}

	to := xstring.EmailStrings(getOwnerNotificationEmail(ctx.User.OID))
	if len(to) == 0 {
		http.Error(w, "No system notification email configured", http.StatusBadRequest)
		return
	}
	digest, err := criticalNotificationPayloadDigest(req)
	if err != nil {
		http.Error(w, "Failed to prepare notification payload", http.StatusInternalServerError)
		return
	}
	adminURL, err := notificationAdminURL(req.AdminURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	data := email.FulfillmentDeadData{
		BaseData:    operationalNotificationBaseData(),
		TenantLabel: operationalNotificationTenantLabel(req.TenantName, req.TenantCode, req.Source),
		JobID:       req.FulfillmentJobID,
		JobType:     valueOrDash(req.JobType),
		OrderID:     req.OrderID,
		UserID:      req.UserID,
		OutTradeNo:  valueOrDash(req.OutTradeNo),
		Amount:      formatFen(req.AmountFen),
		ProductCode: valueOrDash(req.ProductCode),
		Attempt:     req.Attempt,
		MaxAttempts: req.MaxAttempts,
		LastError:   valueOrDash(req.LastError),
		DeadAt:      formatNotifyTime(req.DeadAt),
		AdminURL:    adminURL,
		EventKey:    eventKey,
	}
	scope := criticalNotificationScope(r.URL.Path, ctx.User.OID, eventKey)
	duplicate, err := SendTemplateEmailIdempotent(
		p,
		ctx.User,
		to,
		fmt.Sprintf("支付履约失败告警 #%d %s", req.FulfillmentJobID, strings.TrimSpace(req.OutTradeNo)),
		"fulfillmentDead",
		data,
		scope,
		digest,
		criticalNotificationIdempotencyTTL,
	)
	if err != nil {
		writeCriticalNotificationEnqueueError(w, err)
		return
	}
	if !duplicate {
		appendEmailEnqueuedLog(10000, "FulfillmentDead owner=%d job=%d order=%s attempt=%d/%d to=%s",
			ctx.User.OID, req.FulfillmentJobID, req.OutTradeNo, req.Attempt, req.MaxAttempts, strings.Join(to, ","))
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":   true,
		"duplicate": duplicate,
	})
}

func notifyRefundReconcileStale(w http.ResponseWriter, r *http.Request, p *ProxyHandler) {
	ctx, status, err := authenticateOwnerManagerRequest(r, p)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}

	var req refundReconcileStaleNotifyRequest
	if !decodeCriticalNotificationJSON(w, r, &req) {
		return
	}
	eventKey, err := validatedCriticalNotificationKey(r, req.IdempotencyKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.IdempotencyKey = eventKey
	if strings.TrimSpace(req.Source) == "" || strings.TrimSpace(req.TenantCode) == "" {
		http.Error(w, "source and tenant_code are required", http.StatusBadRequest)
		return
	}
	if req.RefundID <= 0 || req.OrderID <= 0 || req.UserID <= 0 {
		http.Error(w, "refund_id, order_id and user_id are required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.OutTradeNo) == "" || strings.TrimSpace(req.OutRefundNo) == "" {
		http.Error(w, "out_trade_no and out_refund_no are required", http.StatusBadRequest)
		return
	}
	if req.RequestedRefundFen <= 0 || req.ActualRefundFen < 0 || req.ActualRefundFen > req.RequestedRefundFen {
		http.Error(w, "requested_refund_fen or actual_refund_fen is invalid", http.StatusBadRequest)
		return
	}
	// A zero stale threshold identifies quarantined historical refunds emitted
	// by the automation-hardening migration; live reconciler alerts use > 0.
	if req.ReconcileAttempt < 0 || req.StaleAfterHours < 0 {
		http.Error(w, "reconcile_attempt or stale_after_hours is invalid", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.LastError) == "" {
		http.Error(w, "last_error is required", http.StatusBadRequest)
		return
	}
	if !validNotificationTime(req.RequestedAt) || !validNotificationTime(req.DetectedAt) {
		http.Error(w, "requested_at and detected_at must be RFC3339 timestamps", http.StatusBadRequest)
		return
	}

	to := xstring.EmailStrings(getOwnerNotificationEmail(ctx.User.OID))
	if len(to) == 0 {
		http.Error(w, "No system notification email configured", http.StatusBadRequest)
		return
	}
	digest, err := criticalNotificationPayloadDigest(req)
	if err != nil {
		http.Error(w, "Failed to prepare notification payload", http.StatusInternalServerError)
		return
	}
	adminURL, err := notificationAdminURL(req.AdminURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	data := email.RefundReconcileStaleData{
		BaseData:         operationalNotificationBaseData(),
		TenantLabel:      operationalNotificationTenantLabel(req.TenantName, req.TenantCode, req.Source),
		RefundID:         req.RefundID,
		OrderID:          req.OrderID,
		UserID:           req.UserID,
		OutTradeNo:       valueOrDash(req.OutTradeNo),
		OutRefundNo:      valueOrDash(req.OutRefundNo),
		RequestedRefund:  formatFen(req.RequestedRefundFen),
		ActualRefund:     formatFen(req.ActualRefundFen),
		RequestedAt:      formatNotifyTime(req.RequestedAt),
		ReconcileAttempt: req.ReconcileAttempt,
		StaleAfterHours:  req.StaleAfterHours,
		LastError:        valueOrDash(req.LastError),
		DetectedAt:       formatNotifyTime(req.DetectedAt),
		AdminURL:         adminURL,
		EventKey:         eventKey,
	}
	scope := criticalNotificationScope(r.URL.Path, ctx.User.OID, eventKey)
	duplicate, err := SendTemplateEmailIdempotent(
		p,
		ctx.User,
		to,
		fmt.Sprintf("退款对账异常告警 %s", strings.TrimSpace(req.OutRefundNo)),
		"refundReconcileStale",
		data,
		scope,
		digest,
		criticalNotificationIdempotencyTTL,
	)
	if err != nil {
		writeCriticalNotificationEnqueueError(w, err)
		return
	}
	if !duplicate {
		appendEmailEnqueuedLog(10000, "RefundReconcileStale owner=%d refund=%d out_refund_no=%s reconcile_attempt=%d to=%s",
			ctx.User.OID, req.RefundID, req.OutRefundNo, req.ReconcileAttempt, strings.Join(to, ","))
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":   true,
		"duplicate": duplicate,
	})
}

func decodeCriticalNotificationJSON(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	r.Body = http.MaxBytesReader(w, r.Body, criticalNotificationMaxBodyBytes)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return false
		}
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return false
	}
	return true
}

func validatedCriticalNotificationKey(r *http.Request, payloadKey string) (string, error) {
	headerKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	payloadKey = strings.TrimSpace(payloadKey)
	if headerKey == "" || payloadKey == "" {
		return "", fmt.Errorf("Idempotency-Key header and idempotency_key payload are required")
	}
	if headerKey != payloadKey {
		return "", fmt.Errorf("Idempotency-Key header does not match idempotency_key payload")
	}
	if len(headerKey) > criticalNotificationIdempotencyKeyMaxLength {
		return "", fmt.Errorf("Idempotency-Key is too long")
	}
	return headerKey, nil
}

func criticalNotificationPayloadDigest(payload interface{}) (string, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return fmt.Sprintf("%x", digest), nil
}

// notificationIdempotencyKey scopes a caller-chosen event key to the endpoint
// and the authenticated owner, so no tenant or notification type can claim
// another's event and have it skipped as a duplicate.
func notificationIdempotencyKey(path string, oid uint, eventKey string) string {
	return fmt.Sprintf("notify:%s:owner:%d:%s", path, oid, eventKey)
}

func criticalNotificationScope(path string, oid uint, eventKey string) string {
	return fmt.Sprintf("critical-notification:%s:owner:%d:%s", path, oid, eventKey)
}

func validNotificationTime(raw string) bool {
	_, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	return err == nil
}

func operationalNotificationBaseData() email.BaseData {
	return email.BaseData{
		Docs:   conf.XAIDocs,
		Svc:    conf.XAISvc,
		Api:    conf.XAIApi,
		Admin:  conf.XAIAdmin,
		Manage: conf.XAIManage,
		Year:   time.Now().Year(),
	}
}

func operationalNotificationTenantLabel(tenantName, tenantCode, source string) string {
	parts := make([]string, 0, 3)
	for _, value := range []string{tenantName, tenantCode, source} {
		if value = strings.TrimSpace(value); value != "" {
			parts = append(parts, value)
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " / ")
}

func notificationAdminURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = strings.TrimSpace(conf.XAIAdmin)
		if value == "" {
			return "", nil
		}
		if !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
			value = "https://" + value
		}
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("admin_url must be an absolute http(s) URL")
	}
	return parsed.String(), nil
}

func writeCriticalNotificationEnqueueError(w http.ResponseWriter, err error) {
	if errors.Is(err, queue.ErrIdempotencyConflict) {
		http.Error(w, "Idempotency-Key was already used with a different payload", http.StatusConflict)
		return
	}
	http.Error(w, "Failed to enqueue notification email", http.StatusInternalServerError)
}

func addInvoiceCompletedNews(p *ProxyHandler, user *models.User, req invoiceCompletedNotifyRequest, invoiceType string) error {
	if p == nil {
		return fmt.Errorf("proxy handler is nil")
	}
	if user == nil || user.ID == 0 {
		return fmt.Errorf("user is nil")
	}
	if conf.Redis == nil {
		return fmt.Errorf("redis is not configured")
	}

	orderRef := sanitizeNewsText(strings.TrimSpace(req.OutTradeNo))
	if orderRef == "" {
		orderRef = fmt.Sprintf("#%d", req.OrderID)
	}
	amount := formatFen(req.AmountFen)
	invoiceType = sanitizeNewsText(strings.TrimSpace(invoiceType))
	if invoiceType == "" {
		invoiceType = "发票"
	}

	now := time.Now()
	news := &News{
		Title: "发票已开具 / Invoice Ready",
		Content: fmt.Sprintf(
			"订单 %s 的%s已开具，金额 %s。请在控制台充值历史中下载并及时保存。Invoice for order %s is ready (%s). Download it from Recharge History and save a copy promptly.",
			orderRef,
			invoiceType,
			amount,
			orderRef,
			amount,
		),
		CreatedAt: now,
		ExpiresAt: now.Add(invoiceCompletedNewsTTL),
		CreatedBy: "System",
	}
	return p.addNews(fmt.Sprintf("news:user:%d", user.ID), news)
}

func addDigitalDeliveryNews(p *ProxyHandler, user *models.User, req digitalDeliveredNotifyRequest) error {
	if p == nil {
		return fmt.Errorf("proxy handler is nil")
	}
	if user == nil || user.ID == 0 {
		return fmt.Errorf("user is nil")
	}
	if conf.Redis == nil {
		return fmt.Errorf("redis is not configured")
	}

	orderRef := sanitizeNewsText(strings.TrimSpace(req.OutTradeNo))
	if orderRef == "" {
		orderRef = fmt.Sprintf("#%d", req.OrderID)
	}
	productName := sanitizeNewsText(strings.TrimSpace(req.ProductName))
	if productName == "" {
		productName = "数字商品"
	}
	amount := formatFen(req.AmountFen)

	now := time.Now()
	news := &News{
		Title: "数字商品已交付 / Digital Goods Delivered",
		Content: fmt.Sprintf(
			"订单 %s 的%s已完成邮件交付，支付金额 %s。请查收账户邮箱并妥善保存交付正文。Digital goods for order %s have been delivered by email (%s). Please check your mailbox and save the delivery body.",
			orderRef,
			productName,
			amount,
			orderRef,
			amount,
		),
		CreatedAt: now,
		ExpiresAt: now.Add(digitalDeliveryNewsTTL),
		CreatedBy: "System",
	}
	return p.addNews(fmt.Sprintf("news:user:%d", user.ID), news)
}

func sanitizeNewsText(value string) string {
	replacer := strings.NewReplacer(
		"&", "＆",
		"<", "＜",
		">", "＞",
		`"`, "＂",
		"'", "＇",
	)
	return replacer.Replace(value)
}

func groupBuyTenantLabel(req groupBuyFormedNotifyRequest) string {
	parts := make([]string, 0, 3)
	if strings.TrimSpace(req.TenantName) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantName))
	}
	if strings.TrimSpace(req.TenantCode) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantCode))
	}
	if strings.TrimSpace(req.Source) != "" {
		parts = append(parts, strings.TrimSpace(req.Source))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " / ")
}

func groupBuyAutoRefundTenantLabel(req groupBuyAutoRefundNotifyRequest) string {
	parts := make([]string, 0, 3)
	if strings.TrimSpace(req.TenantName) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantName))
	}
	if strings.TrimSpace(req.TenantCode) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantCode))
	}
	if strings.TrimSpace(req.Source) != "" {
		parts = append(parts, strings.TrimSpace(req.Source))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " / ")
}

func invoiceTenantLabel(req invoiceCompletedNotifyRequest) string {
	parts := make([]string, 0, 3)
	if strings.TrimSpace(req.TenantName) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantName))
	}
	if strings.TrimSpace(req.TenantCode) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantCode))
	}
	if strings.TrimSpace(req.Source) != "" {
		parts = append(parts, strings.TrimSpace(req.Source))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " / ")
}

func digitalDeliveryTenantLabel(req digitalDeliveredNotifyRequest) string {
	parts := make([]string, 0, 3)
	if strings.TrimSpace(req.TenantName) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantName))
	}
	if strings.TrimSpace(req.TenantCode) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantCode))
	}
	if strings.TrimSpace(req.Source) != "" {
		parts = append(parts, strings.TrimSpace(req.Source))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " / ")
}

func revenueReportTenantLabel(req revenueDailyReportNotifyRequest) string {
	parts := make([]string, 0, 2)
	if strings.TrimSpace(req.TenantName) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantName))
	}
	if strings.TrimSpace(req.TenantCode) != "" {
		parts = append(parts, strings.TrimSpace(req.TenantCode))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " / ")
}

func revenueReportScopeLabel(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "all", "platform":
		return "全部店铺"
	case "tenant":
		return "指定店铺"
	default:
		if strings.TrimSpace(scope) == "" {
			return "收入统计"
		}
		return strings.TrimSpace(scope)
	}
}

func revenueReportMonthRange(req revenueDailyReportNotifyRequest) string {
	start := strings.TrimSpace(req.MonthStartDate)
	end := strings.TrimSpace(req.MonthEndDate)
	if start == "" && end == "" {
		return "-"
	}
	if start == "" {
		return end
	}
	if end == "" {
		return start
	}
	if !req.MonthHasCompleteDays {
		return fmt.Sprintf("%s ~ %s（暂无完整自然日）", start, end)
	}
	return fmt.Sprintf("%s ~ %s", start, end)
}

func revenueSummaryEmailData(row revenueReportSummaryNotifyRequest, currencySymbol string) email.RevenueReportSummaryData {
	return email.RevenueReportSummaryData{
		GrossPaid:      formatRevenueAmount(row.GrossPaidFen, currencySymbol),
		Refunded:       formatRevenueAmount(row.RefundedFen, currencySymbol),
		RefundFee:      formatRevenueAmount(row.RefundFeeFen, currencySymbol),
		NetPaid:        formatRevenueAmount(row.NetPaidFen, currencySymbol),
		PaidOrders:     formatRevenueCount(row.PaidOrders),
		RefundedOrders: formatRevenueCount(row.RefundedOrders),
		AverageOrder:   formatRevenueAmount(row.AverageOrderValueFen, currencySymbol),
	}
}

func revenueDailyEmailRows(rows []revenueReportDailyRowNotifyRequest, currencySymbol string) []email.RevenueReportDailyRowData {
	limit := len(rows)
	if limit > 31 {
		limit = 31
	}
	items := make([]email.RevenueReportDailyRowData, 0, limit)
	for i, row := range rows {
		if i >= limit {
			break
		}
		items = append(items, email.RevenueReportDailyRowData{
			Date:           valueOrDash(row.Date),
			GrossPaid:      formatRevenueAmount(row.GrossPaidFen, currencySymbol),
			Refunded:       formatRevenueAmount(row.RefundedFen, currencySymbol),
			NetPaid:        formatRevenueAmount(row.NetPaidFen, currencySymbol),
			PaidOrders:     formatRevenueCount(row.PaidOrders),
			RefundedOrders: formatRevenueCount(row.RefundedOrders),
		})
	}
	return items
}

func revenueTenantEmailRows(rows []revenueReportTenantRowNotifyRequest, currencySymbol string) []email.RevenueReportTenantRowData {
	limit := len(rows)
	if limit > revenueDailyReportTopLimit {
		limit = revenueDailyReportTopLimit
	}
	items := make([]email.RevenueReportTenantRowData, 0, limit)
	for i, row := range rows {
		if i >= limit {
			break
		}
		items = append(items, email.RevenueReportTenantRowData{
			Tenant:       tenantLabel(row.TenantName, row.TenantCode),
			GrossPaid:    formatRevenueAmount(row.GrossPaidFen, currencySymbol),
			Refunded:     formatRevenueAmount(row.RefundedFen, currencySymbol),
			NetPaid:      formatRevenueAmount(row.NetPaidFen, currencySymbol),
			PaidOrders:   formatRevenueCount(row.PaidOrders),
			AverageOrder: formatRevenueAmount(row.AverageOrderValueFen, currencySymbol),
		})
	}
	return items
}

func revenueBreakdownEmailRows(rows []revenueReportBreakdownRowNotifyRequest, currencySymbol string) []email.RevenueReportBreakdownRowData {
	limit := len(rows)
	if limit > revenueDailyReportTopLimit {
		limit = revenueDailyReportTopLimit
	}
	items := make([]email.RevenueReportBreakdownRowData, 0, limit)
	for i, row := range rows {
		if i >= limit {
			break
		}
		items = append(items, email.RevenueReportBreakdownRowData{
			Label:          valueOrDash(row.Name),
			Kind:           revenueKindLabel(row.Kind),
			Code:           valueOrDash(row.Code),
			GrossPaid:      formatRevenueAmount(row.GrossPaidFen, currencySymbol),
			Refunded:       formatRevenueAmount(row.RefundedFen, currencySymbol),
			NetPaid:        formatRevenueAmount(row.NetPaidFen, currencySymbol),
			PaidOrders:     formatRevenueCount(row.PaidOrders),
			RefundedOrders: formatRevenueCount(row.RefundedOrders),
		})
	}
	return items
}

func revenueKindBreakdownEmailRows(rows []revenueReportBreakdownRowNotifyRequest, currencySymbol string) []email.RevenueReportBreakdownRowData {
	limit := len(rows)
	if limit > revenueDailyReportTopLimit {
		limit = revenueDailyReportTopLimit
	}
	items := make([]email.RevenueReportBreakdownRowData, 0, limit)
	for i, row := range rows {
		if i >= limit {
			break
		}
		label := revenueKindLabel(row.Kind)
		if label == "-" {
			label = valueOrDash(row.Name)
		}
		items = append(items, email.RevenueReportBreakdownRowData{
			Label:          label,
			Kind:           label,
			Code:           valueOrDash(row.Code),
			GrossPaid:      formatRevenueAmount(row.GrossPaidFen, currencySymbol),
			Refunded:       formatRevenueAmount(row.RefundedFen, currencySymbol),
			NetPaid:        formatRevenueAmount(row.NetPaidFen, currencySymbol),
			PaidOrders:     formatRevenueCount(row.PaidOrders),
			RefundedOrders: formatRevenueCount(row.RefundedOrders),
		})
	}
	return items
}

func revenueMethodEmailRows(rows []revenueReportMethodRowNotifyRequest, currencySymbol string) []email.RevenueReportMethodRowData {
	limit := len(rows)
	if limit > revenueDailyReportTopLimit {
		limit = revenueDailyReportTopLimit
	}
	items := make([]email.RevenueReportMethodRowData, 0, limit)
	for i, row := range rows {
		if i >= limit {
			break
		}
		items = append(items, email.RevenueReportMethodRowData{
			Method:     revenuePayMethodLabel(row.PayMethod),
			GrossPaid:  formatRevenueAmount(row.GrossPaidFen, currencySymbol),
			Refunded:   formatRevenueAmount(row.RefundedFen, currencySymbol),
			NetPaid:    formatRevenueAmount(row.NetPaidFen, currencySymbol),
			PaidOrders: formatRevenueCount(row.PaidOrders),
		})
	}
	return items
}

func revenueUserEmailRows(rows []revenueReportUserRowNotifyRequest, currencySymbol string) []email.RevenueReportUserRowData {
	limit := len(rows)
	if limit > revenueDailyReportTopLimit {
		limit = revenueDailyReportTopLimit
	}
	items := make([]email.RevenueReportUserRowData, 0, limit)
	for i, row := range rows {
		if i >= limit {
			break
		}
		items = append(items, email.RevenueReportUserRowData{
			Rank:         i + 1,
			User:         fmt.Sprintf("#%d", row.UserID),
			Tenant:       tenantLabel(row.TenantName, row.TenantCode),
			GrossPaid:    formatRevenueAmount(row.GrossPaidFen, currencySymbol),
			Refunded:     formatRevenueAmount(row.RefundedFen, currencySymbol),
			NetPaid:      formatRevenueAmount(row.NetPaidFen, currencySymbol),
			PaidOrders:   formatRevenueCount(row.PaidOrders),
			AverageOrder: formatRevenueAmount(row.AverageOrderValueFen, currencySymbol),
		})
	}
	return items
}

func tenantLabel(name, code string) string {
	parts := make([]string, 0, 2)
	if strings.TrimSpace(name) != "" {
		parts = append(parts, strings.TrimSpace(name))
	}
	if strings.TrimSpace(code) != "" {
		parts = append(parts, strings.TrimSpace(code))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " / ")
}

func revenueKindLabel(kind string) string {
	switch strings.TrimSpace(kind) {
	case "subscription":
		return "订阅"
	case "addon":
		return "扩展卡"
	case "payg_card":
		return "按量卡"
	case "service":
		return "服务"
	case "direct_recharge":
		return "直接充值"
	default:
		return valueOrDash(kind)
	}
}

func revenuePayMethodLabel(method string) string {
	switch strings.TrimSpace(method) {
	case "native":
		return "Native"
	case "jsapi":
		return "JSAPI"
	case "h5":
		return "H5"
	case "app":
		return "APP"
	case "card":
		return "Card"
	case "checkout":
		return "Checkout"
	default:
		return valueOrDash(method)
	}
}

func formatRevenueAmount(minor int64, symbol string) string {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" {
		symbol = "¥"
	}
	sign := ""
	if minor < 0 {
		sign = "-"
		minor = -minor
	}
	amount := fmt.Sprintf("%.2f", float64(minor)/100.0)
	if len([]rune(symbol)) <= 2 && !strings.ContainsAny(symbol, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz") {
		return sign + symbol + amount
	}
	return sign + symbol + " " + amount
}

func formatRevenueCount(value int64) string {
	return fmt.Sprintf("%d", value)
}

func formatTimezoneOffset(minutes int) string {
	sign := "+"
	if minutes < 0 {
		sign = "-"
		minutes = -minutes
	}
	hours := minutes / 60
	remainder := minutes % 60
	if remainder == 0 {
		return fmt.Sprintf("UTC%s%d", sign, hours)
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, hours, remainder)
}

func groupBuyAutoRefundEmailOrders(orders []groupBuyAutoRefundOrderNotifyRequest) []email.GroupBuyAutoRefundOrderData {
	items := make([]email.GroupBuyAutoRefundOrderData, 0, len(orders))
	for _, order := range orders {
		refundAmount := "-"
		if order.RefundAmountFen != nil {
			refundAmount = formatFen(*order.RefundAmountFen)
		}
		outRefundNo := "-"
		if order.OutRefundNo != nil {
			outRefundNo = valueOrDash(*order.OutRefundNo)
		}
		errorText := "-"
		if order.Error != nil {
			errorText = valueOrDash(*order.Error)
		}
		items = append(items, email.GroupBuyAutoRefundOrderData{
			OrderID:      order.OrderID,
			OutTradeNo:   valueOrDash(order.OutTradeNo),
			GroupID:      order.GroupID,
			Amount:       formatFen(order.AmountFen),
			RefundAmount: refundAmount,
			OutRefundNo:  outRefundNo,
			Status:       valueOrDash(order.Status),
			Error:        errorText,
		})
	}
	return items
}

func formatFen(fen int64) string {
	if fen <= 0 {
		return "-"
	}
	return fmt.Sprintf("¥%.2f", float64(fen)/100.0)
}

func formatFenForSubject(fen int64) string {
	if fen <= 0 {
		return "0 元"
	}
	if fen%100 == 0 {
		return fmt.Sprintf("%d 元", fen/100)
	}
	return fmt.Sprintf("%.2f 元", float64(fen)/100.0)
}

func formatCredit(amount float64) string {
	if amount <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.2f", amount)
}

func formatOptionalInt(value *int) string {
	if value == nil {
		return "-"
	}
	return fmt.Sprintf("%d", *value)
}

func formatOptionalID(value *int64) string {
	if value == nil {
		return "-"
	}
	return fmt.Sprintf("#%d", *value)
}

func formatOptionalNotifyTime(raw *string) string {
	if raw == nil {
		return "-"
	}
	return formatNotifyTime(*raw)
}

func formatNotifyTime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "-"
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed.In(time.Local).Format(conf.TimeFormat)
	}
	return raw
}

func valueOrDash(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "-"
	}
	return value
}

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
