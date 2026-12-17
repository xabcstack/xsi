package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"xsi/conf"
	"xsi/internal/xstring"
	"xsi/models"
	"xsi/repo"

	"gorm.io/gorm"
)

var (
	errScopedResourceTreeChanged = errors.New("user tree changed during update")
	errScopedResourceForbidden   = errors.New("scoped resource update forbidden")
	// scopedResourceAfterEnumerationHook lets concurrency tests change the tree
	// in the precise window that the transaction must detect. It is nil outside
	// tests, matching the existing handler lock hooks.
	scopedResourceAfterEnumerationHook func(targetID uint)
)

const (
	resourceUpdateScopeSelf        = "self"
	resourceUpdateScopeDescendants = "descendants"
	resourceUpdateScopeTree        = "tree"
)

type scopedResourceUpdateResult struct {
	ID                 uint `json:"ID"`
	PID                uint `json:"PID"`
	Changed            bool `json:"Changed"`
	ResourcesChanged   bool `json:"ResourcesChanged"`
	AllowModelsChanged bool `json:"AllowModelsChanged"`
}

type scopedResourceUpdateResponse struct {
	Action                  string                       `json:"Action"`
	Scope                   string                       `json:"Scope"`
	DryRun                  bool                         `json:"DryRun"`
	RootID                  uint                         `json:"RootID"`
	MatchedCount            int                          `json:"MatchedCount"`
	UpdatedCount            int                          `json:"UpdatedCount"`
	UnchangedCount          int                          `json:"UnchangedCount"`
	ResourcesUpdatedCount   int                          `json:"ResourcesUpdatedCount"`
	AllowModelsUpdatedCount int                          `json:"AllowModelsUpdatedCount"`
	Results                 []scopedResourceUpdateResult `json:"Results"`
}

type scopedPermissionCommands struct {
	Resources       string
	AllowModels     string
	UpdateResources bool
	UpdateModels    bool
}

type scopedPermissionState struct {
	Resources   models.AllowSet
	AllowModels models.AllowSet
}

type scopedPermissionChanges struct {
	Resources   bool
	AllowModels bool
}

func popUpdateField(updates map[string]interface{}, name string) (interface{}, bool) {
	for field, value := range updates {
		if strings.EqualFold(strings.TrimSpace(field), name) {
			delete(updates, field)
			return value, true
		}
	}
	return nil, false
}

// decodeUniqueUpdateFields preserves the generic map-based update contract but
// rejects ambiguous top-level JSON keys before json.Decoder can overwrite an
// earlier value. Field names are case-insensitive throughout UpdateUser, so the
// duplicate check uses the same normalized representation.
func decodeUniqueUpdateFields(body io.Reader) (map[string]interface{}, string, error) {
	decoder := json.NewDecoder(body)
	opening, err := decoder.Token()
	if err != nil {
		return nil, "", err
	}
	delim, ok := opening.(json.Delim)
	if !ok || delim != '{' {
		return nil, "", fmt.Errorf("expected JSON object")
	}

	updates := make(map[string]interface{})
	seen := make(map[string]struct{})
	for decoder.More() {
		rawField, err := decoder.Token()
		if err != nil {
			return nil, "", err
		}
		field, ok := rawField.(string)
		if !ok {
			return nil, "", fmt.Errorf("invalid JSON field")
		}
		normalized := strings.ToLower(strings.TrimSpace(field))
		if _, exists := seen[normalized]; exists {
			return nil, normalized, nil
		}
		seen[normalized] = struct{}{}

		var value interface{}
		if err := decoder.Decode(&value); err != nil {
			return nil, "", err
		}
		updates[field] = value
	}

	closing, err := decoder.Token()
	if err != nil {
		return nil, "", err
	}
	if delim, ok := closing.(json.Delim); !ok || delim != '}' {
		return nil, "", fmt.Errorf("expected end of JSON object")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, "", fmt.Errorf("multiple JSON values")
		}
		return nil, "", err
	}
	return updates, "", nil
}

func normalizeResourceUpdateScope(raw interface{}) (string, error) {
	if raw == nil {
		return resourceUpdateScopeSelf, nil
	}
	scope, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("Invalid Scope")
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		return resourceUpdateScopeSelf, nil
	}
	switch scope {
	case resourceUpdateScopeSelf, resourceUpdateScopeDescendants, resourceUpdateScopeTree:
		return scope, nil
	default:
		return "", fmt.Errorf("Invalid Scope: expected self, descendants, or tree")
	}
}

