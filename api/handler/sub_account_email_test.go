package handler

import (
	"bytes"
	"strings"
	"testing"

	"xsi/conf"
	"xsi/internal/email"
	"xsi/models"
)

func TestBuildSubAccountEmailStateKeepsSubAccountHintsForEligibleRole3(t *testing.T) {
	oldUserAPIBalance := conf.UserApiBalance
	conf.UserApiBalance = 50
	t.Cleanup(func() {
		conf.UserApiBalance = oldUserAPIBalance
	})

	user := &models.User{
		Role:      3,
		TPD:       conf.TPDThreshold + 1,
		UserLimit: 8,
		UserN:     2,
	}

	state := buildSubAccountEmailState(user, 200)
	if state.ManageLabel != manageLabelWithSubAccounts {
		t.Fatalf("expected role 3 manage label %q, got %q", manageLabelWithSubAccounts, state.ManageLabel)
	}
	if state.ThresholdLabel != subAccountThresholdLabel {
		t.Fatalf("expected role 3 threshold label %q, got %q", subAccountThresholdLabel, state.ThresholdLabel)
	}
	if !state.CanCreateSubs {
		t.Fatalf("expected role 3 to keep sub-account creation hints above threshold")
	}
	if state.LowBalanceReminder {
		t.Fatalf("did not expect low-balance reminder above threshold")
	}
}

func TestBuildSubAccountEmailStateKeepsSubAccountHintsForEligibleUser(t *testing.T) {
	oldUserAPIBalance := conf.UserApiBalance
	conf.UserApiBalance = 50
	t.Cleanup(func() {
		conf.UserApiBalance = oldUserAPIBalance
	})

	user := &models.User{
		Role:      2,
		TPD:       conf.TPDThreshold + 1,
		UserLimit: 8,
		UserN:     2,
	}

	highBalanceState := buildSubAccountEmailState(user, 200)
	if highBalanceState.ManageLabel != manageLabelWithSubAccounts {
		t.Fatalf("expected eligible user manage label %q, got %q", manageLabelWithSubAccounts, highBalanceState.ManageLabel)
	}
	if highBalanceState.ThresholdLabel != subAccountThresholdLabel {
		t.Fatalf("expected eligible user threshold label %q, got %q", subAccountThresholdLabel, highBalanceState.ThresholdLabel)
	}
	if !highBalanceState.CanCreateSubs {
		t.Fatalf("expected eligible user to keep sub-account creation hint above threshold")
	}
	if highBalanceState.LowBalanceReminder {
		t.Fatalf("did not expect low-balance reminder above threshold")
	}

	lowBalanceState := buildSubAccountEmailState(user, 20)
	if lowBalanceState.ManageLabel != manageLabelWithSubAccounts {
		t.Fatalf("expected low-balance user manage label %q, got %q", manageLabelWithSubAccounts, lowBalanceState.ManageLabel)
	}
	if lowBalanceState.ThresholdLabel != subAccountThresholdLabel {
		t.Fatalf("expected low-balance user threshold label %q, got %q", subAccountThresholdLabel, lowBalanceState.ThresholdLabel)
	}
	if !lowBalanceState.LowBalanceReminder {
		t.Fatalf("expected eligible user with existing sub-users to receive low-balance reminder")
	}
	if lowBalanceState.CanCreateSubs {
		t.Fatalf("did not expect low-balance user to keep sub-account creation hint")
	}
}

func TestBuildSubAccountEmailStateHidesSubAccountHintsWhenQuotaExhausted(t *testing.T) {
	oldUserAPIBalance := conf.UserApiBalance
	conf.UserApiBalance = 50
	t.Cleanup(func() {
		conf.UserApiBalance = oldUserAPIBalance
	})

	user := &models.User{
		Role:      2,
		TPD:       conf.TPDThreshold + 1,
		UserLimit: 2,
		UserN:     2,
	}

	state := buildSubAccountEmailState(user, 200)
	if state.ManageLabel != manageLabelWithSubAccounts {
		t.Fatalf("expected quota-exhausted manage label %q, got %q", manageLabelWithSubAccounts, state.ManageLabel)
	}
	if state.ThresholdLabel != subAccountThresholdLabel {
		t.Fatalf("expected quota-exhausted threshold label %q, got %q", subAccountThresholdLabel, state.ThresholdLabel)
	}
	if state.CanCreateSubs {
		t.Fatalf("expected quota-exhausted user to lose sub-account creation hint")
	}
	if state.LowBalanceReminder {
		t.Fatalf("expected quota-exhausted user to skip low-balance sub-account reminder")
	}
}

