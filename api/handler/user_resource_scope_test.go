package handler

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

func TestScopedPermissionsRecheckLiveManagementBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	owner := newTenantOwner(t, env, "permission-owner")
	child := newTenantChild(t, env, "permission-child", owner)
	cacheTenantUsers(t, env, owner, child)
	previous := scopedResourceAfterEnumerationHook
	defer func() { scopedResourceAfterEnumerationHook = previous }()
	scopedResourceAfterEnumerationHook = func(id uint) {
		// Pending usage has reached memory but not SQL or Redis.
		mu := env.p.getUserLock(id)
		mu.Lock()
		defer mu.Unlock()
		live := env.mustGetCachedUser(t, id)
		live.CreditBalance = models.UpdateBalance(live.CreditBalance, -500, "Deduction")
		live.CreditUsed += 500
		live.UpdatedAt = time.Now()
	}
	rec := env.performUpdate(t, owner.SecretKey, owner.ID, `{"Scope":"descendants","Resources":"-*","AllowModels":"-*"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected management access denied: %d %s", rec.Code, rec.Body.String())
	}
	for _, user := range []*models.User{env.mustGetUser(t, child.ID), env.mustGetCachedUser(t, child.ID)} {
		if len(user.Resources) != 0 || len(user.AllowModels) != 0 {
			t.Fatal("rejected request changed child permissions")
		}
	}
}

func TestConstrainResourceSet(t *testing.T) {
	tests := []struct {
		name    string
		current models.AllowSet
		bound   models.AllowSet
		want    models.AllowSet
	}{
		{
			name:  "unrestricted descendant inherits bound",
			bound: models.AllowSet{"/v1": struct{}{}, "/messages": struct{}{}},
			want:  models.AllowSet{"/v1": struct{}{}, "/messages": struct{}{}},
		},
		{
			name:    "stricter descendant stays stricter",
			current: models.AllowSet{"/v1/responses": struct{}{}},
			bound:   models.AllowSet{"/v1": struct{}{}},
			want:    models.AllowSet{"/v1/responses": struct{}{}},
		},
		{
			name:    "broader descendant narrows to bound",
			current: models.AllowSet{"/v1": struct{}{}},
			bound:   models.AllowSet{"/v1/responses": struct{}{}},
			want:    models.AllowSet{"/v1/responses": struct{}{}},
		},
		{
			name:    "disjoint allowlists deny all",
			current: models.AllowSet{"/messages": struct{}{}},
			bound:   models.AllowSet{"/v1": struct{}{}},
			want:    models.AllowSet{"None": struct{}{}},
		},
		{
			name:    "deny all descendant remains denied",
			current: models.AllowSet{"None": struct{}{}},
			bound:   models.AllowSet{"/v1": struct{}{}},
			want:    models.AllowSet{"None": struct{}{}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := constrainResourceSet(tt.current, tt.bound)
			if !maps.Equal(got, tt.want) {
				t.Fatalf("constrainResourceSet(%#v, %#v) = %#v, want %#v", tt.current, tt.bound, got, tt.want)
			}
		})
	}
}

func TestConstrainResourceSetMatchesACLIntersection(t *testing.T) {
	paths := []string{"/v1", "/v1/responses", "/messages"}
	sets := []models.AllowSet{
		{},
		{"None": struct{}{}},
	}
	for mask := 1; mask < 1<<len(paths); mask++ {
		set := make(models.AllowSet)
		for index, path := range paths {
			if mask&(1<<index) != 0 {
				set[path] = struct{}{}
			}
		}
		sets = append(sets, set)
	}

	probes := []string{
		"/", "/v1", "/v1/chat", "/v1/responses", "/v1/responses/stream",
		"/messages", "/messages/batches", "/responses",
	}
	allows := func(set models.AllowSet, resource string) bool {
		if len(set) == 0 {
			return true
		}
		for prefix := range set {
			if prefix != "None" && len(prefix) <= len(resource) && resource[:len(prefix)] == prefix {
				return true
			}
		}
		return false
	}
	keys := func(set models.AllowSet) []string {
		result := make([]string, 0, len(set))
		for path := range set {
			result = append(result, path)
		}
		slices.Sort(result)
		return result
	}

	for _, current := range sets {
		for _, bound := range sets {
			currentBefore := maps.Clone(current)
			boundBefore := maps.Clone(bound)
			got := constrainResourceSet(current, bound)
			for _, probe := range probes {
				wantAllowed := allows(current, probe) && allows(bound, probe)
				if gotAllowed := allows(got, probe); gotAllowed != wantAllowed {
					t.Fatalf("intersection current=%v bound=%v got=%v probe=%q: allowed=%v, want %v", keys(current), keys(bound), keys(got), probe, gotAllowed, wantAllowed)
				}
			}
			if !maps.Equal(current, currentBefore) || !maps.Equal(bound, boundBefore) {
				t.Fatalf("constrainResourceSet mutated input: current=%v bound=%v", keys(current), keys(bound))
			}
		}
	}
}

func TestConstrainModelSetPreservesStricterGlobs(t *testing.T) {
	tests := []struct {
		name    string
		current models.AllowSet
		bound   models.AllowSet
		want    models.AllowSet
		wantErr bool
	}{
		{
			name:  "unrestricted descendant inherits bound",
			bound: models.AllowSet{"gpt*": struct{}{}},
			want:  models.AllowSet{"gpt*": struct{}{}},
		},
		{
			name:    "exact descendant stays within wildcard",
			current: models.AllowSet{"gpt-4o-mini": struct{}{}},
			bound:   models.AllowSet{"gpt*": struct{}{}},
			want:    models.AllowSet{"gpt-4o-mini": struct{}{}},
		},
		{
			name:    "broader descendant narrows to bounded wildcard",
			current: models.AllowSet{"gpt*": struct{}{}},
			bound:   models.AllowSet{"gpt-4*": struct{}{}},
			want:    models.AllowSet{"gpt-4*": struct{}{}},
		},
		{
			name:    "multi star descendant remains narrower than prefix glob",
			current: models.AllowSet{"gpt-*-mini*": struct{}{}},
			bound:   models.AllowSet{"gpt*": struct{}{}},
			want:    models.AllowSet{"gpt-*-mini*": struct{}{}},
		},
		{
			name:    "multi star bound provably contains descendant prefix",
			current: models.AllowSet{"gpt*": struct{}{}},
			bound:   models.AllowSet{"g*p*t*": struct{}{}},
			want:    models.AllowSet{"gpt*": struct{}{}},
		},
		{
			name:    "crossing globs use provably narrower bound",
			current: models.AllowSet{"g*-x": struct{}{}},
			bound:   models.AllowSet{"g*t-x": struct{}{}},
			want:    models.AllowSet{"g*t-x": struct{}{}},
		},
		{
			name: "equal unions do not reject redundant crossing pairs",
			current: models.AllowSet{
				"a*b": struct{}{},
				"ab*": struct{}{},
			},
			bound: models.AllowSet{
				"a*b": struct{}{},
				"ab*": struct{}{},
			},
			want: models.AllowSet{
				"a*b": struct{}{},
				"ab*": struct{}{},
			},
		},
		{
			name:    "fully covered member ignores redundant partial overlap",
			current: models.AllowSet{"a*b": struct{}{}},
			bound: models.AllowSet{
				"a*b": struct{}{},
				"ab*": struct{}{},
			},
			want: models.AllowSet{"a*b": struct{}{}},
		},
		{
			name:    "unrepresentable crossing globs are rejected",
			current: models.AllowSet{"a*b": struct{}{}},
			bound:   models.AllowSet{"ab*": struct{}{}},
			wantErr: true,
		},
		{
			name:    "partial model family overlap is rejected",
			current: models.AllowSet{"gpt-*-mini": struct{}{}},
			bound:   models.AllowSet{"gpt-4*": struct{}{}},
			wantErr: true,
		},
		{
			name:    "disjoint model allowlists deny all",
			current: models.AllowSet{"gpt*": struct{}{}},
			bound:   models.AllowSet{"claude*": struct{}{}},
			want:    models.AllowSet{"None": struct{}{}},
		},
		{
			name:    "deny all descendant remains denied",
			current: models.AllowSet{"None": struct{}{}},
			bound:   models.AllowSet{"gpt*": struct{}{}},
			want:    models.AllowSet{"None": struct{}{}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			currentBefore := maps.Clone(tt.current)
			boundBefore := maps.Clone(tt.bound)
			got, err := constrainModelSet(tt.current, tt.bound)
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "ambiguous wildcard intersection") {
					t.Fatalf("expected ambiguous intersection error, got set=%#v err=%v", got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected constrainModelSet error: %v", err)
			}
			if !maps.Equal(got, tt.want) {
				t.Fatalf("constrainModelSet(%#v, %#v) = %#v, want %#v", tt.current, tt.bound, got, tt.want)
			}
			if !maps.Equal(tt.current, currentBefore) || !maps.Equal(tt.bound, boundBefore) {
				t.Fatalf("constrainModelSet mutated its input")
			}
		})
	}
}

func TestMatchWildcardTreatsRegexMetacharactersLiterally(t *testing.T) {
	if !matchWildcard("gpt-4.1*", "gpt-4.1-mini") {
		t.Fatal("expected literal dot model glob to match")
	}
	if matchWildcard("gpt-4.1*", "gpt-4x1-mini") {
		t.Fatal("dot in model glob must not behave as regexp wildcard")
	}
	if matchWildcard("gpt(*", "gpt-anything") {
		t.Fatal("parenthesis in legacy model glob must be treated literally")
	}
	if !matchWildcard("gpt(*", "gpt(test") {
		t.Fatal("literal parenthesis model glob should remain matchable")
	}
}

func TestApplyModelUpdateCommandRejectsInvalidGlobSyntax(t *testing.T) {
	_, err := applyModelUpdateCommand(
		models.AllowSet{},
		"-*,+gpt(*",
		models.AllowSet{},
		true,
		1,
	)
	if err == nil || !strings.Contains(err.Error(), "Invalid Model") {
		t.Fatalf("expected invalid model glob rejection, got %v", err)
	}
}

func TestModelAclNoneSentinelCannotBeRequestedAsModelAlias(t *testing.T) {
	user := &models.User{
		AllowModels: models.AllowSet{"None": struct{}{}},
		ModelMapper: models.ModelMapper{"*": "gpt-4o"},
	}

	allowed, status, limitModel, err := modelAclWithConfig(
		user,
		"None",
		"gpt-4o",
		&ProxyHandler{},
		nil,
		nil,
	)
	if allowed || status != http.StatusForbidden || limitModel != "" || err == nil {
		t.Fatalf("deny-all None sentinel authorized mapped request: allowed=%v status=%d limitModel=%q err=%v", allowed, status, limitModel, err)
	}
}

func TestScopedResourceMatchedCountBoundaries(t *testing.T) {
	limit := int64(repo.MaxRecords)
	tests := []struct {
		name        string
		scope       string
		descendants int64
		want        int64
		tooMany     bool
	}{
		{name: "tree at limit", scope: resourceUpdateScopeTree, descendants: limit - 1, want: limit},
		{name: "tree over limit", scope: resourceUpdateScopeTree, descendants: limit, want: limit + 1, tooMany: true},
		{name: "descendants at limit", scope: resourceUpdateScopeDescendants, descendants: limit, want: limit},
		{name: "descendants over limit", scope: resourceUpdateScopeDescendants, descendants: limit + 1, want: limit + 1, tooMany: true},
		{name: "self", scope: resourceUpdateScopeSelf, descendants: 0, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scopedResourceMatchedCount(tt.scope, tt.descendants)
			if got != tt.want {
				t.Fatalf("matched count = %d, want %d", got, tt.want)
			}
			if tooMany := got > limit; tooMany != tt.tooMany {
				t.Fatalf("tooMany = %v, want %v", tooMany, tt.tooMany)
			}
		})
	}
}

func TestApplyResourceUpdateCommandExactRequestedWhitelist(t *testing.T) {
	paths := []string{
		"/chat",
		"/messages",
		"/responses",
		"/v1/chat",
		"/v1/messages",
		"/v1/responses",
	}
	oldResources := conf.Resources
	conf.Resources = make(models.AllowSet, len(paths))
	for _, path := range paths {
		conf.Resources[path] = struct{}{}
	}
	t.Cleanup(func() {
		conf.Resources = oldResources
	})

	commandParts := []string{"-*"}
	for _, path := range paths {
		commandParts = append(commandParts, "+"+path)
	}
	got, err := applyResourceUpdateCommand(
		models.AllowSet{"/legacy": struct{}{}},
		strings.Join(commandParts, ","),
		models.AllowSet{},
		true,
	)
	if err != nil {
		t.Fatalf("exact requested whitelist failed: %v", err)
	}
	if len(got) != len(paths) {
		t.Fatalf("got %d resources, want %d: %#v", len(got), len(paths), got)
	}
	for _, path := range paths {
		if _, ok := got[path]; !ok {
			t.Fatalf("exact requested whitelist missing %q: %#v", path, got)
		}
	}
	if _, ok := got["/legacy"]; ok {
		t.Fatalf("replacement retained legacy resource: %#v", got)
	}
}
