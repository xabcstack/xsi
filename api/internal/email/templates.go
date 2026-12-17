package email

// buildEmailTemplate 构建邮件基础结构
// 已优化: 添加语义化HTML和ARIA标签
func buildEmailTemplate(title, subtitle, body string) string {
	// 使用占位符,稍后在渲染时替换为实际的主题颜色
	subtitleHTML := ""
	if subtitle != "" {
		subtitleHTML = `<p style="margin-top:8px;margin-bottom:0;font-size:14px;line-height:1.6;">` + subtitle + `</p>`
	}
	return `
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0">
  <tr role="banner">
    <td style="padding:32px 24px 24px;text-align:center;background:__HEADER_BG__;background-color:__HEADER_FALLBACK__;color:#ffffff;">
      <h1 style="font-size:24px;font-weight:600;margin:0;" role="heading" aria-level="1">` + title + `</h1>
      ` + subtitleHTML + `
    </td>
  </tr>
  <tr>
    <td style="padding:0;background-color:#ffffff;">
      <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:separate;">
` + body + `
      </table>
    </td>
  </tr>
</table>`
}

// metricsRow 显示两列指标数据
// 已优化: 添加ARIA标签提升可访问性
func metricsRow(leftTitle, leftValue, rightTitle, rightValue string) string {
	return `
        <tr role="row">
          <td style="padding:0 24px 12px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;">
              <tr role="row">
                <td width="50%" style="padding:16px;border:1px solid #e5e7eb;background-color:#f9fafb;" role="cell">
                  <div style="font-size:12px;color:#64748b;text-transform:uppercase;letter-spacing:0.5px;">` + leftTitle + `</div>
                  <div style="margin-top:6px;font-size:20px;color:#111827;font-weight:600;" aria-label="` + leftTitle + ` value">` + leftValue + `</div>
                </td>
                <td width="50%" style="padding:16px;border:1px solid #e5e7eb;border-left:none;background-color:#f9fafb;" role="cell">
                  <div style="font-size:12px;color:#64748b;text-transform:uppercase;letter-spacing:0.5px;">` + rightTitle + `</div>
                  <div style="margin-top:6px;font-size:20px;color:#111827;font-weight:600;" aria-label="` + rightTitle + ` value">` + rightValue + `</div>
                </td>
              </tr>
            </table>
          </td>
        </tr>`
}

// buttonRow 显示操作按钮
// 已优化: 添加 role="button" 和 aria-label
func buttonRow(urlPlaceholder, label string) string {
	return `
        <tr role="row">
          <td style="padding:24px;text-align:center;">
            <a href="` + urlPlaceholder + `"
               style="display:inline-block;padding:12px 24px;background-color:__ACCENT_COLOR__;color:#ffffff;text-decoration:none;border-radius:4px;font-weight:600;font-size:14px;"
               role="button"
               aria-label="` + label + `">` + label + `</a>
          </td>
        </tr>`
}

// noteRow 显示提示或说明文本
// 已优化: 添加 role="note" 提升可访问性
func noteRow(content string) string {
	return `
        <tr role="row">
          <td style="padding:0 24px 24px 24px;font-size:14px;color:#475569;line-height:1.7;" role="note">` + content + `</td>
        </tr>`
}

// qrRow 显示二维码
// 已优化: 改进文案,添加完整的 alt 描述和语义化标签
func qrRow() string {
	return `
        {{if .QrCode}}
        <tr role="row">
          <td style="padding:24px;text-align:center;border-top:1px solid #e5e7eb;">
            <h3 style="font-size:14px;color:#475569;margin:0 0 12px 0;font-weight:normal;" role="heading" aria-level="3">
              需要帮助？扫码联系技术支持 / Need help? Scan to contact support
            </h3>
            <img src="{{.QrCode}}"
                 alt="Technical support QR code - Scan with WeChat or other QR scanner to contact our support team"
                 style="max-width:160px;height:auto;border:1px solid #e5e7eb;border-radius:4px;"
                 role="img" />
          </td>
        </tr>
        {{end}}`
}

func GetWelcomeTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0;">欢迎使用 XAI，{{.Name}}！ (ID <strong>{{.ID}}</strong>)</p>
          </td>
        </tr>