func cloneResourceSet(resources models.AllowSet) models.AllowSet {
	cloned := maps.Clone(resources)
	if cloned == nil {
		cloned = make(models.AllowSet)
	}
	return cloned
}

func cloneModelSet(allowModels models.AllowSet) models.AllowSet {
	cloned := maps.Clone(allowModels)
	if cloned == nil {
		cloned = make(models.AllowSet)
	}
	return cloned
}

// modelPatternSubset reports only relationships that can be proven safe using
// the existing model glob semantics. False may mean either disjoint or an
// overlap that cannot be represented exactly by the stored single-glob form.
func modelPatternSubset(narrow, broad string) bool {
	if narrow == "None" || broad == "None" {
		return narrow == broad
	}
	if narrow == broad || broad == "*" {
		return true
	}
	// Under the literal-star glob semantics, if the broader pattern matches the
	// textual narrower pattern, every literal required by broad is fixed in the
	// same order by narrow. This proves useful multi-star inclusions such as
	// gpt* being contained by g*p*t*.
	if modelAllowedBy(models.AllowSet{broad: struct{}{}}, narrow) {
		return true
	}
	if !strings.Contains(narrow, "*") || strings.Count(broad, "*") != 1 {
		return false
	}

	firstNarrowStar := strings.IndexByte(narrow, '*')
	lastNarrowStar := strings.LastIndexByte(narrow, '*')
	narrowParts := []string{narrow[:firstNarrowStar], narrow[lastNarrowStar+1:]}
	broadParts := strings.SplitN(broad, "*", 2)
	// For prefix*suffix globs these conditions prove that every string matching
	// narrow also matches broad. They intentionally reject ambiguous crossing
	// patterns instead of approximating them with a wider allowlist.
	return strings.HasPrefix(narrowParts[0], broadParts[0]) &&
		strings.HasSuffix(narrowParts[1], broadParts[1])
}

// constrainModelSet is a non-widening intersection for model glob allowlists.
// Empty means unrestricted and None means deny all. It differs deliberately
// from the legacy inheritance helper, which falls back to the parent when the
// intersection is empty and can therefore widen an already-stricter child.
// If two globs overlap but neither contains the other, the exact intersection
// cannot be represented as one stored glob; reject instead of silently denying
// part of the previously-authorized model language.
func constrainModelSet(current, bound models.AllowSet) (models.AllowSet, error) {
	if len(bound) == 0 {
		return cloneModelSet(current), nil
	}
	if len(current) == 0 {
		return cloneModelSet(bound), nil
	}
	if _, denied := current["None"]; denied {
		return models.AllowSet{"None": struct{}{}}, nil
	}
	if _, denied := bound["None"]; denied {
		return models.AllowSet{"None": struct{}{}}, nil
	}

	result := make(models.AllowSet)
	currentCovered := make(map[string]bool, len(current))
	boundCovered := make(map[string]bool, len(bound))

	// First collect every intersection member that is exactly representable.
	// Coverage is tracked per union member so a redundant, partially-overlapping
	// pair cannot make an otherwise exact union intersection fail.
	for currentPattern := range current {
		for boundPattern := range bound {
			if modelPatternSubset(currentPattern, boundPattern) {
				result[currentPattern] = struct{}{}
				currentCovered[currentPattern] = true
			}
			if modelPatternSubset(boundPattern, currentPattern) {
				result[boundPattern] = struct{}{}
				boundCovered[boundPattern] = true
			}
		}
	}

	// A non-empty overlap needs an error only when neither complete operand is
	// already represented in the result. In that case the partial language
	// cannot be stored exactly as one of the existing glob entries.
	for currentPattern := range current {
		for boundPattern := range bound {
			if currentCovered[currentPattern] || boundCovered[boundPattern] {
				continue
			}
			if _, overlaps := wildcardIntersectionProbe(currentPattern, boundPattern); overlaps {
				return nil, fmt.Errorf("Invalid AllowModels: ambiguous wildcard intersection between %q and %q", currentPattern, boundPattern)
			}
		}
	}
	if len(result) == 0 {
		return models.AllowSet{"None": struct{}{}}, nil
	}
	resetAllowModels(result)
	return cloneModelSet(result), nil
}

