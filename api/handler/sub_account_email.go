package handler

import (
	"xsi/conf"
	"xsi/models"
)

const (
	manageLabelWithSubAccounts    = "查看账单与子账号"
	manageLabelWithoutSubAccounts = "查看账单与用量"
	subAccountThresholdLabel      = "开启子账号阈值 / Enable Sub-account"
	recommendedBalanceLabel       = "建议最低 / Recommended"
)

type subAccountEmailState struct {
	CanCreateSubs      bool
	LowBalanceReminder bool
	ManageLabel        string
	ThresholdLabel     string
}

func hasSubAccountEmailScope(user *models.User) bool {
	if user == nil {
		return false
	}
	if isRoot(user) {
		return true
	}
	if user.TPD <= conf.TPDThreshold {
		return false
	}
	return user.UserLimit > 0 || user.UserN > 0
}

func buildSubAccountEmailState(user *models.User, balance float64) subAccountEmailState {
	state := subAccountEmailState{
		ManageLabel:    manageLabelWithoutSubAccounts,
		ThresholdLabel: recommendedBalanceLabel,
	}
	if !hasSubAccountEmailScope(user) {
		return state
	}

	state.ManageLabel = manageLabelWithSubAccounts
	state.ThresholdLabel = subAccountThresholdLabel
	state.CanCreateSubs, _ = canCreateSubUsers(user, balance)
	if !isRoot(user) {
		state.LowBalanceReminder = user.UserN > 0 && balance < conf.UserApiBalance
	}
	return state
}

func shouldSendSubAccountBalanceReminder(user *models.User, balance float64) bool {
	return buildSubAccountEmailState(user, balance).LowBalanceReminder
}
