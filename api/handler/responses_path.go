package handler

import (
	"net/http"
	"strings"
)

func rewriteAzureOpenAIPath(requestPath string) string {
	if requestPath == "" {
		return ""
	}
	if requestPath == "/v1" {
		return "/openai/v1"
	}
	if strings.HasPrefix(requestPath, "/v1/") {
		return "/openai" + requestPath
	}
	return "/openai/v1" + requestPath
}

func responsesPathSuffix(requestPath string) (string, bool) {
	normalized := strings.TrimSpace(requestPath)
	for _, base := range []string{"/v1/responses", "/responses"} {
		suffix, ok := strings.CutPrefix(normalized, base)
		if !ok || (suffix != "" && !strings.HasPrefix(suffix, "/")) {
			continue
		}
		return suffix, true
	}
	return "", false
}

type responsesRouteKind int

const (
	responsesRouteNone responsesRouteKind = iota
	responsesRouteCreate
	responsesRouteCompact
	responsesRouteOtherSubpath
)

type responsesRoute struct {
	kind             responsesRouteKind
	suffix           string
	providerPrefixed bool
}

func classifyResponsesRoute(requestPath string) responsesRoute {
	normalized := strings.TrimRight(strings.TrimSpace(requestPath), "/")
	if normalized == "" {
		return responsesRoute{}
	}

	if suffix, ok := responsesPathSuffix(normalized); ok {
		return responsesRoute{kind: responsesRouteKindForSuffix(suffix), suffix: suffix}
	}

	for _, base := range []string{"/v1/responses", "/responses"} {
		idx := strings.LastIndex(normalized, base)
		if idx <= 0 {
			continue
		}
		suffix := normalized[idx+len(base):]
		if responsesRouteKindForSuffix(suffix) == responsesRouteCompact {
			return responsesRoute{kind: responsesRouteCompact, suffix: suffix, providerPrefixed: true}
		}
	}

	return responsesRoute{}
}

func responsesRouteKindForSuffix(suffix string) responsesRouteKind {
	switch {
	case suffix == "":
		return responsesRouteCreate
	case suffix == "/compact" || strings.HasPrefix(suffix, "/compact/"):
		return responsesRouteCompact
	case strings.HasPrefix(suffix, "/"):
		return responsesRouteOtherSubpath
	default:
		return responsesRouteNone
	}
}

func isCompactResponsesPath(requestPath string) bool {
	return classifyResponsesRoute(requestPath).kind == responsesRouteCompact
}

func normalizeCompactResponsesAccept(req *http.Request, originalPath string) {
	if req == nil || req.URL == nil {
		return
	}
	if !isCompactResponsesPath(req.URL.Path) && !isCompactResponsesPath(originalPath) {
		return
	}

	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("Accept", "application/json")
}
