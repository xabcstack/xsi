package email

import (
	"bytes"
	"html/template"
	"strings"
	"testing"
)

func TestFundedTemplateUsesInjectedCurrencySymbol(t *testing.T) {
	tmpl, err := template.New("funded").Funcs(ParseFuncMap).Parse(GetFundedTemplate())
	if err != nil {
		t.Fatalf("failed to parse funded template: %v", err)
	}

	tests := []struct {
		name       string
		symbol     string
		want       []string
		unexpected []string
	}{
		{
			name:       "usd",
			symbol:     "$",
			want:       []string{"+$12.34", "$56.78", "$90.00"},
			unexpected: []string{"+¥12.34", "¥56.78"},
		},
		{
			name:       "cny",
			symbol:     "¥",
			want:       []string{"+¥12.34", "¥56.78", "¥90.00"},
			unexpected: []string{"+$12.34", "$56.78"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := map[string]interface{}{
				"CurrencySymbol": tt.symbol,
				"Manage":         "manage.example.com",
				"Name":           "currency-user",
				"ID":             uint(99),
				"CreditGranted":  12.34,
				"Balance":        56.78,
				"UserApiBalance": 90.0,
				"IsPositive":     true,
				"ThresholdLabel": "建议最低 / Recommended",
			}

			var buf bytes.Buffer
			if err := tmpl.Execute(&buf, data); err != nil {
				t.Fatalf("failed to execute funded template: %v", err)
			}
			content := buf.String()
			for _, want := range tt.want {
				if !strings.Contains(content, want) {
					t.Fatalf("expected rendered funded template to contain %q, got %s", want, content)
				}
			}
			for _, unexpected := range tt.unexpected {
				if strings.Contains(content, unexpected) {
					t.Fatalf("did not expect rendered funded template to contain %q, got %s", unexpected, content)
				}
			}
		})
	}
}

func TestAllTemplatesParseWithSharedFuncMap(t *testing.T) {
	for name, getTemplate := range GetAllTemplates() {
		t.Run(name, func(t *testing.T) {
			if _, err := template.New(name).Funcs(ParseFuncMap).Parse(getTemplate()); err != nil {
				t.Fatalf("failed to parse template %q: %v", name, err)
			}
		})
	}
}

func TestRevenueDailyReportTemplateRendersSample(t *testing.T) {
	tmpl, err := template.New("revenueDailyReport").Funcs(ParseFuncMap).Parse(GetRevenueDailyReportTemplate())
	if err != nil {
		t.Fatalf("failed to parse revenue daily report template: %v", err)
	}

	data := RevenueDailyReportData{
		BaseData: BaseData{
			Svc:    "svc.example.com",
			Admin:  "admin.example.com",
			Manage: "manage.example.com",
			Year:   2026,
		},
		Source:        "ypay",
		ScopeLabel:    "全部店铺",
		TenantLabel:   "平台 / platform",
		ReportDate:    "2026-06-05",
		MonthRange:    "2026-06-01 ~ 2026-06-05",
		TimezoneLabel: "UTC+8",
		GeneratedAt:   "2026-06-06 06:00:00",
		CurrencyLabel: "CNY (¥)",
		Yesterday: RevenueReportSummaryData{
			GrossPaid:      "¥156.78",
			Refunded:       "¥33.33",
			NetPaid:        "¥123.45",
			PaidOrders:     "8",
			AverageOrder:   "¥19.59",
			RefundedOrders: "1",
		},
		Month: RevenueReportSummaryData{
			GrossPaid:      "¥567.89",
			Refunded:       "¥67.89",
			NetPaid:        "¥500.00",
			PaidOrders:     "28",
			AverageOrder:   "¥20.28",
			RefundedOrders: "3",
		},
		DailyRows: []RevenueReportDailyRowData{
			{Date: "2026-06-05", GrossPaid: "¥156.78", Refunded: "¥33.33", NetPaid: "¥123.45", PaidOrders: "8"},
		},
		TenantRows: []RevenueReportTenantRowData{
			{Tenant: "平台 / platform", GrossPaid: "¥156.78", NetPaid: "¥123.45", PaidOrders: "8"},
		},
		ProductRows: []RevenueReportBreakdownRowData{
			{Label: "Pro Plan", Kind: "订阅", Code: "pro", GrossPaid: "¥100.00", NetPaid: "¥90.00", PaidOrders: "5"},
		},
		KindRows: []RevenueReportBreakdownRowData{
			{Label: "订阅", NetPaid: "¥90.00", PaidOrders: "5"},
		},
		MethodRows: []RevenueReportMethodRowData{
			{Method: "Native", NetPaid: "¥123.45", PaidOrders: "8"},
		},
		UserRows: []RevenueReportUserRowData{
			{Rank: 1, User: "#1001", Tenant: "平台 / platform", NetPaid: "¥123.45", PaidOrders: "8", AverageOrder: "¥15.43"},
		},
		AdminURL:             "https://admin.example.com",
		EventKey:             "revenue_daily_report:ypay:platform:2026-06-05",
		HasMonthCompleteDays: true,
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		t.Fatalf("failed to execute revenue daily report template: %v", err)
	}
	content := buf.String()
	for _, want := range []string{
		"本邮件统计昨日完整自然日",
		"¥123.45",
		"本月每日收入明细",
		"商品收入 Top",
		"订阅",
		"查看收入统计 / Open Revenue Dashboard",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("expected rendered revenue report to contain %q, got %s", want, content)
		}
	}

	finalHTML, err := RenderTemplate(GetTheme("revenueDailyReport"), "收入日报 ypay", content)
	if err != nil {
		t.Fatalf("failed to render final revenue daily report HTML: %v", err)
	}
	if !strings.Contains(finalHTML, "Revenue Daily Report") {
		t.Fatalf("expected final HTML to contain revenue title, got %s", finalHTML)
	}
}

