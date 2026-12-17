package xload

import (
	"errors"
	"sync"
	"sync/atomic"
)

// ErrorNoObjectsProvided is the error that occurs when no objects are provided.
var ErrorNoObjectsProvided = errors.New("no objects provided")

type RoundRobin[O any] struct {
	snapshot atomic.Pointer[roundRobinSnapshot[O]]
	Index    atomic.Uint32
	Length   uint32
	mu       sync.Mutex
	// ProbedAt is a caller-owned UnixNano timestamp for throttling periodic
	// checks of this pool; RoundRobin itself never reads it.
	ProbedAt atomic.Int64
}

// roundRobinSnapshot is immutable after publication. Readers always select
// from one complete snapshot while the infrequent writers publish a copied
// slice, so a concurrent Add or Del cannot invalidate an in-flight index.
type roundRobinSnapshot[O any] struct {
	objects []*O
}

// New returns RoundRobin implementation with roundrobin.
func NewRoundRobin[O any](objects ...*O) (*RoundRobin[O], error) {
	if len(objects) == 0 {
		return nil, ErrorNoObjectsProvided
	}

	initial := make([]*O, len(objects))
	copy(initial, objects)

	rr := &RoundRobin[O]{}
	rr.publish(initial)
	return rr, nil
}

func (r *RoundRobin[O]) publish(objects []*O) {
	r.snapshot.Store(&roundRobinSnapshot[O]{objects: objects})
	// Length remains available for existing callers. Selection itself uses the
	// snapshot length so the two values can never form an unsafe slice index.
	atomic.StoreUint32(&r.Length, uint32(len(objects)))
}

func (r *RoundRobin[O]) loadSnapshot() *roundRobinSnapshot[O] {
	if r == nil {
		return nil
	}
	return r.snapshot.Load()
}

// Len returns the size of one published snapshot.
func (r *RoundRobin[O]) Len() uint32 {
	snapshot := r.loadSnapshot()
	if snapshot == nil {
		return 0
	}
	return uint32(len(snapshot.objects))
}

// Add adds an object to the round robin.
func (r *RoundRobin[O]) Add(obj *O) {
	r.mu.Lock()
	defer r.mu.Unlock()

	current := r.loadSnapshot()
	currentLength := 0
	if current != nil {
		currentLength = len(current.objects)
	}
	next := make([]*O, currentLength+1)
	if current != nil {
		copy(next, current.objects)
	}
	next[currentLength] = obj
	r.publish(next)
}

// Del deletes an object from the round robin.
func (r *RoundRobin[O]) Del(obj *O) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	current := r.loadSnapshot()
	if current == nil {
		return nil
	}

	index := -1
	for i, o := range current.objects {
		if o == obj {
			index = i
			break
		}
	}

	if index == -1 {
		return nil
	}

	next := make([]*O, len(current.objects)-1)
	copy(next, current.objects[:index])
	copy(next[index:], current.objects[index+1:])
	r.publish(next)

	return nil
}

// Next returns the next object.
func (r *RoundRobin[O]) Next() *O {
	obj, _, _ := r.NextWithPosition()
	return obj
}

// NextWithPosition returns the selected object, cursor and snapshot length
// from the same snapshot. Concurrent selections may share a position.
func (r *RoundRobin[O]) NextWithPosition() (*O, uint32, uint32) {
	snapshot := r.loadSnapshot()
	if snapshot == nil {
		return nil, 0, 0
	}

	length := uint32(len(snapshot.objects))
	switch length {
	case 0:
		return nil, 0, 0
	case 1:
		return snapshot.objects[0], r.Index.Load(), 1
	default:
		// Rotation is approximate. Separate loads and stores allow lost
		// steps without a Go data race or a contended atomic increment.
		index := r.Index.Load() + 1
		r.Index.Store(index)
		return snapshot.objects[index%length], index, length
	}
}

// NextMatching scans one immutable snapshot from a single cursor read.
// Other callers may share the start, but cannot skip a candidate in this scan.
func (r *RoundRobin[O]) NextMatching(accept func(*O, uint32) bool) (*O, uint32, uint32) {
	snapshot := r.loadSnapshot()
	if snapshot == nil || len(snapshot.objects) == 0 {
		return nil, 0, 0
	}

	length := uint32(len(snapshot.objects))
	index := r.Index.Load() + 1
	for range length {
		slot := index % length
		obj := snapshot.objects[slot]
		if accept(obj, length) {
			if length == 1 {
				return obj, index - 1, 1
			}
			r.Index.Store(index)
			return obj, index, length
		}
		index = slot + 1
	}
	return nil, 0, 0
}

// SetNextPosition prepares the round robin so the next Next call returns position.
func (r *RoundRobin[O]) SetNextPosition(position uint32) {
	length := r.Len()
	if length <= 1 {
		r.Index.Store(0)
		return
	}

	r.Index.Store((position%length + length - 1) % length)
}

// Range visits one immutable snapshot without copying or exposing its slice.
func (r *RoundRobin[O]) Range(visit func(index, length int, obj *O)) {
	if snapshot := r.loadSnapshot(); snapshot != nil {
		for i, obj := range snapshot.objects {
			visit(i, len(snapshot.objects), obj)
		}
	}
}

// GetAll returns a copy of all objects in the round robin
func (r *RoundRobin[O]) GetAll() []*O {
	snapshot := r.loadSnapshot()
	if snapshot == nil {
		return make([]*O, 0)
	}

	result := make([]*O, len(snapshot.objects))
	copy(result, snapshot.objects)
	return result
}

// Update updates an object in the round robin based on a comparison function
// The compare function should return true if the object matches
func (r *RoundRobin[O]) Update(newObj *O, compare func(*O, *O) bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	current := r.loadSnapshot()
	if current == nil {
		return false
	}

	for i, obj := range current.objects {
		if compare(obj, newObj) {
			next := make([]*O, len(current.objects))
			copy(next, current.objects)
			next[i] = newObj
			r.publish(next)
			return true
		}
	}
	return false
}

// Find finds an object based on a predicate function
func (r *RoundRobin[O]) Find(predicate func(*O) bool) (*O, int) {
	snapshot := r.loadSnapshot()
	if snapshot == nil {
		return nil, -1
	}

	for i, obj := range snapshot.objects {
		if predicate(obj) {
			return obj, i
		}
	}
	return nil, -1
}
