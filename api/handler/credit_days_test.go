package handler

import (
	"testing"
	"time"

	"xsi/models"
)

func boolPointer(value bool) *bool {
	return &value
}

func TestResolveCreditDaysCompatibilityAndExplicitMode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		updates      map[string]interface{}
		override     *bool
		wantDays     float64
		wantExplicit bool
		wantCap      bool
		wantError    bool
	}{
		{
			name:         "legacy supplied days keeps cap",
			updates:      map[string]interface{}{"Days": 0.23},
			wantDays:     0.23,
			wantExplicit: true,
			wantCap:      true,
		},
		{
			name:         "omitted days inherits delegated bucket expiry",
			updates:      map[string]interface{}{},
			wantDays:     365,
			wantExplicit: false,
			wantCap:      false,
		},
		{
			name:         "automatic marker ignores supplied days for delegation",
			updates:      map[string]interface{}{"Days": 0.23},
			override:     boolPointer(false),
			wantDays:     0.23,
			wantExplicit: false,
			wantCap:      false,
		},
		{
			name:         "explicit marker preserves short days",
			updates:      map[string]interface{}{"Days": 0.23},
			override:     boolPointer(true),
			wantDays:     0.23,
			wantExplicit: true,
			wantCap:      true,
		},
		{
			name:      "explicit marker requires days",
			updates:   map[string]interface{}{},
			override:  boolPointer(true),
			wantError: true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := resolveCreditDays(tt.updates, true, 1000, tt.override)
			if tt.wantError {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveCreditDays returned error: %v", err)
			}
			if got.Days != tt.wantDays || got.DefaultDays != 365 || got.IsExplicit != tt.wantExplicit || got.UseDelegatedDaysCap != tt.wantCap {
				t.Fatalf("unexpected resolution: got %+v, want days=%v default=365 explicit=%v cap=%v", got, tt.wantDays, tt.wantExplicit, tt.wantCap)
			}
		})
	}
}

func TestDelegatedCreditExpiryCapUsesLatestActiveParentBucket(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	soon := now.Add(6 * time.Hour)
	latest := now.AddDate(0, 1, 0)
	parent := models.CreditBalance{
		{Balance: 100, Reference: "newest-first", ExpiresAt: latest},
		{Balance: 50, Reference: "expired", ExpiresAt: now.Add(-time.Hour)},
		{Balance: -10, Reference: "debt", ExpiresAt: now.AddDate(0, 2, 0)},
		{Balance: 20, Reference: "old-last", ExpiresAt: soon},
	}

	if got := delegatedCreditExpiryCap(parent, time.Time{}, now); !got.Equal(latest) {
		t.Fatalf("automatic expiry should use latest active parent bucket %v, got %v", latest, got)
	}

	manual := now.Add(12 * time.Hour)
	if got := delegatedCreditExpiryCap(parent, manual, now); !got.Equal(manual) {
		t.Fatalf("explicit short expiry should be preserved as %v, got %v", manual, got)
	}

	tooLong := now.AddDate(0, 2, 0)
	if got := delegatedCreditExpiryCap(parent, tooLong, now); !got.Equal(latest) {
		t.Fatalf("explicit expiry should not exceed latest parent bucket %v, got %v", latest, got)
	}
}
