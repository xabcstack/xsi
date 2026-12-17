package handler

import (
	"errors"
	"fmt"
	"net/http"

	"xsi/conf"
	"xsi/internal/xstring"
	"xsi/models"
)

type authContext struct {
	User      *models.User
	SecretKey string
	Balance   float64
}

func authenticateRequest(r *http.Request, p *ProxyHandler) (*authContext, int, error) {
	secretKey, ok := getAuthHeader(r)
	if !ok || !xstring.IsValidKey(secretKey, "sk-Xvs") {
		return nil, http.StatusUnauthorized, fmt.Errorf("Unauthorized")
	}

	user, status, err := p.precheckAuthRequest(r, secretKey)
	if err != nil {
		return nil, status, err
	}

	if user == nil {
		user, err = getUserByKeyErr(secretKey, p)
		if err != nil || user == nil {
			if shouldRecordInvalidAuth(err) {
				p.recordInvalidAuthRequest(r, secretKey)
			}
			return nil, http.StatusUnauthorized, fmt.Errorf("Unauthorized")
		}
		// A cached key is served before the negative cache is consulted, so
		// only a cold lookup has a stale entry worth dropping.
		p.clearRecentInvalidAuth(secretKey)
	}

	if !user.Status {
		return nil, http.StatusForbidden, fmt.Errorf("Your account is inactive. Please contact support.")
	}

	// Every call on the management API is an occasion to see where the key is
	// used from.
	p.noteCaller(user.ID, r)

	return &authContext{
		User:      user,
		SecretKey: secretKey,
		Balance:   models.CalculateBalance(user.CreditBalance),
	}, http.StatusOK, nil
}

func canManageUserTree(user *models.User, balance float64) (bool, string) {
	if user == nil {
		return false, "Unauthorized"
	}

	if isRoot(user) {
		return true, ""
	}

	switch {
	case user.TPD <= conf.TPDThreshold:
		return false, fmt.Sprintf("Management access requires TPD above %d.", conf.TPDThreshold)
	case user.UserLimit <= 0 && user.UserN <= 0:
		return false, "Management access requires sub-user capability."
	case balance <= conf.UserApiBalance:
		return false, fmt.Sprintf("Management access requires balance above %.2f.", conf.UserApiBalance)
	default:
		return true, ""
	}
}

func canCreateSubUsers(user *models.User, balance float64) (bool, string) {
	if allowed, reason := canManageUserTree(user, balance); !allowed {
		return false, reason
	}
	if user != nil && !isRoot(user) && user.UserN >= user.UserLimit {
		return false, "Management access requires remaining sub-user quota."
	}
	return true, ""
}

func authenticateManagerRequest(r *http.Request, p *ProxyHandler) (*authContext, int, error) {
	ctx, status, err := authenticateRequest(r, p)
	if err != nil {
		return nil, status, err
	}

	if allowed, reason := canManageUserTree(ctx.User, ctx.Balance); !allowed {
		return nil, http.StatusForbidden, errors.New(reason)
	}

	return ctx, http.StatusOK, nil
}

func authenticateSubUserCreateRequest(r *http.Request, p *ProxyHandler) (*authContext, int, error) {
	ctx, status, err := authenticateRequest(r, p)
	if err != nil {
		return nil, status, err
	}

	if allowed, reason := canCreateSubUsers(ctx.User, ctx.Balance); !allowed {
		return nil, http.StatusForbidden, errors.New(reason)
	}

	return ctx, http.StatusOK, nil
}

func authenticateOwnerRequest(r *http.Request, p *ProxyHandler) (*authContext, int, error) {
	ctx, status, err := authenticateRequest(r, p)
	if err != nil {
		return nil, status, err
	}

	if ctx.User.ID != ctx.User.OID {
		return nil, http.StatusForbidden, fmt.Errorf("Only account owner can access this endpoint")
	}

	return ctx, http.StatusOK, nil
}

// authenticateOwnerManagerRequest admits an owner that also passes the
// management checks; root passes both.
func authenticateOwnerManagerRequest(r *http.Request, p *ProxyHandler) (*authContext, int, error) {
	ctx, status, err := authenticateManagerRequest(r, p)
	if err != nil {
		return nil, status, err
	}

	if !isOwner(ctx.User) {
		return nil, http.StatusForbidden, fmt.Errorf("Only account owner can access this endpoint")
	}

	return ctx, http.StatusOK, nil
}