func TestWelcomeTemplateUsesSubAccountManageLabelForRole3(t *testing.T) {
	user := &models.User{
		ID:        7,
		Name:      "role3-user",
		Role:      3,
		TPD:       conf.TPDThreshold + 1,
		UserLimit: 8,
		UserN:     2,
	}
	state := buildSubAccountEmailState(user, 200)
	data := email.WelcomeData{
		BaseData: email.BaseData{
			Docs:        "docs.example.com",
			Api:         "api.example.com",
			Admin:       "admin.example.com",
			Manage:      "manage.example.com",
			ManageLabel: state.ManageLabel,
		},
		Name:           "role3-user",
		ID:             user.ID,
		CreditGranted:  10,
		Balance:        200,
		SecretKey:      "sk-Xvs-test",
		UserApiBalance: conf.UserApiBalance,
	}

	tmpl := emailTemplates["welcome"]
	if tmpl == nil {
		t.Fatalf("welcome template not initialized")
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, wrapDataWithTheme(data, email.GetTheme("welcome"))); err != nil {
		t.Fatalf("failed to render welcome template: %v", err)
	}
	content := buf.String()
	if !strings.Contains(content, manageLabelWithSubAccounts) {
		t.Fatalf("expected welcome template to render sub-account manage label, got %s", content)
	}
	if strings.Contains(content, manageLabelWithoutSubAccounts) {
		t.Fatalf("did not expect welcome template to render generic manage label for role 3")
	}
}

func TestFundedTemplateOmitsSubAccountHintsWhenQuotaExhausted(t *testing.T) {
	oldUserAPIBalance := conf.UserApiBalance
	conf.UserApiBalance = 50
	t.Cleanup(func() {
		conf.UserApiBalance = oldUserAPIBalance
	})

	user := &models.User{
		ID:        8,
		Name:      "quota-full",
		Role:      2,
		TPD:       conf.TPDThreshold + 1,
		UserLimit: 2,
		UserN:     2,
	}
	state := buildSubAccountEmailState(user, 200)
	data := email.FundedData{
		BaseData: email.BaseData{
			Manage: "manage.example.com",
		},
		Name:           "quota-full",
		ID:             user.ID,
		CreditGranted:  -10,
		Balance:        200,
		UserApiBalance: conf.UserApiBalance,
		IsPositive:     false,
		CanCreateSubs:  state.CanCreateSubs,
		ShowPausedNote: state.LowBalanceReminder,
		ThresholdLabel: state.ThresholdLabel,
	}

	tmpl := emailTemplates["funded"]
	if tmpl == nil {
		t.Fatalf("funded template not initialized")
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, wrapDataWithTheme(data, email.GetTheme("funded"))); err != nil {
		t.Fatalf("failed to render funded template: %v", err)
	}
	content := buf.String()
	if strings.Contains(content, "子账户管理已启用") {
		t.Fatalf("did not expect funded template to render enabled hint when quota is exhausted")
	}
	if strings.Contains(content, "子账户管理暂时关闭") {
		t.Fatalf("did not expect funded template to render paused hint when quota is exhausted")
	}
	if !strings.Contains(content, subAccountThresholdLabel) {
		t.Fatalf("expected funded template to keep sub-account threshold label, got %s", content)
	}
}

func TestEmailsShowBalancesInCNYWhateverTheFactor(t *testing.T) {
	newHandlerTestEnv(t)
	data := email.FundedData{
		BaseData: email.BaseData{
			Manage: "manage.example.com",
		},
		Name:           "currency-user",
		ID:             99,
		CreditGranted:  12.34,
		Balance:        56.78,
		UserApiBalance: 90,
		IsPositive:     true,
		ThresholdLabel: recommendedBalanceLabel,
	}

	for _, user := range []*models.User{nil, {ID: 99, OID: 1, Factor: 1}, {ID: 99, OID: 1, Factor: 0.6}} {
		prepared, err := prepareTemplateEmail(user, []string{"currency@example.com"}, "Funded", "funded", data)
		if err != nil {
			t.Fatalf("prepare funded email: %v", err)
		}
		for _, want := range []string{"+¥12.34", "¥56.78", "¥90.00"} {
			if !strings.Contains(prepared.payload.HTML, want) {
				t.Fatalf("expected funded email to contain %q, got %s", want, prepared.payload.HTML)
			}
		}
		if strings.Contains(prepared.payload.HTML, "$56.78") {
			t.Fatalf("did not expect a dollar balance in the funded email: %s", prepared.payload.HTML)
		}
	}
}
