// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package takt

import (
	"sync"
	"unsafe"

	"code.hybscloud.com/iobuf"
)

// CompletionMemory provides the [Completion] buffer used by a [Loop].
//
// It is consulted once at construction ([CompletionMemory.CompletionBuf]) and
// once at explicit [Loop.Drain] ([CompletionMemory.Release]). Completion or
// failure alone does not return the slab; callers must still drain the loop.
// A provider can use [CompletionBufSize] to read the requested size with its
// own default.
//
// CompletionMemory only manages storage for observed completions. It does not
// change [Backend], [Token], [Completion], or the outcome semantics reported
// by the backend.
//
// takt ships with two built-ins: [HeapMemory] (the implicit default of
// [NewLoop]) and [BoundedMemory] (a single bounded pool of default-sized slabs).
// Custom providers may implement CompletionMemory directly.
//
// Requirements:
//   - when [WithSize] is supplied, CompletionBuf must return at least that
//     many slots. [Loop] limits both the length and capacity passed to
//     [Backend.Poll] to the requested size.
//   - when no size hint is supplied, CompletionBuf must return a non-empty
//     default slab.
//   - live slabs must not overlap: a provider must not hand out aliased storage
//     to two loops (or two live CompletionBuf calls) at the same time.
//
// [Loop.Drain] passes the original slice to Release, including its length
// and capacity. Return it to the same provider exactly once. After Release,
// the caller must stop using the slab and drop any aliases.
type CompletionMemory interface {
	CompletionBuf(opts ...CompletionBufOption) []Completion
	Release(buf []Completion)
}

// CompletionBufOption tunes a single [CompletionMemory.CompletionBuf] call.
type CompletionBufOption interface {
	requestedSize() int
}

type completionBufSize int

func (n completionBufSize) requestedSize() int { return int(n) }

// WithSize requests an explicit completion-slab length. Providers may round
// up to an internal storage boundary; the returned slice still satisfies
// `len >= n`. Panics if n <= 0; omit [WithSize] to request the provider's
// default slab length.
func WithSize(n int) CompletionBufOption {
	if n <= 0 {
		panic("takt: WithSize requires n > 0")
	}
	return completionBufSize(n)
}

// CompletionBufSize returns the last [WithSize] request, or defaultSize when
// no size was requested. A [CompletionMemory] provider can pass zero as the
// default to detect an omitted request.
func CompletionBufSize(defaultSize int, opts ...CompletionBufOption) int {
	if len(opts) == 0 {
		return defaultSize
	}
	return opts[len(opts)-1].requestedSize()
}

// completionSize is the byte size of one Completion entry, fixed at
// compile time on the target architecture.
const completionSize = unsafe.Sizeof(Completion{})

// DefaultCompletionBufBytes is the 512 KiB budget for a default completion slab.
const DefaultCompletionBufBytes = iobuf.BufferSizeGreat

const defaultCompletionBufSize = DefaultCompletionBufBytes / int(completionSize)

type defaultCompletionSlab [defaultCompletionBufSize]Completion

// DefaultCompletionBufSize is the number of [Completion] entries that fit in
// [DefaultCompletionBufBytes] bytes. [HeapMemory] and [BoundedMemory] use this
// default length, as does [SubscriptionLoop] for any stream payload type.
// A custom [CompletionMemory] can supply a different default to [NewLoop].
const DefaultCompletionBufSize = defaultCompletionBufSize

// HeapMemory is the default [CompletionMemory]: a [sync.Pool]-backed cache of
// default-sized typed [Completion] slabs. Slabs of non-default length bypass
// the pool and are freshly allocated each call.
//
// Pass `&takt.HeapMemory{}` (or the address of an existing HeapMemory
// variable) to [WithMemory] so the underlying pool is shared across Loop
// instances. A HeapMemory must not be copied after first use.
type HeapMemory struct {
	pool sync.Pool
}

var _ CompletionMemory = (*HeapMemory)(nil)

// CompletionBuf returns a [Completion] slab of the requested length. The
// default length is [DefaultCompletionBufSize]; only default-sized slabs
// participate in the internal [sync.Pool].
func (h *HeapMemory) CompletionBuf(opts ...CompletionBufOption) []Completion {
	n := CompletionBufSize(DefaultCompletionBufSize, opts...)
	if n == DefaultCompletionBufSize {
		if v := h.pool.Get(); v != nil {
			return v.(*defaultCompletionSlab)[:]
		}
		return new(defaultCompletionSlab)[:]
	}
	return make([]Completion, n)
}

// Release returns the slab to the internal pool when its capacity matches
// [DefaultCompletionBufSize]; non-default slabs are left for the GC to reclaim.
func (h *HeapMemory) Release(buf []Completion) {
	if cap(buf) != DefaultCompletionBufSize {
		return
	}
	full := buf[:cap(buf)]
	clearCompletions(full)
	h.pool.Put((*defaultCompletionSlab)(full))
}

