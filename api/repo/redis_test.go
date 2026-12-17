package repo

import (
	"testing"
	"time"

	"xsi/models"

	"github.com/alicebob/miniredis/v2"
)

func TestIndependentEqualAccountWritesConflict(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	user := &models.User{ID: 42, PartialKey: "same", UpdatedAt: time.Unix(100, 0)}
	if err := client.UpdateUser(user); err != nil {
		t.Fatal(err)
	}
	// Cover legacy and versioned baselines. Two gateways may charge the same
	// amount at the same timestamp. Only one of them can consume the baseline.
	for count := int64(0); count < 2; count++ {
		current, previous, err := client.GetUserForUpdate(user.ID)
		if err != nil || current.Requests != count {
			t.Fatalf("read account before write %d: %v", count+1, err)
		}
		current.Requests++
		for _, want := range []bool{true, false} {
			ok, err := client.UpdateUserIfUnchanged(current, previous)
			if err != nil || ok != want {
				t.Fatalf("write %d: saved=%v, want %v, err=%v", count+1, ok, want, err)
			}
		}
	}
}