` + metricsRow("初始额度 / Initial Credit", "{{money .CurrencySymbol .CreditGranted}}", "当前余额 / Balance", "{{money .CurrencySymbol .Balance}}") + `
        <tr>
          <td style="padding:12px 24px 24px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px dashed #cbd5f5;background-color:#f8fafc;">
              <tr>
                <td style="padding:16px 20px;font-family:monospace;font-size:16px;color:#1e293b;word-break:break-all;">
                  <div>{{.SecretKey}}</div>
                  <div style="margin-top:8px;">API Base URL: https://{{.Api}}</div>
                </td>
              </tr>
            </table>
            <div style="margin-top:8px;font-size:12px;color:#64748b;" role="note">
              安全提示：请妥善保管 API Key，切勿与他人共享 / Security Notice: Keep your API key secure and never share it.
            </div>
          </td>
        </tr>
        <tr role="row">
          <td style="padding:0 24px 8px 24px;font-size:15px;color:#111827;font-weight:600;" role="heading" aria-level="2">
            快速开始 / Quick start
          </td>
        </tr>
        <tr role="row">
          <td style="padding:0 24px 16px 24px;font-size:14px;color:#475569;line-height:1.7;">
            <ul style="margin:0;padding-left:18px;" role="list">
              {{if not .SingleTenant}}
              <li role="listitem">在配置管理 <a href="https://{{.Admin}}" style="color:__ACCENT_COLOR__;text-decoration:none;" aria-label="Management console">{{.Admin}}</a> 添加第三方 AI API Keys</li>
              {{end}}
              <li role="listitem">在控制台 <a href="https://{{.Manage}}" style="color:__ACCENT_COLOR__;text-decoration:none;" aria-label="Management console">{{.Manage}}</a> {{if .ManageLabel}}{{.ManageLabel}}{{else}}查看账单与用量{{end}}</li>
              <li role="listitem">文档中心: <a href="https://{{.Docs}}" style="color:__ACCENT_COLOR__;text-decoration:none;" aria-label="Documentation center">{{.Docs}}</a></li>
            </ul>
          </td>
        </tr>
` + `
        {{if not .SingleTenant}}
` + noteRow("<strong style=\"color:#dc2626;\">⚠️ 重要提示 / Important Notice:</strong><br>使用 API 服务前，请先配置您的第三方 AI 供应商密钥（OpenAI、Anthropic 等）。<br>Before using the API service, please configure your third-party AI provider keys (OpenAI, Anthropic, etc.).<br><br><strong>快速设置 / Quick Setup:</strong><br>• 访问 <a href=\"https://{{.Admin}}\" style=\"color:__ACCENT_COLOR__;text-decoration:none;\">配置后台 / Admin Portal</a> 添加第三方 API Keys<br>• 查看 <a href=\"https://{{.Docs}}\" style=\"color:__ACCENT_COLOR__;text-decoration:none;\">文档中心 / Documentation</a> 了解更多") + `
        {{end}}
` + `
        {{if .SingleTenant}}
` + buttonRow("https://{{.Manage}}", "前往控制台 / Go to Console") + `
        {{else}}
` + buttonRow("https://{{.Admin}}", "前往控制台 / Go to Console") + `
        {{end}}
` + qrRow()
	return buildEmailTemplate("Welcome to XAI", "", body)
}

func GetBalanceTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">Hello {{.Name}},</p>
            <p style="margin:0;">您的账户余额正在接近提醒阈值。为避免服务中断，请及时关注。<br>Your account balance is approaching the reminder threshold. Please review and top up in time.</p>
          </td>
        </tr>
` + metricsRow("当前余额 / Balance", "{{money .CurrencySymbol .Balance}}", "建议最低 / Recommended", "{{money .CurrencySymbol .UserApiBalance}}") + `
        {{if .Remind}}
` + noteRow("⚠️ 余额低于子账号管理阈值，子账户管理已暂停。充值后达到建议最低值将自动恢复。<br>Sub-account management is paused due to low balance and will resume automatically after top-up.") + `
        {{end}}
` + noteRow("Top up 入口：<a href=\"https://{{.Manage}}\" style=\"color:__ACCENT_COLOR__;text-decoration:none;\">控制台 / Console</a>。建议保持充足余额以保证模型调用连续性。<br>保持余额健康可以避免模型请求失败和限速。") + buttonRow("https://{{.Manage}}", "立即充值 / Add Funds") + qrRow()
	return buildEmailTemplate("Balance Reminder", "余额提醒", body)
}

func GetFundedTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">{{if .IsPositive}}感谢您的充值 / Thank you for topping up{{else}}余额调整通知 / Balance adjusted{{end}}</p>
            <p style="margin:0 0 12px 0;">账户: <strong>{{.Name}}</strong> (ID {{.ID}})</p>
          </td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:separate;">
              <tr>
                <td style="padding:18px;border:1px solid #e5e7eb;background-color:` + `{{if .IsPositive}}#ecfdf5{{else}}#fef2f2{{end}}` + `;text-align:center;">
                  <div style="font-size:12px;color:#64748b;text-transform:uppercase;letter-spacing:0.5px;">金额 / Amount</div>
                  <div style="margin-top:8px;font-size:28px;font-weight:600;color:` + `{{if .IsPositive}}#047857{{else}}#b91c1c{{end}}` + `;">{{if .IsPositive}}+{{end}}{{money .CurrencySymbol .CreditGranted}}</div>
                  {{if .Reference}}<div style="margin-top:8px;font-size:13px;color:#475569;">{{.Reference}}</div>{{end}}
                  {{if and .IsPositive .Expiry}}<div style="margin-top:8px;font-size:12px;color:#64748b;">有效期至 / Valid until {{.Expiry}} (UTC+8)</div>{{end}}
                </td>
              </tr>
            </table>
          </td>
        </tr>
