package handler

import (
	"net/http"
	"strings"
)

func exposePaginationHeaders(w http.ResponseWriter) {
	exposeHeaders(w, []string{
		"X-Total-Count",
		"X-Total-Pages",
		"X-Page",
		"X-Per-Page",
	})
}

func exposeHeaders(w http.ResponseWriter, headers []string) {
	if len(headers) == 0 {
		return
	}

	existing := w.Header().Get("Access-Control-Expose-Headers")
	if existing == "" {
		w.Header().Set("Access-Control-Expose-Headers", strings.Join(headers, ", "))
		return
	}

	existingSet := map[string]struct{}{}
	for _, part := range strings.Split(existing, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		existingSet[strings.ToLower(name)] = struct{}{}
	}

	merged := strings.TrimSpace(existing)
	for _, header := range headers {
		if header == "" {
			continue
		}
		if _, ok := existingSet[strings.ToLower(header)]; ok {
			continue
		}
		if merged != "" {
			merged += ", "
		}
		merged += header
	}

	w.Header().Set("Access-Control-Expose-Headers", merged)
}