// constrainResourceSet returns the intersection of two prefix allowlists.
// Empty means unrestricted, while the None sentinel means deny all. Unlike the
// legacy inheritance helper, a non-empty disjoint intersection must deny all;
// falling back to the parent set would widen a stricter descendant.
func constrainResourceSet(current, bound models.AllowSet) models.AllowSet {
	if len(bound) == 0 {
		return cloneResourceSet(current)
	}
	if len(current) == 0 {
		return cloneResourceSet(bound)
	}
	if _, denied := current["None"]; denied {
		return models.AllowSet{"None": struct{}{}}
	}
	if _, denied := bound["None"]; denied {
		return models.AllowSet{"None": struct{}{}}
	}

	result := make(models.AllowSet)
	for currentPath := range current {
		for boundPath := range bound {
			switch {
			case strings.HasPrefix(currentPath, boundPath):
				result[currentPath] = struct{}{}
			case strings.HasPrefix(boundPath, currentPath):
				result[boundPath] = struct{}{}
			}
		}
	}
	if len(result) == 0 {
		return models.AllowSet{"None": struct{}{}}
	}
	for path := range result {
		for otherPath := range result {
			if path != otherPath && strings.HasPrefix(path, otherPath) {
				delete(result, path)
				break
			}
		}
	}
	return result
}

// applyResourceUpdateCommand applies the existing Resources command syntax to a
// cloned set. Non-owner targets remain bounded by the operator's resources.
func applyResourceUpdateCommand(current models.AllowSet, command string, operatorResources models.AllowSet, targetIsOwner bool) (models.AllowSet, error) {
	next := cloneResourceSet(current)
	tokens := xstring.SplitString(command, xstring.Delimiters2)
	isRemoving := false
	touched := false

	for i, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		touched = true
		if strings.HasPrefix(token, "-") {
			isRemoving = true
			token = strings.TrimSpace(strings.TrimPrefix(token, "-"))
		} else if strings.HasPrefix(token, "+") {
			isRemoving = false
			token = strings.TrimSpace(strings.TrimPrefix(token, "+"))
		} else if i == 0 || strings.HasPrefix(tokens[i-1], "+") {
			isRemoving = false
		}
		if token == "" {
			return nil, fmt.Errorf("Invalid Resource")
		}

		if token == "*" || token == "=" {
			if isRemoving {
				next = models.AllowSet{"None": struct{}{}}
			} else if targetIsOwner {
				next = make(models.AllowSet)
			} else {
				next = cloneResourceSet(operatorResources)
			}
			continue
		}

		if isRemoving {
			delete(next, token)
			continue
		}
		if !xstring.IsValidPath(token) {
			return nil, fmt.Errorf("Invalid Resource: %s", token)
		}
		if _, allowedGlobally := conf.Resources[token]; len(conf.Resources) > 0 && !allowedGlobally {
			return nil, fmt.Errorf("Unsupported Resource: %s", token)
		}
		if len(next) >= 4096 {
			return nil, fmt.Errorf("Too many Resources")
		}
		if !targetIsOwner && !resourceAllowedBy(operatorResources, token) {
			return nil, fmt.Errorf("Resource exceeds operator allowlist: %s", token)
		}
		next[token] = struct{}{}
	}

	if !touched {
		return nil, fmt.Errorf("Invalid Resource")
	}
	// A remove-all followed by additions temporarily carries the None sentinel
	// alongside real paths. Normalize that command state before intersecting it;
	// otherwise the sentinel would incorrectly turn a valid replacement into
	// deny-all.
	if len(next) > 1 {
		delete(next, "None")
	}
	if !targetIsOwner {
		if len(next) == 0 {
			next = cloneResourceSet(operatorResources)
		}
		next = constrainResourceSet(next, operatorResources)
	}
	if len(next) > 1 {
		delete(next, "None")
	}
	return cloneResourceSet(next), nil
}