` + metricsRow("最新余额 / Balance", "{{money .CurrencySymbol .Balance}}", "{{if .ThresholdLabel}}{{.ThresholdLabel}}{{else}}建议最低 / Recommended{{end}}", "{{money .CurrencySymbol .UserApiBalance}}") + `
        {{if .CanCreateSubs}}
` + noteRow("🎯 子账户管理已启用。您现在可以创建或调整子账户配额。") + `
        {{else if .ShowPausedNote}}
` + noteRow("⚠️ 子账户管理暂时关闭，充值至阈值后自动恢复。<br>Recharge to re-enable sub-account management.") + `
        {{end}}
` + buttonRow("https://{{.Manage}}", "查看账单 / View Billing") + qrRow()
	return buildEmailTemplate("Account Funding", "账户资金变更通知", body)
}

func GetDeleteTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">账户 {{.Name}} (ID {{.ID}}) 已被删除。</p>
            <p style="margin:0;">All associated API keys and data have been removed.</p>
          </td>
        </tr>
` + noteRow("如需恢复服务，请重新注册并创建新密钥。<br>If this was unexpected, contact support immediately.") + qrRow()
	return buildEmailTemplate("Account Deleted", "账户删除通知", body)
}

func GetSuspendedTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">账户 {{.Name}} (ID {{.ID}}) 的 API 访问已暂停。</p>
            <p style="margin:0;">Due to low balance, requests are temporarily blocked. Please top up to resume service.</p>
          </td>
        </tr>
` + metricsRow("当前余额 / Balance", "{{money .CurrencySymbol .Balance}}", "最低要求 / Minimum", "{{money .CurrencySymbol .UserMinBalance 0}}") + noteRow("充值达到最低要求后，服务会自动恢复。 / Service resumes automatically once the balance is restored.") + buttonRow("https://{{.Manage}}", "立即充值 / Top up now") + qrRow()
	return buildEmailTemplate("Account Suspended", "账户服务暂停", body)
}

func GetInfoTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">我们记录到来自 {{.Name}} (ID {{.ID}}) 的重要调用信息。</p>
          </td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:separate;font-size:13px;color:#475569;">
              <tr>
                <td style="padding:12px;border:1px solid #e5e7eb;background-color:#f8fafc;">
                  <strong>User level:</strong> {{.UserLevel}}<br>
                  <strong>Key level:</strong> {{.KeyLevel}} (ID {{.KeyID}}, Provider {{.KeyProvider}})<br>
                  <strong>Model:</strong> {{.XModel}}<br>
                  <strong>Times:</strong> {{.Times}}<br>
                  <strong>URL:</strong> {{.RequestURL}}<br>
                  <strong>Payload:</strong> {{.RequestBody}}
                </td>
              </tr>
            </table>
          </td>
        </tr>
` + noteRow("请确认调用符合策略与配额限制。 / Ensure the usage complies with your policy and quota.")
	return buildEmailTemplate("Usage Notice", "使用情况通知", body)
}

func GetExpiryTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">账户 {{.Name}} (ID {{.ID}}) 的余额即将用尽。</p>
            <p style="margin:0;">当前余额 / Current balance: {{money .CurrencySymbol .Balance}}</p>
          </td>
        </tr>
` + noteRow("请及时充值以确保服务不中断。 / Top up soon to avoid interruption.") + buttonRow("https://{{.Manage}}", "立即充值 / Add Funds") + qrRow()
	return buildEmailTemplate("Balance Expiry", "余额即将用尽", body)
}

func GetFailoverTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">已为 {{.Name}} (ID {{.ID}}) 执行故障切换。</p>
          </td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:separate;font-size:13px;color:#475569;">
              <tr>
                <td style="padding:12px;border:1px solid #e5e7eb;background-color:#f8fafc;">
                  <strong>Scope:</strong> {{.Scope}}<br>
                  <strong>Model:</strong> {{.Model}}<br>
                  <strong>From:</strong> {{.From}} → <strong>To:</strong> {{.To}}<br>
                  <strong>Threshold:</strong> {{.Threshold}} errors<br>
                  <strong>Triggered at:</strong> {{.TriggeredAt}}<br>
                  <strong>TTL:</strong> {{.TTLMinutes}} minutes
                </td>
              </tr>
            </table>
          </td>
        </tr>
` + noteRow("系统已切换至备用配置，请关注调用表现，系统将在异常恢复后自动切回主路由。")
	return buildEmailTemplate("Failover Notice", "故障切换通知", body)
}

func GetRotationTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">API Key 已轮换。</p>
            <p style="margin:0;">用户 {{.Name}} (ID {{.ID}}) / 邮箱 {{.Email}}</p>
          </td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px dashed #cbd5f5;background-color:#f8fafc;">
              <tr>
                <td style="padding:16px 20px;font-family:monospace;font-size:16px;color:#1e293b;word-break:break-all;">
                  {{.NewKey}}
                </td>
              </tr>
            </table>
          </td>
        </tr>
