package handler

import (
	"fmt"
	"net/http"

	"xsi/conf"
	"xsi/models"
)

// Steering inherits the parent's model and connection, but still performs the
// same current-user admission checks as an explicit Responses request.
func (rt *openAIResponsesRuntime) admitResponsesTurn(currentUser *models.User, ownerConfig *conf.OwnerConfig, xModel, yModel string) (string, *requestQuotaState, error) {
	limitModel := ""
	quota := newRequestQuotaState(currentUser)
	allowedResource := resourcesAcl(conf.Resources, rt.session.r.URL.Path, rt.session.proxy, 0) &&
		resourcesAcl(currentUser.Resources, rt.session.r.URL.Path, rt.session.proxy, currentUser.ID)
	if !allowedResource {
		return "", nil, newWSHTTPError(http.StatusForbidden, fmt.Sprintf("permission restricted: you don't have access to '%s'", rt.session.r.URL.Path))
	}

	if status, err := userFilter(currentUser, rt.session.r.URL.Path, http.MethodPost, true, rt.session.proxy, quota); err != nil {
		return "", nil, newWSHTTPError(status, err.Error())
	}

	if quota.businessQuotaEnabled() {
		if allowed, reason := rt.session.proxy.RateLimit(currentUser, quota); !allowed {
			switch reason {
			case "RPM", "RPH", "RPD":
				return "", nil, newWSHTTPError(http.StatusTooManyRequests, fmt.Sprintf("too many requests, rate limit %s reached", reason))
			default:
				return "", nil, newWSHTTPError(http.StatusTooManyRequests, fmt.Sprintf("too many requests, token limit %s reached", reason))
			}
		}
	}

	if xModel != "" {
		authorized, _, resolvedLimitModel, err := modelAclWithConfig(currentUser, xModel, yModel, rt.session.proxy, quota, ownerConfig)
		if !authorized {
			if err != nil {
				return "", nil, newWSHTTPError(http.StatusForbidden, err.Error())
			}
			return "", nil, newWSHTTPError(http.StatusForbidden, fmt.Sprintf("access denied for model '%s'", xModel))
		}
		limitModel = resolvedLimitModel
	}

	return limitModel, quota, nil
}