// applyModelUpdateCommand mirrors the existing AllowModels update language:
// +/- tokens mutate the current set, -* means deny all, +* (or + =) restores
// the inherited bound for non-owners and unrestricted access for an owner.
// Existing model validation and glob authorization helpers remain authoritative.
func applyModelUpdateCommand(current models.AllowSet, command string, operatorModels models.AllowSet, targetIsOwner bool, oid uint) (models.AllowSet, error) {
	next := cloneModelSet(current)
	tokens := xstring.SplitString(command, xstring.Delimiters2)
	isRemoving := false
	touched := false

	for i, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		touched = true
		if strings.HasPrefix(token, "-") {
			isRemoving = true
			token = strings.TrimSpace(strings.TrimPrefix(token, "-"))
		} else if strings.HasPrefix(token, "+") {
			isRemoving = false
			token = strings.TrimSpace(strings.TrimPrefix(token, "+"))
		} else if i == 0 || strings.HasPrefix(tokens[i-1], "+") {
			isRemoving = false
		}
		if token == "" {
			return nil, fmt.Errorf("Invalid Model")
		}

		if token == "*" || token == "=" {
			if isRemoving {
				next = models.AllowSet{"None": struct{}{}}
			} else if targetIsOwner {
				next = make(models.AllowSet)
			} else {
				next = cloneModelSet(operatorModels)
			}
			continue
		}

		if isRemoving {
			delete(next, token)
			continue
		}
		if !xstring.Match(xstring.ValidModelRegex, strings.ReplaceAll(token, "*", "x")) {
			return nil, fmt.Errorf("Invalid Model: %s", token)
		}
		if !modelExistsFor(oid, token) && !strings.Contains(token, "*") {
			return nil, fmt.Errorf("Unsupported Model: %s", token)
		}
		if len(next) >= 4096 {
			return nil, fmt.Errorf("Too many AllowModels")
		}
		if !targetIsOwner && !modelAllowedBy(operatorModels, token) {
			return nil, fmt.Errorf("Model exceeds operator allowlist: %s", token)
		}
		next[token] = struct{}{}
	}

	if !touched {
		return nil, fmt.Errorf("Invalid Model")
	}
	if len(next) > 1 {
		delete(next, "None")
	}
	if !targetIsOwner {
		if len(next) == 0 {
			next = cloneModelSet(operatorModels)
		}
		var err error
		next, err = constrainModelSet(next, operatorModels)
		if err != nil {
			return nil, err
		}
	}
	if len(next) > 1 {
		delete(next, "None")
	}
	resetAllowModels(next)
	return cloneModelSet(next), nil
}

func scopedResourceMatchedCount(scope string, descendantCount int64) int64 {
	if scope == resourceUpdateScopeTree || scope == resourceUpdateScopeSelf {
		return descendantCount + 1
	}
	return descendantCount
}

func resourceAncestorIDs(dna string) ([]uint, error) {
	dna = strings.TrimSpace(dna)
	if dna == "." {
		return nil, nil
	}
	if !strings.HasPrefix(dna, ".") || !strings.HasSuffix(dna, ".") {
		return nil, fmt.Errorf("invalid user DNA")
	}
	parts := strings.Split(strings.Trim(dna, "."), ".")
	ids := make([]uint, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil || value == 0 {
			return nil, fmt.Errorf("invalid user DNA")
		}
		ids = append(ids, uint(value))
	}
	return ids, nil
}

func validateResourceAncestorChain(lockedUsers map[uint]*models.User, target *models.User, ancestorIDs []uint) bool {
	if target == nil {
		return false
	}
	expectedDNA := "."
	for _, ancestorID := range ancestorIDs {
		ancestor := lockedUsers[ancestorID]
		if ancestor == nil {
			return false
		}
		expectedDNA += fmt.Sprintf("%d.", ancestorID)
	}
	if target.DNA != expectedDNA {
		return false
	}
	if len(ancestorIDs) > 0 && target.PID != ancestorIDs[len(ancestorIDs)-1] {
		return false
	}
	return true
}

func isScopedResourceRequestError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.HasPrefix(message, "Invalid ") ||
		strings.HasPrefix(message, "Unsupported ") ||
		strings.HasPrefix(message, "Too many ") ||
		strings.HasPrefix(message, "Resource exceeds ") ||
		strings.HasPrefix(message, "Model exceeds ") ||
		strings.Contains(message, ": Invalid AllowModels:")
}

func writeScopedResourceResponse(w http.ResponseWriter, response scopedResourceUpdateResponse) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Error encoding JSON", http.StatusInternalServerError)
	}
}

func scopedPermissionAction(commands scopedPermissionCommands) string {
	switch {
	case commands.UpdateResources && commands.UpdateModels:
		return "update_permissions"
	case commands.UpdateModels:
		return "update_models"
	default:
		return "update_resources"
	}
}