` + noteRow("账户余额 / Balance: {{money .CurrencySymbol .Balance}}<br>父账户 / Parent: {{.ParentName}} (PID {{.PID}})<br>时间 / Timestamp: {{.Timestamp}}<br>请在应用配置中更新新的 Key。") + qrRow()
	return buildEmailTemplate("Key Rotation", "密钥轮换提醒", body)
}

func GetNewCallerIPTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">你的 API Key 在新的 IP 上被调用。<br>Your API key was used from a new address.</p>
            <p style="margin:0;">用户 {{.Name}} (ID {{.ID}})</p>
          </td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px dashed #cbd5f5;background-color:#f8fafc;">
              <tr>
                <td style="padding:16px 20px;font-family:monospace;font-size:16px;color:#1e293b;word-break:break-all;line-height:1.8;">
                  {{range .IPs}}{{.IP}}{{if .UserAgent}}<br><span style="font-size:13px;color:#64748b;">{{.UserAgent}}</span>{{end}}<br>{{end}}
                </td>
              </tr>
            </table>
          </td>
        </tr>
` + noteRow("时间 / Timestamp: {{.Timestamp}}<br>如果是你本人或你的服务，无需处理。If this was you or your own service, there is nothing to do.<br>如果不是：请在控制台轮换 API Key，或请上级账号为你设置 IP 白名单。If it was not, rotate your API key in the console, or ask your parent account to set an IP allow-list for you.{{if .Last}}<br>你的调用来源已连续多天变化，之后不再发送此类邮件；控制台的“调用来源”里仍可查看。Your addresses have changed several days in a row, so no further notices of this kind will be sent; the console still lists them.{{end}}")
	return buildEmailTemplate("New IP Notice", "新 IP 调用提醒", body)
}

func GetVerificationTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;text-align:center;line-height:1.7;">
            <p style="margin:0 0 12px 0;">请完成账户激活 / Activate your XAI account</p>
            <p style="margin:0;">点击下方按钮完成激活。如果按钮不可用，请复制下方链接。</p>
          </td>
        </tr>
` + buttonRow("{{.ActivationURL}}", "立即激活 / Activate Now") + `
        <tr>
          <td style="padding:0 24px 24px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px dashed #cbd5f5;background-color:#f8fafc;">
              <tr>
                <td style="padding:16px 20px;font-size:14px;color:#1e293b;line-height:1.6;word-break:break-all;text-align:center;">
                  <a href="{{.ActivationURL}}" style="color:__ACCENT_COLOR__;text-decoration:none;">{{.ActivationURL}}</a>
                </td>
              </tr>
            </table>
            <div style="margin-top:10px;font-size:12px;color:#64748b;text-align:center;">激活链接在 10 分钟内有效 / The activation link expires in 10 minutes.</div>
          </td>
        </tr>
`
	return buildEmailTemplate("Activate Your XAI Account", "完成账户激活", body)
}

func GetGroupBuyFormedTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">拼车团已成团，当前等待管理员发车。</p>
            <p style="margin:0;">请进入管理后台确认资源并点击发车，发车后系统会为团员同步权益。</p>
          </td>
        </tr>
` + metricsRow("团 ID / Group", "#{{.GroupID}}", "进度 / Progress", "{{.Progress}}") + `
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:separate;font-size:13px;color:#475569;">
              <tr>
                <td style="padding:12px;border:1px solid #e5e7eb;background-color:#f8fafc;line-height:1.8;">
                  <strong>店铺 / Tenant:</strong> {{.TenantLabel}}<br>
                  <strong>商品 / Product:</strong> {{.ProductKind}} · {{.ProductCode}}<br>
                  <strong>团长 / Leader:</strong> {{.LeaderUserID}}<br>
                  <strong>Level / Gear:</strong> {{.GroupLevel}} / {{.Gear}}<br>
                  <strong>金额 / Amount:</strong> {{.PerMemberPrice}} / 人，合计 {{.TotalPrice}}<br>
                  <strong>额度 / Credit:</strong> {{.PerMemberCreditAmount}} / 人，合计 {{.TotalCreditAmount}}<br>
                  <strong>成团时间 / Formed at:</strong> {{.FormedAt}}<br>
                  <strong>到期时间 / Expires at:</strong> {{.ExpiresAt}}<br>
                  <strong>事件 / Event:</strong> {{.EventKey}}
                </td>
              </tr>
            </table>
          </td>
        </tr>
        {{if .AdminURL}}
` + buttonRow("{{.AdminURL}}", "去发车 / Launch Group") + `
        {{end}}
` + noteRow("如该团已经发车，可忽略本邮件。重复支付回调和对账补偿会被幂等过滤。")
	return buildEmailTemplate("Group Buy Ready to Launch", "拼车已成团，待管理员发车", body)
}

