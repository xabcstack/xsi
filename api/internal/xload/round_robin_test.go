package xload

import (
	"fmt"
	"sync"
	"testing"
)

func TestRoundRobinSetNextPositionStartsAtRequestedSlot(t *testing.T) {
	one, two, three := 1, 2, 3

	rr, err := NewRoundRobin(&one, &two, &three)
	if err != nil {
		t.Fatalf("NewRoundRobin() error = %v", err)
	}

	rr.SetNextPosition(0)
	if got := rr.Next(); got == nil || *got != 1 {
		t.Fatalf("SetNextPosition(0) first Next = %v, want 1", derefInt(got))
	}

	rr.SetNextPosition(2)
	if got := rr.Next(); got == nil || *got != 3 {
		t.Fatalf("SetNextPosition(2) first Next = %v, want 3", derefInt(got))
	}
}

func TestRoundRobinSetNextPositionWrapsSingleElement(t *testing.T) {
	one := 1

	rr, err := NewRoundRobin(&one)
	if err != nil {
		t.Fatalf("NewRoundRobin() error = %v", err)
	}

	rr.Index.Store(99)
	rr.SetNextPosition(7)

	if rr.Index.Load() != 0 {
		t.Fatalf("single-element Index = %d, want 0", rr.Index.Load())
	}

	if got := rr.Next(); got == nil || *got != 1 {
		t.Fatalf("single-element first Next = %v, want 1", derefInt(got))
	}
}

func TestRoundRobinNextWithPositionIsSelfConsistent(t *testing.T) {
	values := []int{1, 2, 3, 4}
	objects := []*int{&values[0], &values[1], &values[2], &values[3]}

	rr, err := NewRoundRobin(objects...)
	if err != nil {
		t.Fatalf("NewRoundRobin() error = %v", err)
	}

	for position := range objects {
		rr.SetNextPosition(uint32(position))

		// Serial selections still rotate in order, including across wraparound.
		for step := range 2 * len(objects) {
			got, index, length := rr.NextWithPosition()
			want := (position + step) % len(objects)
			if length != uint32(len(objects)) || index%length != uint32(want) || got != objects[want] {
				t.Fatalf("start=%d step=%d: got object=%v index=%d length=%d, want slot %d of %d",
					position, step, derefInt(got), index, length, want, len(objects))
			}
		}
	}
}

func TestRoundRobinNextMatchingUsesOneSnapshotAndLocalPosition(t *testing.T) {
	one, two, three := 1, 2, 3
	rr, err := NewRoundRobin(&one, &two, &three)
	if err != nil {
		t.Fatal(err)
	}
	rr.SetNextPosition(0)
	got, index, length := rr.NextMatching(func(candidate *int, count uint32) bool {
		if candidate == &one {
			// A concurrent selection and pool edit between attempts must not
			// make this scan skip the only eligible object.
			rr.SetNextPosition(2)
			if err := rr.Del(&two); err != nil {
				t.Fatal(err)
			}
		}
		return candidate == &two
	})
	if got != &two || length != 3 || index%length != 1 {
		t.Fatalf("got %v at %d/%d, want slot 1 of the original pool", derefInt(got), index, length)
	}
}

func TestRoundRobinSnapshotDoesNotExposeBackingSlice(t *testing.T) {
	one, two, replacement := 1, 2, 3
	objects := []*int{&one, &two}
	rr, err := NewRoundRobin(objects...)
	if err != nil {
		t.Fatalf("NewRoundRobin() error = %v", err)
	}

	objects[0] = &replacement
	copyOfObjects := rr.GetAll()
	if len(copyOfObjects) != 2 || copyOfObjects[0] != &one {
		t.Fatalf("constructor input mutation changed snapshot: %v", copyOfObjects)
	}

	copyOfObjects[0] = &replacement
	rr.SetNextPosition(0)
	if got := rr.Next(); got != &one {
		t.Fatalf("GetAll() result mutation changed snapshot: got %v, want %v", got, &one)
	}
}

func TestRoundRobinSnapshotConcurrentWithMutation(t *testing.T) {
	base := 0
	rr, err := NewRoundRobin(&base)
	if err != nil {
		t.Fatalf("NewRoundRobin() error = %v", err)
	}

	const (
		writers    = 4
		iterations = 10_000
	)

	start := make(chan struct{})
	readerReady := make(chan struct{})
	stop := make(chan struct{})
	readerDone := make(chan struct{})
	var readerErr error

	go func() {
		defer close(readerDone)
		<-start
		got, _, length := rr.NextWithPosition()
		if got == nil || length == 0 {
			readerErr = fmt.Errorf("initial NextWithPosition() returned object=%v length=%d", got, length)
			close(readerReady)
			return
		}
		close(readerReady)
		for {
			select {
			case <-stop:
				return
			default:
			}

			got, _, length := rr.NextWithPosition()
			if got == nil || length == 0 {
				readerErr = fmt.Errorf("NextWithPosition() returned object=%v length=%d", got, length)
				return
			}
		}
	}()

	var writerWG sync.WaitGroup
	writerWG.Add(writers)
	for writer := 0; writer < writers; writer++ {
		writer := writer
		go func() {
			defer writerWG.Done()
			<-start
			<-readerReady
			for iteration := 0; iteration < iterations; iteration++ {
				original := writer*iterations*2 + iteration*2 + 1
				replacement := original + 1
				rr.Add(&original)
				if !rr.Update(&replacement, func(existing, _ *int) bool {
					return existing == &original
				}) {
					t.Errorf("Update() did not find writer %d iteration %d object", writer, iteration)
					return
				}
				if err := rr.Del(&replacement); err != nil {
					t.Errorf("Del() error = %v", err)
					return
				}
			}
		}()
	}

	close(start)
	writerWG.Wait()
	close(stop)
	<-readerDone

	if readerErr != nil {
		t.Fatal(readerErr)
	}
	if got := rr.GetAll(); len(got) != 1 || got[0] != &base {
		t.Fatalf("final objects = %v, want only base", got)
	}
}

func TestRoundRobinConcurrentSelections(t *testing.T) {
	var slots [8]int
	objects := make([]*int, len(slots))
	for i := range slots {
		objects[i] = &slots[i]
	}
	rr, err := NewRoundRobin(objects...)
	if err != nil {
		t.Fatal(err)
	}
	const rounds = 1000
	var wg sync.WaitGroup
	for range len(slots) {
		wg.Go(func() {
			for range rounds {
				obj, index, length := rr.NextWithPosition()
				if length != uint32(len(slots)) || obj != objects[index%length] {
					t.Errorf("inconsistent selection: index=%d length=%d", index, length)
					return
				}
			}
		})
	}
	wg.Wait()
}

func BenchmarkRoundRobinNextWithPosition(b *testing.B) {
	values := make([]int, 16)
	objects := make([]*int, len(values))
	for i := range values {
		values[i] = i
		objects[i] = &values[i]
	}
	rr, err := NewRoundRobin(objects...)
	if err != nil {
		b.Fatalf("NewRoundRobin() error = %v", err)
	}

	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _, _ = rr.NextWithPosition()
		}
	})
}

func derefInt(v *int) interface{} {
	if v == nil {
		return nil
	}
	return *v
}