// BoundedMemory is an `iobuf`-backed [CompletionMemory] provider for steady-state
// workloads.
//
// It keeps a single bounded pool of default-sized slabs backed by
// iobuf's lock-free MPMC pool ([iobuf.BoundedPool]). Requests up to
// [DefaultCompletionBufSize] reuse the default slab shape. Pool exhaustion
// allocates an extra default-sized slab; larger requests allocate exact-size
// slabs. [Release] does not retain these overflow slabs. Pool capacity bounds
// retained pooled storage, not total live allocations.
// A BoundedMemory must not be copied after first use.
type BoundedMemory struct {
	poolCapacity int
	initOnce     sync.Once
	pool         boundedPoolState
}

var _ CompletionMemory = (*BoundedMemory)(nil)

type boundedPoolState struct {
	slots  *iobuf.BoundedPool[*defaultCompletionSlab]
	bySlab map[*defaultCompletionSlab]int // read-only after Fill
}

// DefaultPoolCapacity is the default bounded-pool capacity used by
// [BoundedMemory] when [WithPoolCapacity] is not supplied. `iobuf` rounds the
// configured capacity up to the next power of two. The eight default slabs
// share a backing array of approximately 4 MiB.
const DefaultPoolCapacity = 8

// BoundedMemoryOption configures a [BoundedMemory] at construction.
type BoundedMemoryOption interface {
	applyBoundedMemory(*BoundedMemory)
}

type boundedMemoryOptionFunc func(*BoundedMemory)

func (f boundedMemoryOptionFunc) applyBoundedMemory(b *BoundedMemory) { f(b) }

// WithPoolCapacity sets the bounded-pool capacity for [BoundedMemory]'s
// single default-sized slab pool. The capacity is rounded up to the next
// power of two by iobuf. Panics if n < 1.
func WithPoolCapacity(n int) BoundedMemoryOption {
	if n < 1 {
		panic("takt: WithPoolCapacity requires n >= 1")
	}
	return boundedMemoryOptionFunc(func(b *BoundedMemory) { b.poolCapacity = n })
}

// NewBoundedMemory constructs a [BoundedMemory] with the given options.
// The zero value `&BoundedMemory{}` is also valid and equivalent to
// `NewBoundedMemory()`; the single bounded default-slab pool defaults to
// [DefaultPoolCapacity].
func NewBoundedMemory(opts ...BoundedMemoryOption) *BoundedMemory {
	b := &BoundedMemory{}
	for _, o := range opts {
		o.applyBoundedMemory(b)
	}
	return b
}

// CompletionBuf returns a [Completion] slab of length n (defaulting to
// [DefaultCompletionBufSize] when [WithSize] is omitted). Requests up to the
// default size use a pooled default-sized slab when available, otherwise a
// freshly allocated one, sliced back to the requested length. Larger requests
// allocate exact-size overflow slabs.
func (b *BoundedMemory) CompletionBuf(opts ...CompletionBufOption) []Completion {
	n := CompletionBufSize(DefaultCompletionBufSize, opts...)
	if n <= DefaultCompletionBufSize {
		t := b.defaultPool()
		if idx, err := t.slots.Get(); err == nil {
			return t.slots.Value(idx)[:n]
		}
		return new(defaultCompletionSlab)[:n]
	}
	return make([]Completion, n)
}

// Release returns a default-sized slab to the bounded pool when it was
// originally allocated by this BoundedMemory; exact-size overflow slabs are
// dropped.
func (b *BoundedMemory) Release(buf []Completion) {
	if cap(buf) != DefaultCompletionBufSize {
		return
	}
	slab := (*defaultCompletionSlab)(buf[:cap(buf)])
	idx, ok := b.pool.bySlab[slab]
	if !ok {
		return
	}
	clearCompletions(slab[:])
	_ = b.pool.slots.Put(idx)
}

func (b *BoundedMemory) defaultPool() *boundedPoolState {
	t := &b.pool
	b.initOnce.Do(func() {
		capacity := b.poolCapacity
		if capacity < 1 {
			capacity = DefaultPoolCapacity
		}
		pool := iobuf.NewBoundedPool[*defaultCompletionSlab](capacity)
		slabs := make([]defaultCompletionSlab, pool.Cap())
		bySlab := make(map[*defaultCompletionSlab]int, len(slabs))
		next := 0
		pool.Fill(func() *defaultCompletionSlab {
			s := &slabs[next]
			bySlab[s] = next
			next++
			return s
		})
		pool.SetNonblock(true)
		t.slots = pool
		t.bySlab = bySlab
	})
	return t
}

// clearCompletions zeros a recycled slab so stale pointer-bearing Completion
// values cannot be observed by the next consumer (and cannot pin objects
// alive across a pool round-trip).
func clearCompletions(s []Completion) {
	clear(s)
}