// canManageUser reports whether operator may act on target and its subtree:
// itself or a descendant. Root reaches every tenant as the top of the DNA tree.
func canManageUser(operator, target *models.User) bool {
	if operator == nil || target == nil {
		return false
	}
	return operator.ID == target.ID || isAncestor(operator, target)
}

func updatePermissionsWithScope(w http.ResponseWriter, r *http.Request, p *ProxyHandler, operator, target *models.User, commands scopedPermissionCommands, scope string, dryRun bool) {
	freshTarget, err := p.user.Get(target.ID)
	if errors.Is(err, repo.ErrUserNotFound) {
		http.Error(w, "User not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "Error getting user", http.StatusInternalServerError)
		return
	}
	if freshTarget == nil {
		http.Error(w, "User not found", http.StatusNotFound)
		return
	}
	target = freshTarget
	// Reject cross-tenant numeric-ID requests before enumerating or locking the
	// target tree. The transaction repeats this check against locked DB rows.
	if !canManageUser(operator, target) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	ancestorIDs, err := resourceAncestorIDs(target.DNA)
	if err != nil {
		http.Error(w, "Invalid user tree", http.StatusConflict)
		return
	}

	var descendants []repo.UserTreeNode
	if scope != resourceUpdateScopeSelf {
		descendants, err = p.user.DescendantTree(target)
		if err != nil {
			http.Error(w, "Error getting descendants", http.StatusInternalServerError)
			return
		}
		if scopedResourceMatchedCount(scope, int64(len(descendants))) > repo.MaxRecords {
			http.Error(w, "Too many target users", http.StatusBadRequest)
			return
		}
	}

	selectedIDs := make([]uint, 0, len(descendants)+1)
	if scope != resourceUpdateScopeDescendants {
		selectedIDs = append(selectedIDs, target.ID)
	}
	for i := range descendants {
		selectedIDs = append(selectedIDs, descendants[i].ID)
	}
	if scopedResourceAfterEnumerationHook != nil {
		scopedResourceAfterEnumerationHook(target.ID)
	}

	response := scopedResourceUpdateResponse{
		Action:  scopedPermissionAction(commands),
		Scope:   scope,
		DryRun:  dryRun,
		RootID:  target.ID,
		Results: make([]scopedResourceUpdateResult, 0, len(selectedIDs)),
	}

	lockIDs := append([]uint(nil), selectedIDs...)
	lockIDs = append(lockIDs, ancestorIDs...)
	lockIDs = append(lockIDs, target.ID, target.PID, operator.ID)
	unlockRuntimeUsers := lockUserMutexesInOrder(p, lockIDs)
	defer unlockRuntimeUsers()

	// The operator may have spent its remaining balance during enumeration.
	liveOperator := userForLockedMutation(p, operator)
	if !canMutateLockedUser(operator, liveOperator, true) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	updatedPermissions := make(map[uint]scopedPermissionChanges)
	effectivePermissions := make(map[uint]scopedPermissionState, len(descendants)+1)
	var persistedAt time.Time
	var rows map[uint]*models.User
	err = p.user.WithUsersLockTx(lockIDs, func(tx *gorm.DB, lockedUsers map[uint]*models.User) error {
		rows = lockedUsers
		lockedOperator := lockedUsers[operator.ID]
		lockedTarget := lockedUsers[target.ID]
		if lockedOperator == nil || lockedTarget == nil {
			return gorm.ErrRecordNotFound
		}
		p.mergeLatestUserUsageForLockedTx(lockedOperator, liveOperator)
		if !canMutateLockedUser(operator, lockedOperator, true) {
			return errScopedResourceForbidden
		}
		if !canManageUser(lockedOperator, lockedTarget) {
			return errScopedResourceForbidden
		}
		if lockedTarget.PID != target.PID || lockedTarget.DNA != target.DNA {
			return errScopedResourceTreeChanged
		}
		if !validateResourceAncestorChain(lockedUsers, lockedTarget, ancestorIDs) {
			return errScopedResourceTreeChanged
		}
		if scope != resourceUpdateScopeSelf {
			currentDescendants, err := p.user.GetDescendantsByParentInTx(tx, lockedTarget)
			if err != nil {
				return err
			}
			currentMatched := scopedResourceMatchedCount(scope, int64(len(currentDescendants)))
			if currentMatched > int64(repo.MaxRecords) {
				return fmt.Errorf("Too many target users")
			}
			if !slices.Equal(descendants, currentDescendants) {
				return errScopedResourceTreeChanged
			}
		}

		targetIsOperator := lockedTarget.ID == lockedOperator.ID
		targetIsUnboundedOwner := targetIsOperator && isOwner(lockedTarget)

		var resourceBound, modelBound models.AllowSet
		if commands.UpdateResources {
			resourceBound = cloneResourceSet(lockedOperator.Resources)
		}
		if commands.UpdateModels {
			modelBound = cloneModelSet(lockedOperator.AllowModels)
		}
		if !targetIsUnboundedOwner {
			var ancestorResourceBound, ancestorModelBound models.AllowSet
			if commands.UpdateResources {
				ancestorResourceBound = make(models.AllowSet)
			}
			if commands.UpdateModels {
				ancestorModelBound = make(models.AllowSet)
			}
			for _, ancestorID := range ancestorIDs {
				if commands.UpdateResources {
					ancestorResourceBound = constrainResourceSet(ancestorResourceBound, lockedUsers[ancestorID].Resources)
				}
				if commands.UpdateModels {
					ancestorModelBound, err = constrainModelSet(ancestorModelBound, lockedUsers[ancestorID].AllowModels)
					if err != nil {
						return err
					}
				}
			}
			if commands.UpdateResources {
				resourceBound = constrainResourceSet(resourceBound, ancestorResourceBound)
			}
			if commands.UpdateModels {
				modelBound, err = constrainModelSet(modelBound, ancestorModelBound)
				if err != nil {
					return err
				}
			}
		}

		var resourcePolicy models.AllowSet
		if commands.UpdateResources {
			resourcePolicy, err = applyResourceUpdateCommand(lockedTarget.Resources, commands.Resources, resourceBound, targetIsUnboundedOwner)
			if err != nil {
				return err
			}
		}
		var modelPolicy models.AllowSet
		if commands.UpdateModels {
			modelPolicy, err = applyModelUpdateCommand(lockedTarget.AllowModels, commands.AllowModels, modelBound, targetIsUnboundedOwner, ownerIDForUser(lockedTarget))
			if err != nil {
				return err
			}
		}

		// The policy helpers return fresh sets. Keep only the two effective
		// ACLs per node, without cloning the account, its mappers or credits.
		record := func(user *models.User, state scopedPermissionState) {
			effectivePermissions[user.ID] = state
			resourceChanged := commands.UpdateResources && !maps.Equal(user.Resources, state.Resources)
			modelsChanged := commands.UpdateModels && !maps.Equal(user.AllowModels, state.AllowModels)
			changed := resourceChanged || modelsChanged
			response.Results = append(response.Results, scopedResourceUpdateResult{
				ID: user.ID, PID: user.PID, Changed: changed,
				ResourcesChanged: resourceChanged, AllowModelsChanged: modelsChanged,
			})
			if resourceChanged {
				response.ResourcesUpdatedCount++
			}
			if modelsChanged {
				response.AllowModelsUpdatedCount++
			}
			if changed {
				response.UpdatedCount++
				updatedPermissions[user.ID] = scopedPermissionChanges{Resources: resourceChanged, AllowModels: modelsChanged}
			} else {
				response.UnchangedCount++
			}
		}

		if scope == resourceUpdateScopeDescendants {
			// The target keeps its original permissions as a bound on its children.
			effectivePermissions[target.ID] = scopedPermissionState{
				Resources: lockedTarget.Resources, AllowModels: lockedTarget.AllowModels,
			}
		} else {
			record(lockedTarget, scopedPermissionState{Resources: resourcePolicy, AllowModels: modelPolicy})
		}

		// The snapshot is in ID order. Stable sorting keeps that order within
		// each generation and ensures every parent is visited before its children.
		slices.SortStableFunc(descendants, func(a, b repo.UserTreeNode) int {
			return strings.Count(a.DNA, ".") - strings.Count(b.DNA, ".")
		})
		for _, node := range descendants {
			user := lockedUsers[node.ID]
			if user == nil {
				return gorm.ErrRecordNotFound
			}
			effectiveParent, found := effectivePermissions[user.PID]
			if !found {
				return fmt.Errorf("invalid descendant hierarchy for user %d", user.ID)
			}
			var state scopedPermissionState
			if commands.UpdateResources {
				nextResources := constrainResourceSet(user.Resources, resourcePolicy)
				state.Resources = constrainResourceSet(nextResources, effectiveParent.Resources)
			}
			if commands.UpdateModels {
				nextModels, err := constrainModelSet(user.AllowModels, modelPolicy)
				if err == nil {
					state.AllowModels, err = constrainModelSet(nextModels, effectiveParent.AllowModels)
				}
				if err != nil {
					return fmt.Errorf("Invalid AllowModels for user %d: %s", user.ID, strings.TrimPrefix(err.Error(), "Invalid AllowModels: "))
				}
			}
			record(user, state)
		}

		response.MatchedCount = len(response.Results)
		if dryRun {
			return nil
		}

		// Resolve balances before committing any changes. An unreadable
		// baseline must not be replaced by a stale full account snapshot.
		for batch := range slices.Chunk(selectedIDs, 256) {
			ids := batch
			if conf.SingleMode {
				ids = nil
				for _, id := range batch {
					if _, ok := p.userCache.Load(id); !ok {
						ids = append(ids, id)
					}
				}
			}
			remote, err := conf.Redis.GetUsersByIDs(ids)
			if err != nil {
				return fmt.Errorf("refresh scoped accounts: %w", err)
			}
			for _, recent := range remote {
				if row := rows[recent.ID]; row != nil {
					p.getUserLock(recent.ID).mergeSharedUsage(row, recent)
				}
			}
		}

		persistedAt = time.Now()
		for _, id := range selectedIDs {
			changes, changed := updatedPermissions[id]
			if !changed {
				continue
			}
			state := effectivePermissions[id]
			var resources, allowModels *models.AllowSet
			if changes.Resources {
				resources = &state.Resources
			}
			if changes.AllowModels {
				allowModels = &state.AllowModels
			}
			if err := p.user.UpdateUserACLsInTx(tx, id, resources, allowModels, persistedAt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errScopedResourceForbidden) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if errors.Is(err, errScopedResourceTreeChanged) {
			http.Error(w, "User tree changed; retry the request", http.StatusConflict)
			return
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "User not found", http.StatusNotFound)
			return
		}
		if isScopedResourceRequestError(err) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, "Error updating user permissions", http.StatusInternalServerError)
		return
	}

	if !dryRun {
		for _, id := range selectedIDs {
			user, found := getUserFromCacheByID(id, p)
			if !found || !conf.SingleMode {
				row := rows[id]
				normalizeMutableUser(row)
				if found {
					mergeUsageFromRedis(row, user)
					*user = *row
				} else {
					user, _ = publishMutableUser(id, row, p)
				}
			}
			state := effectivePermissions[id]
			if commands.UpdateResources {
				user.Resources = state.Resources
			}
			if commands.UpdateModels {
				user.AllowModels = state.AllowModels
			}
			if _, changed := updatedPermissions[id]; changed {
				user.UpdatedAt = persistedAt
			}
			p.userTime.Store(id, user.UpdatedAt)
		}
	}

	// Drop all tree locks before syncing individual users. Never block on
	// the notification queue while its consumer could need the same lock.
	unlockRuntimeUsers()

	if !dryRun {
		for _, id := range selectedIDs {
			p.syncUserPermissions(id)
			HandleUserChange(id, p)
		}
		p.setOperation(r, operator, ActionUpdateUser, target, fmt.Sprintf("Updated permissions with scope %s: matched %d, updated %d, resources %d, models %d", scope, response.MatchedCount, response.UpdatedCount, response.ResourcesUpdatedCount, response.AllowModelsUpdatedCount))
	}

	writeScopedResourceResponse(w, response)
}

// Read the current state just before publishing each member. A large sweep
// can overlap a newer key rotation, permission change or account deletion.
func (p *ProxyHandler) syncUserPermissions(id uint) {
	mu := p.getUserLock(id)
	mu.lockForChange()
	defer mu.persist.Unlock()
	value, ok := p.userCache.Load(id)
	if !ok {
		mu.Unlock()
		return
	}
	user := mu.takeSnapshot(value.(*models.User))
	mu.Unlock()
	delInvalidUser(user.PartialKey, p)
	if err := mu.writeSnapshot(user); err != nil {
		log.Printf("Failed to synchronize scoped permissions for user %d to Redis: %v", id, err)
	}
}
