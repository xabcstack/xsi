package handler

import "xsi/models"

func providerTypeOfKey(key *models.Key) string {
	if key == nil {
		return ""
	}
	return key.Config.ProviderType()
}
