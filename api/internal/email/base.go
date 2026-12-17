package email

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"strings"
	"time"
)

type Theme struct {
	Background string
	Fallback   string
	Accent     string
}

var themes = map[string]Theme{
	"welcome":                {Background: "linear-gradient(135deg, #2563eb 0%, #4f46e5 100%)", Fallback: "#2563eb", Accent: "#2563eb"},
	"balance":                {Background: "linear-gradient(135deg, #f97316 0%, #ea580c 100%)", Fallback: "#f97316", Accent: "#f97316"},
	"funded":                 {Background: "linear-gradient(135deg, #059669 0%, #047857 100%)", Fallback: "#059669", Accent: "#059669"},
	"delete":                 {Background: "linear-gradient(135deg, #dc2626 0%, #b91c1c 100%)", Fallback: "#dc2626", Accent: "#dc2626"},
	"suspended":              {Background: "linear-gradient(135deg, #f59e0b 0%, #d97706 100%)", Fallback: "#f59e0b", Accent: "#f59e0b"},
	"info":                   {Background: "linear-gradient(135deg, #0891b2 0%, #0e7490 100%)", Fallback: "#0891b2", Accent: "#0891b2"},
	"expiry":                 {Background: "linear-gradient(135deg, #ef4444 0%, #b91c1c 100%)", Fallback: "#ef4444", Accent: "#ef4444"},
	"rotation":               {Background: "linear-gradient(135deg, #2563eb 0%, #4f46e5 100%)", Fallback: "#2563eb", Accent: "#2563eb"},
	"verification":           {Background: "linear-gradient(135deg, #2563eb 0%, #4f46e5 100%)", Fallback: "#2563eb", Accent: "#2563eb"},
	"failover":               {Background: "linear-gradient(135deg, #f97316 0%, #ec4899 100%)", Fallback: "#f97316", Accent: "#f97316"},
	"groupBuyFormed":         {Background: "linear-gradient(135deg, #0891b2 0%, #0f766e 100%)", Fallback: "#0891b2", Accent: "#0891b2"},
	"fulfillmentDead":        {Background: "linear-gradient(135deg, #dc2626 0%, #ea580c 100%)", Fallback: "#dc2626", Accent: "#dc2626"},
	"subscriptionLevelReset": {Background: "linear-gradient(135deg, #b91c1c 0%, #c2410c 100%)", Fallback: "#b91c1c", Accent: "#b91c1c"},
	"refundReconcileStale":   {Background: "linear-gradient(135deg, #d97706 0%, #dc2626 100%)", Fallback: "#d97706", Accent: "#d97706"},
	"digitalDelivery":        {Background: "linear-gradient(135deg, #0f766e 0%, #2563eb 100%)", Fallback: "#0f766e", Accent: "#0f766e"},
	"revenueDailyReport":     {Background: "linear-gradient(135deg, #047857 0%, #0369a1 100%)", Fallback: "#047857", Accent: "#047857"},
}

func GetTheme(emailType string) Theme {
	if theme, ok := themes[emailType]; ok {
		return theme
	}
	return Theme{Background: "linear-gradient(135deg, #2563eb 0%, #4f46e5 100%)", Fallback: "#2563eb", Accent: "#2563eb"}
}

// BaseTemplate 使用语义化HTML和ARIA标签增强可访问性
const BaseTemplate = `<!DOCTYPE html>
<html lang="zh" xml:lang="zh">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<meta name="color-scheme" content="light">
<meta name="supported-color-schemes" content="light">
<title>{{.Title}}</title>
<!--[if mso]>
<style type="text/css">
table { border-collapse: collapse; }
</style>
<![endif]-->
</head>
<body style="margin:0;padding:0;background-color:#f3f4f6;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,'Helvetica Neue',Arial,sans-serif;">
  <div role="article" aria-roledescription="email" aria-label="{{.Title}}" style="width:100%;background-color:#f3f4f6;">
    <center style="width:100%;background-color:#f3f4f6;">
      <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:0 auto;background-color:#f3f4f6;">
        <tr>
          <td align="center" style="padding:24px 16px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:600px;width:100%;border-collapse:separate;background-color:#ffffff;border-radius:12px;border:1px solid #e2e8f0;">
              <tr>
                <td style="padding:0;">
                  {{.Content}}
                </td>
              </tr>
            </table>
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:600px;width:100%;margin-top:20px;border-collapse:separate;">
              <tr>
                <td align="center" style="padding:16px 24px;font-size:13px;color:#64748b;background-color:#f9fafb;border-radius:10px;border:1px solid #e2e8f0;" role="contentinfo">
                  <div style="margin-bottom:8px;font-weight:500;color:#475569;">
                    © 2022-{{.Year}} <a href="https://{{.Svc}}" style="color:{{.Theme.Accent}};text-decoration:none;font-weight:600;" aria-label="{{.Svc}} homepage">{{.Svc}}</a>
                  </div>
                </td>
              </tr>
            </table>
          </td>
        </tr>
      </table>
    </center>
  </div>
</body>
</html>`

// RenderContext 统一的渲染上下文,包含主题和所有必要数据
type RenderContext struct {
	Theme   Theme
	Title   string
	Content template.HTML
	Year    string
	Svc     string
}

// RenderTemplate 渲染函数,先进行字符串替换再渲染模板
func RenderTemplate(theme Theme, title, content string) (string, error) {
	// 第一步:替换内容中的占位符
	content = strings.ReplaceAll(content, "__HEADER_BG__", theme.Background)
	content = strings.ReplaceAll(content, "__HEADER_FALLBACK__", theme.Fallback)
	content = strings.ReplaceAll(content, "__ACCENT_COLOR__", theme.Accent)

	// 创建主模板并解析基础模板
	tmpl := template.New("email").Funcs(ParseFuncMap)

	// 解析基础模板
	tmpl, err := tmpl.Parse(BaseTemplate)
	if err != nil {
		return "", fmt.Errorf("failed to parse base template: %w", err)
	}

	// 准备渲染上下文
	defaultYear := fmt.Sprintf("%d", time.Now().Year())
	ctx := RenderContext{
		Theme:   theme,
		Title:   title,
		Content: template.HTML(content),
		Year:    strings.TrimSpace(GetEnv("EMAIL_FOOTER_YEAR", defaultYear)),
		Svc:     strings.TrimSpace(GetEnv("XAI_SVC", "xsicontrol.com")),
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, ctx); err != nil {
		return "", fmt.Errorf("failed to execute template: %w", err)
	}

	return buf.String(), nil
}

// ParseFuncMap 模板函数映射
var ParseFuncMap = template.FuncMap{
	"printf": fmt.Sprintf,
	"money":  formatMoney,
}

func formatMoney(symbol string, amount float64, decimals ...int) string {
	precision := 2
	if len(decimals) > 0 {
		precision = decimals[0]
	}
	if precision < 0 {
		precision = 0
	} else if precision > 8 {
		precision = 8
	}
	if amount == 0 {
		amount = 0
	}
	return fmt.Sprintf("%s%.*f", normalizeCurrencySymbol(symbol), precision, amount)
}

func normalizeCurrencySymbol(symbol string) string {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" {
		return "¥"
	}
	return symbol
}

func GetEnv(key string, defaultValue string) string {
	if value, ok := os.LookupEnv(key); ok {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return defaultValue
}