func GetGroupBuyAutoRefundTemplate() string {
	body := `
	        <tr>
	          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
	            <p style="margin:0 0 12px 0;">系统已执行超期未成团拼车自动退款任务。</p>
	            <p style="margin:0;">请核对微信商户退款状态；失败订单会在下一次每日任务中继续重试。</p>
	          </td>
	        </tr>
	` + metricsRow("已提交 / Submitted", "{{.SubmittedCount}}", "失败 / Failed", "{{.FailedCount}}") + `
	        <tr>
	          <td style="padding:0 24px 16px 24px;">
	            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:separate;font-size:13px;color:#475569;">
	              <tr>
	                <td style="padding:12px;border:1px solid #e5e7eb;background-color:#f8fafc;line-height:1.8;">
	                  <strong>店铺 / Tenant:</strong> {{.TenantLabel}}<br>
	                  <strong>运行日期 / Run date:</strong> {{.RunDate}}<br>
	                  <strong>运行时间 / Run at:</strong> {{.RunAt}}<br>
	                  <strong>处理数量 / Attempted:</strong> {{.AttemptedCount}}<br>
	                  <strong>退款金额 / Total refund:</strong> {{.TotalRefund}}<br>
	                  <strong>事件 / Event:</strong> {{.EventKey}}
	                </td>
	              </tr>
	            </table>
	          </td>
	        </tr>
	        <tr>
	          <td style="padding:0 24px 16px 24px;">
	            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;font-size:12px;color:#334155;">
	              <tr>
	                <th align="left" style="padding:8px;border-bottom:1px solid #e5e7eb;">订单</th>
	                <th align="left" style="padding:8px;border-bottom:1px solid #e5e7eb;">团</th>
	                <th align="left" style="padding:8px;border-bottom:1px solid #e5e7eb;">退款</th>
	                <th align="left" style="padding:8px;border-bottom:1px solid #e5e7eb;">状态</th>
	              </tr>
	              {{range .Orders}}
	              <tr>
	                <td style="padding:8px;border-bottom:1px solid #f1f5f9;line-height:1.6;">#{{.OrderID}}<br>{{.OutTradeNo}}</td>
	                <td style="padding:8px;border-bottom:1px solid #f1f5f9;">#{{.GroupID}}</td>
	                <td style="padding:8px;border-bottom:1px solid #f1f5f9;line-height:1.6;">{{.RefundAmount}}<br>{{.OutRefundNo}}</td>
	                <td style="padding:8px;border-bottom:1px solid #f1f5f9;line-height:1.6;">{{.Status}}{{if ne .Error "-"}}<br>{{.Error}}{{end}}</td>
	              </tr>
	              {{end}}
	            </table>
	          </td>
	        </tr>
	        {{if .AdminURL}}
	` + buttonRow("{{.AdminURL}}", "查看退款 / Review Refunds") + `
	        {{end}}
	` + noteRow("本邮件是敏感资金操作通知。若有失败订单，请检查微信商户余额、渠道规则或本地退款条件。")
	return buildEmailTemplate("Group Buy Auto Refund", "超期拼车自动退款日报", body)
}

func GetFulfillmentDeadTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">支付履约任务已达到安全重试上限并进入 dead 状态。</p>
            <p style="margin:0;">下游权益可能尚未记账。请先按订单号核对接收端记录，确认没有成功处理后再人工补偿，避免重复记账。</p>
          </td>
        </tr>
