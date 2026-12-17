package conf

import "testing"

func TestNormalizeSignupDenyDomainsCanonicalizesRules(t *testing.T) {
	rules, normalized, invalid := NormalizeSignupDenyDomains(" API64.top ; *.Mailinator.com\n.mail.tm @guerrillamail.com invalid_domain ")
	if len(invalid) != 1 || invalid[0] != "invalid_domain" {
		t.Fatalf("expected invalid_domain to be rejected, got %v", invalid)
	}

	expectedRules := []string{"*.mail.tm", "*.mailinator.com", "api64.top", "guerrillamail.com"}
	if len(rules) != len(expectedRules) {
		t.Fatalf("expected %d rules, got %d (%v)", len(expectedRules), len(rules), rules)
	}
	for i, want := range expectedRules {
		if rules[i] != want {
			t.Fatalf("expected rule %d to be %q, got %q", i, want, rules[i])
		}
	}

	expectedNormalized := "*.mail.tm\n*.mailinator.com\napi64.top\nguerrillamail.com"
	if normalized != expectedNormalized {
		t.Fatalf("expected normalized string %q, got %q", expectedNormalized, normalized)
	}
}

func TestNormalizeSignupAllowDomainsCanonicalizesRules(t *testing.T) {
	rules, normalized, invalid := NormalizeSignupAllowDomains(" Company.com ; *.School.edu.cn\n.company.org invalid_domain ")
	if len(invalid) != 1 || invalid[0] != "invalid_domain" {
		t.Fatalf("expected invalid_domain to be rejected, got %v", invalid)
	}

	expectedRules := []string{"*.company.org", "*.school.edu.cn", "company.com"}
	if len(rules) != len(expectedRules) {
		t.Fatalf("expected %d rules, got %d (%v)", len(expectedRules), len(rules), rules)
	}
	for i, want := range expectedRules {
		if rules[i] != want {
			t.Fatalf("expected rule %d to be %q, got %q", i, want, rules[i])
		}
	}

	expectedNormalized := "*.company.org\n*.school.edu.cn\ncompany.com"
	if normalized != expectedNormalized {
		t.Fatalf("expected normalized string %q, got %q", expectedNormalized, normalized)
	}
}

func TestNormalizeSignupDenyDomainsAllowsWildcardTLDRules(t *testing.T) {
	rules, normalized, invalid := NormalizeSignupDenyDomains("*.CC cc")
	if len(invalid) != 1 || invalid[0] != "cc" {
		t.Fatalf("expected bare cc to be rejected, got %v", invalid)
	}

	expectedRules := []string{"*.cc"}
	if len(rules) != len(expectedRules) {
		t.Fatalf("expected %d rules, got %d (%v)", len(expectedRules), len(rules), rules)
	}
	for i, want := range expectedRules {
		if rules[i] != want {
			t.Fatalf("expected rule %d to be %q, got %q", i, want, rules[i])
		}
	}

	if normalized != "*.cc" {
		t.Fatalf("expected normalized string %q, got %q", "*.cc", normalized)
	}
}

func TestNormalizeSignupAllowDomainsAllowsWildcardTLDRules(t *testing.T) {
	rules, normalized, invalid := NormalizeSignupAllowDomains("*.EDU edu")
	if len(invalid) != 1 || invalid[0] != "edu" {
		t.Fatalf("expected bare edu to be rejected, got %v", invalid)
	}

	expectedRules := []string{"*.edu"}
	if len(rules) != len(expectedRules) {
		t.Fatalf("expected %d rules, got %d (%v)", len(expectedRules), len(rules), rules)
	}
	for i, want := range expectedRules {
		if rules[i] != want {
			t.Fatalf("expected rule %d to be %q, got %q", i, want, rules[i])
		}
	}

	if normalized != "*.edu" {
		t.Fatalf("expected normalized string %q, got %q", "*.edu", normalized)
	}
}

