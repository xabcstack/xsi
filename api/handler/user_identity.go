package handler

import "xsi/models"

func ownerIDForUser(user *models.User) uint {
	if user == nil {
		return 0
	}
	if user.OID != 0 {
		return user.OID
	}
	return user.ID
}
