package handler

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"xsi/models"
)

func TestMutableUserColdLoadCoalescesAndSerializesSnapshot(t *testing.T) {
	const (
		userID  = uint(42)
		callers = 32
	)

	p := &ProxyHandler{}
	dbUser := &models.User{
		ID:          userID,
		Level:       3,
		ModelMapper: models.ModelMapper{"source": "database"},
	}

	var redisGets atomic.Int32
	var dbGets atomic.Int32
	var redisUpdates atomic.Int32
	flightGate := make(chan struct{})
	dbRelease := make(chan struct{})
	redisRelease := make(chan struct{})
	redisSnapshot := make(chan *models.User, 1)
	var callersAtFlight sync.WaitGroup
	callersAtFlight.Add(callers)

	source := mutableUserLoadSource{
		beforeFlight: func() {
			callersAtFlight.Done()
			<-flightGate
		},
		getFromRedis: func(uint) (*models.User, error) {
			redisGets.Add(1)
			return nil, errors.New("cache miss")
		},
		getFromDB: func(uint) (*models.User, error) {
			dbGets.Add(1)
			<-dbRelease
			return cloneUserState(dbUser), nil
		},
		updateRedis: func(snapshot *models.User) error {
			redisUpdates.Add(1)
			redisSnapshot <- snapshot
			<-redisRelease
			return nil
		},
	}

	results := make(chan *models.User, callers)
	var calls sync.WaitGroup
	calls.Add(callers)
	for range callers {
		go func() {
			defer calls.Done()
			user, found := loadMutableUserByIDCold(userID, p, source)
			if !found {
				results <- nil
				return
			}
			results <- user
		}()
	}

	// Every caller has reached the cold path before any may enter the flight.
	callersAtFlight.Wait()
	close(flightGate)
	close(dbRelease)

	snapshot := <-redisSnapshot
	cacheValue, cached := p.userCache.Load(uint(42))
	live, liveOK := cacheValue.(*models.User)
	if cached && liveOK {
		live.ModelMapper["source"] = "live mutation"
	}
	snapshotValue := snapshot.ModelMapper["source"]
	close(redisRelease)

	calls.Wait()
	close(results)

	if !cached || !liveOK || live == nil {
		t.Fatal("cold load did not publish a live user pointer")
	}
	if snapshot == live {
		t.Fatal("Redis update received the published live pointer")
	}
	if snapshotValue != "database" {
		t.Fatalf("Redis snapshot shared mutable map state: got %q", snapshotValue)
	}
	if got := dbGets.Load(); got != 1 {
		t.Fatalf("database loads = %d, want 1", got)
	}
	if got := redisGets.Load(); got != 1 {
		t.Fatalf("Redis loads = %d, want 1", got)
	}
	if got := redisUpdates.Load(); got != 1 {
		t.Fatalf("Redis updates = %d, want 1", got)
	}

	for user := range results {
		if user == nil {
			t.Fatal("cold load unexpectedly returned not found")
		}
		if user != live {
			t.Fatalf("cold load returned pointer %p, want published pointer %p", user, live)
		}
		if user.OID != userID || user.VirtualLevel != dbUser.Level {
			t.Fatalf("user was not normalized: OID=%d VirtualLevel=%d", user.OID, user.VirtualLevel)
		}
	}
}