func TestIsEmailDomainDeniedSupportsExactAndWildcardRules(t *testing.T) {
	rules := []string{"api64.top", "*.mailinator.com"}

	if denied, rule := IsEmailDomainDenied("user@api64.top", rules); !denied || rule != "api64.top" {
		t.Fatalf("expected exact deny rule to match, got denied=%v rule=%q", denied, rule)
	}

	if denied, rule := IsEmailDomainDenied("user@mx.mailinator.com", rules); !denied || rule != "*.mailinator.com" {
		t.Fatalf("expected wildcard deny rule to match subdomain, got denied=%v rule=%q", denied, rule)
	}

	if denied, rule := IsEmailDomainDenied("user@mailinator.com", rules); !denied || rule != "*.mailinator.com" {
		t.Fatalf("expected wildcard deny rule to match base domain, got denied=%v rule=%q", denied, rule)
	}

	if denied, rule := IsEmailDomainDenied("user@example.com", rules); denied || rule != "" {
		t.Fatalf("expected unrelated domain to pass, got denied=%v rule=%q", denied, rule)
	}
}

func TestIsEmailDomainDeniedSupportsWildcardTLDRules(t *testing.T) {
	rules := []string{"*.cc"}

	if denied, rule := IsEmailDomainDenied("user@example.cc", rules); !denied || rule != "*.cc" {
		t.Fatalf("expected wildcard TLD deny rule to match, got denied=%v rule=%q", denied, rule)
	}

	if denied, rule := IsEmailDomainDenied("user@mx.example.cc", rules); !denied || rule != "*.cc" {
		t.Fatalf("expected wildcard TLD deny rule to match nested domain, got denied=%v rule=%q", denied, rule)
	}

	if denied, rule := IsEmailDomainDenied("user@cc", rules); denied || rule != "" {
		t.Fatalf("expected bare TLD domain not to match, got denied=%v rule=%q", denied, rule)
	}

	if denied, rule := IsEmailDomainDenied("user@example.com", rules); denied || rule != "" {
		t.Fatalf("expected unrelated TLD to pass, got denied=%v rule=%q", denied, rule)
	}
}

func TestIsEmailDomainAllowedSupportsExactAndWildcardRules(t *testing.T) {
	rules := []string{"company.com", "*.school.edu.cn"}

	if allowed, rule := IsEmailDomainAllowed("user@company.com", rules); !allowed || rule != "company.com" {
		t.Fatalf("expected exact allow rule to match, got allowed=%v rule=%q", allowed, rule)
	}

	if allowed, rule := IsEmailDomainAllowed("user@dept.school.edu.cn", rules); !allowed || rule != "*.school.edu.cn" {
		t.Fatalf("expected wildcard allow rule to match subdomain, got allowed=%v rule=%q", allowed, rule)
	}

	if allowed, rule := IsEmailDomainAllowed("user@school.edu.cn", rules); !allowed || rule != "*.school.edu.cn" {
		t.Fatalf("expected wildcard allow rule to match base domain, got allowed=%v rule=%q", allowed, rule)
	}

	if allowed, rule := IsEmailDomainAllowed("user@example.com", rules); allowed || rule != "" {
		t.Fatalf("expected unrelated domain to fail allowlist, got allowed=%v rule=%q", allowed, rule)
	}
}

func TestIsEmailDomainAllowedSupportsWildcardTLDRules(t *testing.T) {
	rules := []string{"*.edu"}

	if allowed, rule := IsEmailDomainAllowed("user@school.edu", rules); !allowed || rule != "*.edu" {
		t.Fatalf("expected wildcard TLD allow rule to match, got allowed=%v rule=%q", allowed, rule)
	}

	if allowed, rule := IsEmailDomainAllowed("user@dept.school.edu", rules); !allowed || rule != "*.edu" {
		t.Fatalf("expected wildcard TLD allow rule to match nested domain, got allowed=%v rule=%q", allowed, rule)
	}

	if allowed, rule := IsEmailDomainAllowed("user@edu", rules); allowed || rule != "" {
		t.Fatalf("expected bare TLD domain not to match, got allowed=%v rule=%q", allowed, rule)
	}

	if allowed, rule := IsEmailDomainAllowed("user@example.com", rules); allowed || rule != "" {
		t.Fatalf("expected unrelated TLD to fail allowlist, got allowed=%v rule=%q", allowed, rule)
	}
}
