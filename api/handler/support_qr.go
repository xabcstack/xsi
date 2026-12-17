package handler

import (
	"strings"

	"xsi/conf"
	"xsi/models"
)

func normalizeSupportQRCode(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return trimmed
}

func resolveSupportQRCode(user *models.User) string {
	if user != nil {
		if qrCode := normalizeSupportQRCode(user.QRCode); qrCode != "" {
			return qrCode
		}
	}
	return normalizeSupportQRCode(conf.QRCode)
}
