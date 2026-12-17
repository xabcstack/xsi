package xstring

import "testing"

func TestNamespaceModelAlias(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "namespaced model", input: "xairouter/gpt-5.4-mini", want: "gpt-5.4-mini"},
		{name: "trim spaces", input: "  xairouter/gpt-5.4-mini  ", want: "gpt-5.4-mini"},
		{name: "no slash", input: "gpt-5.4-mini", want: ""},
		{name: "leading slash only", input: "/gpt-5.4-mini", want: ""},
		{name: "trailing slash only", input: "xairouter/", want: ""},
		{name: "empty", input: "", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NamespaceModelAlias(tc.input); got != tc.want {
				t.Fatalf("NamespaceModelAlias(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}
