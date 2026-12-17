package handler

import (
	"testing"
	"time"

	"xsi/conf"
)

// One owner's failing upstream must not push a different owner over the
// SwitchOver threshold for the same model name.
func TestRecordModelFailureIsScopedPerOwner(t *testing.T) {
	MuK.Lock()
	modelCancelCount = make(map[ownerModelKey]int)
	modelCancelTime = make(map[ownerModelKey]time.Time)
	MuK.Unlock()

	t.Cleanup(func() {
		MuK.Lock()
		modelCancelCount = make(map[ownerModelKey]int)
		modelCancelTime = make(map[ownerModelKey]time.Time)
		MuK.Unlock()
	})

	const model = "gpt-5"
	threshold := conf.ModelFailoverThreshold
	if threshold <= 0 {
		threshold = 5
	}
	now := time.Now()

	MuK.Lock()
	defer MuK.Unlock()

	for i := 1; i < threshold; i++ {
		if triggered := recordModelFailureLocked(ownerModelKey{OID: 1, XModel: model}, now); triggered {
			t.Fatalf("owner 1 triggered failover after %d failures, want >= %d", i, threshold)
		}
	}

	// The next failure belongs to a different owner and must start its own count.
	if triggered := recordModelFailureLocked(ownerModelKey{OID: 2, XModel: model}, now); triggered {
		t.Fatal("owner 2 inherited owner 1's failure count")
	}
	if got := modelCancelCount[ownerModelKey{OID: 2, XModel: model}]; got != 1 {
		t.Fatalf("owner 2 failure count = %d, want 1", got)
	}

	// Owner 1 still reaches its own threshold independently.
	if triggered := recordModelFailureLocked(ownerModelKey{OID: 1, XModel: model}, now); !triggered {
		t.Fatalf("owner 1 did not trigger failover at threshold %d", threshold)
	}
}

// A SwitchOver in one tenant must not disturb another tenant's in-flight switch
// for the same model name. Before the stacks were keyed per tenant, the second
// owner's mismatched level wiped the first owner's sessions and timers, and the
// first owner could stay parked on the switched level forever.
func TestModelSwitchStacksAreScopedPerOwner(t *testing.T) {
	MuK.Lock()
	modelSwitchStacks = make(map[ownerModelKey]*modelSwitchStack)
	MuK.Unlock()

	t.Cleanup(func() {
		MuK.Lock()
		modelSwitchStacks = make(map[ownerModelKey]*modelSwitchStack)
		MuK.Unlock()
	})

	const model = "gpt-5"
	ownerA := ownerModelKey{OID: 1, XModel: model}
	ownerB := ownerModelKey{OID: 2, XModel: model}

	MuK.Lock()
	modelSwitchStacks[ownerA] = &modelSwitchStack{
		baseLevel: 1,
		sessions: []*modelSwitchSession{{
			id:        1,
			fromLevel: 1,
			toLevel:   2,
			startedAt: time.Now(),
		}},
	}
	MuK.Unlock()

	// Owner B observing its own, different level must leave owner A untouched.
	MuK.Lock()
	stateB, ok := modelSwitchStacks[ownerB]
	if !ok {
		stateB = &modelSwitchStack{baseLevel: 1}
		modelSwitchStacks[ownerB] = stateB
	}
	p := &ProxyHandler{}
	p.syncSwitchStackWithLevelLocked(stateB, 1)
	stateA := modelSwitchStacks[ownerA]
	MuK.Unlock()

	if stateA == nil || len(stateA.sessions) != 1 {
		t.Fatalf("owner 1 sessions = %v, want its single session preserved", stateA)
	}
	if stateA.sessions[0].id != 1 {
		t.Fatalf("owner 1 session id = %d, want 1", stateA.sessions[0].id)
	}
	if stateA.baseLevel != 1 {
		t.Fatalf("owner 1 baseLevel = %d, want 1", stateA.baseLevel)
	}
}

// finalizeModelSwitch must only resolve the stack it was scheduled for.
func TestFinalizeModelSwitchOnlyTouchesItsOwnTenant(t *testing.T) {
	MuK.Lock()
	modelSwitchStacks = make(map[ownerModelKey]*modelSwitchStack)
	MuK.Unlock()

	t.Cleanup(func() {
		MuK.Lock()
		modelSwitchStacks = make(map[ownerModelKey]*modelSwitchStack)
		MuK.Unlock()
	})

	const model = "gpt-5"
	ownerA := ownerModelKey{OID: 1, XModel: model}
	ownerB := ownerModelKey{OID: 2, XModel: model}

	MuK.Lock()
	for _, key := range []ownerModelKey{ownerA, ownerB} {
		modelSwitchStacks[key] = &modelSwitchStack{
			baseLevel: 1,
			sessions: []*modelSwitchSession{{
				id:        int64(key.OID),
				fromLevel: 1,
				toLevel:   1, // equal levels so no restore call is attempted
				startedAt: time.Now(),
			}},
		}
	}
	MuK.Unlock()

	p := &ProxyHandler{}
	p.finalizeModelSwitch(ownerA, 1)

	MuK.Lock()
	_, aStillPresent := modelSwitchStacks[ownerA]
	stateB, bStillPresent := modelSwitchStacks[ownerB]
	MuK.Unlock()

	if aStillPresent {
		t.Fatal("owner 1 stack was not resolved by its own finalize")
	}
	if !bStillPresent || len(stateB.sessions) != 1 {
		t.Fatal("owner 2 stack was collaterally cleared")
	}
}
