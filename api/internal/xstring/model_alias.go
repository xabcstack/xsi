package xstring

import "strings"

// NamespaceModelAlias returns the tail model name for inputs like
// "vendor/model-name". It returns an empty string when there is no stable tail.
func NamespaceModelAlias(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}

	slash := strings.LastIndex(model, "/")
	if slash <= 0 || slash >= len(model)-1 {
		return ""
	}

	alias := strings.TrimSpace(model[slash+1:])
	if alias == "" || alias == model {
		return ""
	}

	return alias
}