` + metricsRow("履约任务 / Job", "#{{.JobID}} · {{.JobType}}", "尝试次数 / Attempts", "{{.Attempt}} / {{.MaxAttempts}}") + `
` + metricsRow("订单 / Order", "#{{.OrderID}}", "用户 / User", "#{{.UserID}}") + `
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px solid #fecaca;background-color:#fff7ed;font-size:13px;color:#7c2d12;">
              <tr><td style="padding:12px 16px;line-height:1.8;"><strong>店铺 / Tenant:</strong> {{.TenantLabel}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;"><strong>交易号 / Trade:</strong> {{.OutTradeNo}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;"><strong>商品 / Product:</strong> {{.ProductCode}} · <strong>金额 / Amount:</strong> {{.Amount}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;"><strong>进入 dead:</strong> {{.DeadAt}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;word-break:break-word;"><strong>最后错误 / Last error:</strong> {{.LastError}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;word-break:break-all;"><strong>事件 / Event:</strong> {{.EventKey}}</td></tr>
            </table>
          </td>
        </tr>
        {{if .AdminURL}}
` + buttonRow("{{.AdminURL}}", "检查订单 / Review Order") + `
        {{end}}
` + noteRow("这是关键记账告警。系统选择允许漏记而不冒险重复记账；请勿在缺少远端证据时重复执行履约。")
	return buildEmailTemplate("Fulfillment Dead", "支付履约进入 dead，需核对", body)
}

func GetSubscriptionLevelResetTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;"><strong>系统订阅履约检测到 Level 变化，已自动清空旧额度并重新记入本次订阅额度。</strong></p>
            <p style="margin:0;">这是资金风险告警，请核对订单、套餐策略和用户是否确实完成了升级。</p>
          </td>
        </tr>
` + metricsRow("用户 / User", "#{{.TargetID}} {{.TargetName}}", "订单 / Order", "{{.OrderRef}}") + `
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px solid #fecaca;background-color:#fff7ed;font-size:13px;color:#7c2d12;line-height:1.8;">
              <tr><td style="padding:12px 16px 0;"><strong>用户邮箱 / Email:</strong> {{.TargetEmail}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>Level:</strong> {{.OldLevel}} → {{.NewLevel}} · <strong>Role:</strong> {{.OldRole}} → {{.NewRole}} · <strong>Gear:</strong> {{.OldGear}} → {{.NewGear}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>Factor:</strong> {{.OldFactor}} → {{.NewFactor}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>已用额度 / Credit used:</strong> {{.OldCreditUsed}} → {{.NewCreditUsed}} · <strong>累计充值 / Charge amount:</strong> {{.OldChargeAmount}} → {{.NewChargeAmount}} · <strong>Tier:</strong> {{.OldTier}} → {{.NewTier}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>重置前总额度 / Before total:</strong> {{.BeforeBalance}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>重置前订阅 / Before subscription:</strong> {{.BeforeSubscription}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>重置前 PAYG / Before PAYG:</strong> {{.BeforePayg}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>已清空 / Cleared:</strong> {{.ClearedBalance}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>本次订阅记入 / Granted subscription:</strong> {{.GrantedSubscription}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>重置后总额度 / After total:</strong> {{.AfterBalance}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>重置后订阅 / After subscription:</strong> {{.AfterSubscription}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>重置后 PAYG / After PAYG:</strong> {{.AfterPayg}}</td></tr>
              <tr><td style="padding:0 16px;"><strong>触发时间 / Triggered at:</strong> {{.TriggeredAt}}</td></tr>
              <tr><td style="padding:0 16px 12px;word-break:break-all;"><strong>事件 / Event:</strong> {{.EventKey}}</td></tr>
            </table>
          </td>
        </tr>
` + noteRow("系统只在带有受控订阅履约标记且 Level 实际变化时执行此动作；普通管理员改级、PAYG 充值和退款恢复不会触发。请保留本邮件用于对账。")
	return buildEmailTemplate("Subscription Level Reset", "订阅等级变化与额度重置告警", body)
}

func GetRefundReconcileStaleTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">退款状态长期无法自动确认，或历史资金回放因结果不明确而被安全抑制。</p>
            <p style="margin:0;">请核对微信退款结果、支付订单和下游余额记录。不要在未确认原操作结果前重复扣减或恢复余额。</p>
          </td>
        </tr>
` + metricsRow("退款 / Refund", "#{{.RefundID}}", "对账次数 / Reconcile", "{{.ReconcileAttempt}}") + `
` + metricsRow("订单 / Order", "#{{.OrderID}}", "用户 / User", "#{{.UserID}}") + `
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px solid #fed7aa;background-color:#fffbeb;font-size:13px;color:#78350f;">
              <tr><td style="padding:12px 16px;line-height:1.8;"><strong>店铺 / Tenant:</strong> {{.TenantLabel}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;"><strong>支付交易号 / Trade:</strong> {{.OutTradeNo}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;"><strong>退款单号 / Refund no:</strong> {{.OutRefundNo}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;"><strong>请求退款 / Requested:</strong> {{.RequestedRefund}} · <strong>实际退款 / Actual:</strong> {{.ActualRefund}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;"><strong>请求时间 / Requested at:</strong> {{.RequestedAt}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;"><strong>告警阈值 / Stale after:</strong> {{.StaleAfterHours}} 小时 · <strong>检测时间 / Detected:</strong> {{.DetectedAt}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;word-break:break-word;"><strong>最后错误 / Last error:</strong> {{.LastError}}</td></tr>
              <tr><td style="padding:0 16px 12px;line-height:1.8;word-break:break-all;"><strong>事件 / Event:</strong> {{.EventKey}}</td></tr>
            </table>
          </td>
        </tr>
        {{if .AdminURL}}
` + buttonRow("{{.AdminURL}}", "检查退款 / Review Refund") + `
        {{end}}
` + noteRow("这是敏感资金告警。优先依据微信退款查询和持久化业务标记判定结果，避免多扣、多退或重复恢复。")
	return buildEmailTemplate("Refund Reconcile Stale", "退款对账长期未决，需核对", body)
}

func GetRevenueDailyReportTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0;">本邮件统计昨日完整自然日，并给出本月截至昨日的累计收入。</p>
          </td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;font-size:13px;color:#475569;line-height:1.8;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px solid #e5e7eb;background-color:#f8fafc;">
              <tr><td style="padding:12px 16px;"><strong>来源 / Source:</strong> {{.Source}}</td></tr>
              <tr><td style="padding:0 16px 12px;"><strong>范围 / Scope:</strong> {{.ScopeLabel}}{{if .TenantLabel}} · {{.TenantLabel}}{{end}}</td></tr>
              <tr><td style="padding:0 16px 12px;"><strong>昨日 / Yesterday:</strong> {{.ReportDate}}</td></tr>
              <tr><td style="padding:0 16px 12px;"><strong>本月 / Month:</strong> {{.MonthRange}}</td></tr>
              <tr><td style="padding:0 16px 12px;"><strong>币种 / Currency:</strong> {{.CurrencyLabel}} · <strong>时区 / Timezone:</strong> {{.TimezoneLabel}}</td></tr>
            </table>
          </td>
        </tr>
` + metricsRow("昨日净收入 / Yesterday Net", "{{.Yesterday.NetPaid}}", "本月净收入 / Month Net", "{{.Month.NetPaid}}") + `
` + metricsRow("昨日收款 / Yesterday Gross", "{{.Yesterday.GrossPaid}}", "本月收款 / Month Gross", "{{.Month.GrossPaid}}") + `
` + metricsRow("昨日退款 / Yesterday Refund", "{{.Yesterday.Refunded}}", "本月退款 / Month Refund", "{{.Month.Refunded}}") + `
` + metricsRow("昨日订单 / Yesterday Orders", "{{.Yesterday.PaidOrders}}", "本月订单 / Month Orders", "{{.Month.PaidOrders}}") + `
` + metricsRow("昨日客单价 / Yesterday AOV", "{{.Yesterday.AverageOrder}}", "本月客单价 / Month AOV", "{{.Month.AverageOrder}}") + `
        {{if not .HasMonthCompleteDays}}
` + noteRow("本月还没有完整自然日，因此本月累计按 0 展示。") + `
        {{end}}
        {{if .DailyRows}}
        <tr>
          <td style="padding:12px 24px 8px;font-size:15px;font-weight:600;color:#111827;">本月每日收入明细</td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;font-size:12px;color:#334155;">
              <tr>
                <th align="left" style="padding:8px;border-bottom:1px solid #e5e7eb;">日期</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">收款</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">退款</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">净收入</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">订单</th>
              </tr>
              {{range .DailyRows}}
              <tr>
                <td style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.Date}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.GrossPaid}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.Refunded}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;font-weight:600;color:#047857;">{{.NetPaid}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.PaidOrders}}</td>
              </tr>
              {{end}}
            </table>
          </td>
        </tr>
        {{end}}
        {{if .TenantRows}}
        <tr>
          <td style="padding:12px 24px 8px;font-size:15px;font-weight:600;color:#111827;">店铺收入 Top</td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;font-size:12px;color:#334155;">
              <tr>
                <th align="left" style="padding:8px;border-bottom:1px solid #e5e7eb;">店铺</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">净收入</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">收款</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">订单</th>
              </tr>
              {{range .TenantRows}}
              <tr>
                <td style="padding:8px;border-bottom:1px solid #f1f5f9;line-height:1.5;">{{.Tenant}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;font-weight:600;">{{.NetPaid}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.GrossPaid}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.PaidOrders}}</td>
              </tr>
              {{end}}
            </table>
          </td>
        </tr>
        {{end}}
        {{if .ProductRows}}
        <tr>
          <td style="padding:12px 24px 8px;font-size:15px;font-weight:600;color:#111827;">商品收入 Top</td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;font-size:12px;color:#334155;">
              <tr>
                <th align="left" style="padding:8px;border-bottom:1px solid #e5e7eb;">商品</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">净收入</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">收款</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">订单</th>
              </tr>
              {{range .ProductRows}}
              <tr>
                <td style="padding:8px;border-bottom:1px solid #f1f5f9;line-height:1.5;">{{.Label}}<br><span style="color:#64748b;">{{.Kind}} · {{.Code}}</span></td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;font-weight:600;">{{.NetPaid}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.GrossPaid}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.PaidOrders}}</td>
              </tr>
              {{end}}
            </table>
          </td>
        </tr>
        {{end}}
        {{if .UserRows}}
        <tr>
          <td style="padding:12px 24px 8px;font-size:15px;font-weight:600;color:#111827;">支付用户 Top</td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;font-size:12px;color:#334155;">
              <tr>
                <th align="left" style="padding:8px;border-bottom:1px solid #e5e7eb;">用户</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">净支付</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">订单</th>
                <th align="right" style="padding:8px;border-bottom:1px solid #e5e7eb;">客单价</th>
              </tr>
              {{range .UserRows}}
              <tr>
                <td style="padding:8px;border-bottom:1px solid #f1f5f9;line-height:1.5;">#{{.Rank}} {{.User}}<br><span style="color:#64748b;">{{.Tenant}}</span></td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;font-weight:600;">{{.NetPaid}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.PaidOrders}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.AverageOrder}}</td>
              </tr>
              {{end}}
            </table>
          </td>
        </tr>
        {{end}}
        {{if .KindRows}}
        <tr>
          <td style="padding:12px 24px 8px;font-size:15px;font-weight:600;color:#111827;">商品类型分布</td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;font-size:12px;color:#334155;">
              {{range .KindRows}}
              <tr>
                <td style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.Label}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;font-weight:600;">{{.NetPaid}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.PaidOrders}} 单</td>
              </tr>
              {{end}}
            </table>
          </td>
        </tr>
        {{end}}
        {{if .MethodRows}}
        <tr>
          <td style="padding:12px 24px 8px;font-size:15px;font-weight:600;color:#111827;">支付方式分布</td>
        </tr>
        <tr>
          <td style="padding:0 24px 16px 24px;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;font-size:12px;color:#334155;">
              {{range .MethodRows}}
              <tr>
                <td style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.Method}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;font-weight:600;">{{.NetPaid}}</td>
                <td align="right" style="padding:8px;border-bottom:1px solid #f1f5f9;">{{.PaidOrders}} 单</td>
              </tr>
              {{end}}
            </table>
          </td>
        </tr>
        {{end}}
        {{if .AdminURL}}
` + buttonRow("{{.AdminURL}}", "查看收入统计 / Open Revenue Dashboard") + `
        {{end}}
` + noteRow("统计口径：收款按支付成功时间，退款按退款成功落地时间；净收入 = 收款 - 实际退款。<br>Event: {{.EventKey}} · Generated: {{.GeneratedAt}}")
	return buildEmailTemplate("Revenue Daily Report", "收入日报", body)
}

func GetInvoiceCompletedTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">{{.Name}}，您的发票已开具完成。</p>
            <p style="margin:0;">订单 <strong>{{.OutTradeNo}}</strong> 对应的发票可通过下方按钮下载。</p>
          </td>
        </tr>
` + metricsRow("发票金额 / Amount", "{{.Amount}}", "发票类型 / Type", "{{.InvoiceType}}") + `
        <tr role="row">
          <td style="padding:0 24px 16px 24px;font-size:14px;color:#475569;line-height:1.7;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px solid #e5e7eb;background-color:#f9fafb;">
              <tr><td style="padding:12px 16px;"><strong>抬头：</strong>{{.CompanyName}}</td></tr>
              <tr><td style="padding:0 16px 12px;"><strong>税号：</strong>{{.TaxNo}}</td></tr>
              {{if .CompletedAt}}<tr><td style="padding:0 16px 12px;"><strong>完成时间：</strong>{{.CompletedAt}} (UTC+8)</td></tr>{{end}}
            </table>
          </td>
        </tr>
` + buttonRow("{{.InvoiceURL}}", "下载发票 / Download Invoice") + noteRow("发票链接通常有有效期限制，请及时下载并妥善保存。<br>Invoice links may expire; please download and save a copy promptly.<br>如链接无法打开，请在控制台的充值历史中重新进入订单下载发票。<br>If the link does not open, download it again from Recharge History in the console.")
	return buildEmailTemplate("Invoice Ready", "发票下载提醒", body)
}

func GetDigitalDeliveryTemplate() string {
	body := `
        <tr>
          <td style="padding:28px 24px 12px;font-size:16px;color:#111827;line-height:1.7;">
            <p style="margin:0 0 12px 0;">{{.Name}}，您购买的数字商品已交付。</p>
	            <p style="margin:0;">订单 <strong>{{.OutTradeNo}}</strong> 的交付正文如下，请及时保存。</p>
          </td>
        </tr>
` + metricsRow("商品 / Product", "{{.ProductName}}", "金额 / Amount", "{{.Amount}}") + `
        <tr role="row">
          <td style="padding:0 24px 16px 24px;font-size:14px;color:#475569;line-height:1.7;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px solid #e5e7eb;background-color:#f9fafb;">
              <tr><td style="padding:12px 16px;"><strong>商品代码：</strong>{{.ProductCode}}</td></tr>
              {{if .DeliveredAt}}<tr><td style="padding:0 16px 12px;"><strong>交付时间：</strong>{{.DeliveredAt}} (UTC+8)</td></tr>{{end}}
            </table>
          </td>
        </tr>
        <tr role="row">
          <td style="padding:0 24px 16px 24px;">
            <pre style="margin:0;padding:16px;border:1px solid #dbeafe;background-color:#f8fafc;border-radius:6px;font-family:ui-monospace,SFMono-Regular,Menlo,Monaco,Consolas,'Liberation Mono','Courier New',monospace;font-size:13px;line-height:1.6;color:#111827;white-space:pre-wrap;word-break:break-word;">{{.DeliveryContent}}</pre>
          </td>
        </tr>
	` + noteRow("这封邮件包含数字商品交付正文，请勿转发给无关人员。若内容无法使用，请带上订单号联系技术支持。")
	return buildEmailTemplate("Digital Delivery", "数字商品交付", body)
}

func GetAllTemplates() map[string]func() string {
	return map[string]func() string{
		"welcome":                GetWelcomeTemplate,
		"balance":                GetBalanceTemplate,
		"funded":                 GetFundedTemplate,
		"delete":                 GetDeleteTemplate,
		"suspended":              GetSuspendedTemplate,
		"info":                   GetInfoTemplate,
		"expiry":                 GetExpiryTemplate,
		"failover":               GetFailoverTemplate,
		"rotation":               GetRotationTemplate,
		"newCallerIP":            GetNewCallerIPTemplate,
		"verification":           GetVerificationTemplate,
		"groupBuyFormed":         GetGroupBuyFormedTemplate,
		"groupBuyAutoRefund":     GetGroupBuyAutoRefundTemplate,
		"fulfillmentDead":        GetFulfillmentDeadTemplate,
		"subscriptionLevelReset": GetSubscriptionLevelResetTemplate,
		"refundReconcileStale":   GetRefundReconcileStaleTemplate,
		"revenueDailyReport":     GetRevenueDailyReportTemplate,
		"invoiceCompleted":       GetInvoiceCompletedTemplate,
		"digitalDelivery":        GetDigitalDeliveryTemplate,
	}
}
