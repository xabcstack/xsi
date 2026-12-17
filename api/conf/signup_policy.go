package conf

import (
	"regexp"
	"sort"
	"strings"

	"xsi/internal/xstring"
)

const rootOwnerID uint = 1

var signupDomainLabelPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func isValidSignupDomain(domain string, minLabels int) bool {
	if strings.TrimSpace(domain) == "" {
		return false
	}

	labels := strings.Split(domain, ".")
	if len(labels) < minLabels {
		return false
	}

	for _, label := range labels {
		if !signupDomainLabelPattern.MatchString(label) {
			return false
		}
	}

	return true
}

func normalizeSignupDomainRule(raw string) (string, bool) {
	rule := strings.ToLower(strings.TrimSpace(raw))
	if rule == "" {
		return "", false
	}

	rule = strings.TrimPrefix(rule, "@")
	rule = strings.TrimSuffix(rule, ".")

	wildcard := false
	switch {
	case strings.HasPrefix(rule, "*."):
		wildcard = true
		rule = strings.TrimPrefix(rule, "*.")
	case strings.HasPrefix(rule, "."):
		wildcard = true
		rule = strings.TrimPrefix(rule, ".")
	}

	minLabels := 2
	if wildcard {
		minLabels = 1
	}
	if !isValidSignupDomain(rule, minLabels) {
		return "", false
	}

	if wildcard {
		return "*." + rule, true
	}
	return rule, true
}

func normalizeSignupDomainRules(raw string) ([]string, string, []string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", nil
	}

	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})

	unique := make(map[string]struct{}, len(tokens))
	invalid := make([]string, 0)

	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		normalized, ok := normalizeSignupDomainRule(token)
		if !ok {
			invalid = append(invalid, token)
			continue
		}
		unique[normalized] = struct{}{}
	}

	if len(unique) == 0 {
		return nil, "", invalid
	}

	rules := make([]string, 0, len(unique))
	for rule := range unique {
		rules = append(rules, rule)
	}
	sort.Strings(rules)

	return rules, strings.Join(rules, "\n"), invalid
}

// NormalizeSignupDenyDomains canonicalizes signup deny-domain rules.
// Returns the normalized rule list, newline-separated storage form, and any invalid tokens.
func NormalizeSignupDenyDomains(raw string) ([]string, string, []string) {
	return normalizeSignupDomainRules(raw)
}

// NormalizeSignupAllowDomains canonicalizes signup allow-domain rules.
// Returns the normalized rule list, newline-separated storage form, and any invalid tokens.
func NormalizeSignupAllowDomains(raw string) ([]string, string, []string) {
	return normalizeSignupDomainRules(raw)
}

func ExtractEmailDomain(email string) string {
	email = xstring.NormalizeEmail(email)
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return email[at+1:]
}

func domainMatchesSignupRule(domain, rule string) bool {
	domain = strings.ToLower(strings.TrimSpace(domain))
	rule = strings.ToLower(strings.TrimSpace(rule))
	if domain == "" || rule == "" {
		return false
	}

	if strings.HasPrefix(rule, "*.") {
		suffix := strings.TrimPrefix(rule, "*.")
		return strings.HasSuffix(domain, "."+suffix) || (strings.Contains(suffix, ".") && domain == suffix)
	}

	return domain == rule
}

// IsEmailDomainDenied reports whether the email domain matches any deny rule.
func IsEmailDomainDenied(email string, rules []string) (bool, string) {
	domain := ExtractEmailDomain(email)
	if domain == "" {
		return false, ""
	}

	for _, rule := range rules {
		if domainMatchesSignupRule(domain, rule) {
			return true, rule
		}
	}

	return false, ""
}

// IsEmailDomainAllowed reports whether the email domain matches any allow rule.
func IsEmailDomainAllowed(email string, rules []string) (bool, string) {
	domain := ExtractEmailDomain(email)
	if domain == "" {
		return false, ""
	}

	for _, rule := range rules {
		if domainMatchesSignupRule(domain, rule) {
			return true, rule
		}
	}

	return false, ""
}

func rootSignupDomainRules(selectRules func(*OwnerConfig) []string) []string {
	if OwnerConfigs == nil {
		return nil
	}

	config := OwnerConfigs.GetOrLoadConfig(rootOwnerID)
	if config == nil {
		return nil
	}

	rules := selectRules(config)
	if len(rules) == 0 {
		return nil
	}

	clone := make([]string, len(rules))
	copy(clone, rules)
	return clone
}

// RootSignupAllowDomains returns the global signup allow-domain rules stored on root.
func RootSignupAllowDomains() []string {
	return rootSignupDomainRules(func(config *OwnerConfig) []string {
		return config.SignupAllowDomains
	})
}

// RootSignupDenyDomains returns the global signup deny-domain rules stored on root.
func RootSignupDenyDomains() []string {
	return rootSignupDomainRules(func(config *OwnerConfig) []string {
		return config.SignupDenyDomains
	})
}