func TestSubscriptionLevelResetTemplateRendersAuditFields(t *testing.T) {
	tmpl, err := template.New("subscriptionLevelReset").Funcs(ParseFuncMap).Parse(GetSubscriptionLevelResetTemplate())
	if err != nil {
		t.Fatalf("failed to parse subscription level reset template: %v", err)
	}

	data := SubscriptionLevelResetData{
		TargetName:          "level-reset-user",
		TargetEmail:         "user@example.com",
		TargetID:            42,
		OrderRef:            "ORDER-LEVEL-42",
		EventKey:            "subscription-level-reset:42:ORDER-LEVEL-42",
		TriggeredAt:         "2026-08-01 12:00:00",
		OldLevel:            1,
		NewLevel:            2,
		OldRole:             2,
		NewRole:             3,
		OldGear:             1,
		NewGear:             2,
		OldFactor:           "1.000000",
		NewFactor:           "0.800000",
		OldCreditUsed:       "7.00",
		NewCreditUsed:       "8.00",
		OldChargeAmount:     "900.00",
		NewChargeAmount:     "980.00",
		OldTier:             1,
		NewTier:             2,
		BeforeBalance:       "150.00",
		BeforeSubscription:  "100.00",
		BeforePayg:          "50.00",
		ClearedBalance:      "150.00",
		GrantedSubscription: "80.00",
		AfterBalance:        "80.00",
		AfterSubscription:   "80.00",
		AfterPayg:           "0.00",
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		t.Fatalf("failed to execute subscription level reset template: %v", err)
	}
	content := buf.String()
	for _, want := range []string{
		"ORDER-LEVEL-42",
		"1 → 2",
		"150.00",
		"80.00",
		"900.00",
		"980.00",
		"subscription-level-reset:42:ORDER-LEVEL-42",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("expected subscription reset template to contain %q, got %s", want, content)
		}
	}
}

func TestNewCallerIPTemplateNamesTheAddresses(t *testing.T) {
	tmpl, err := template.New("newCallerIP").Funcs(ParseFuncMap).Parse(GetNewCallerIPTemplate())
	if err != nil {
		t.Fatalf("failed to parse new caller IP template: %v", err)
	}

	data := NewCallerIPData{
		Name:      "dev-a",
		ID:        42,
		IPs:       []NewCallerIP{{IP: "203.0.113.7", UserAgent: "codex_cli_rs/0.130.0 <b>"}, {IP: "2001:db8:1:2::/64"}},
		Timestamp: "2026-11-27 12:00:00",
	}
	render := func() string {
		var out strings.Builder
		if err := tmpl.Execute(&out, data); err != nil {
			t.Fatalf("failed to render new caller IP template: %v", err)
		}
		return out.String()
	}

	content := render()
	if strings.Contains(content, "<b>") {
		t.Fatal("the user agent is not escaped")
	}
	for _, expected := range []string{"203.0.113.7", "codex_cli_rs/0.130.0 &lt;b&gt;", "2001:db8:1:2::/64", "dev-a", "2026-11-27 12:00:00"} {
		if !strings.Contains(content, expected) {
			t.Fatalf("expected rendered template to contain %q", expected)
		}
	}
	if strings.Contains(content, "no further notices") {
		t.Fatal("an ordinary notice says the notices stop")
	}

	data.Last = true
	if !strings.Contains(render(), "no further notices") {
		t.Fatal("the last notice does not say the notices stop")
	}
}
