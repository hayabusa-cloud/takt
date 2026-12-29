// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package takt

import (
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
)

type pending[R any] struct {
	susp     *kont.Suspension[R]
	reply    int // batch position; consumed before the completion slab is reused
	deferred bool
}

// Loop owns a bounded set of affine computation lineages. Admission reserves
// local capacity; Poll offers queued operations to the backend. A successor
// reuses its predecessor's record. Native requests and backing storage remain
// the backend binding's responsibility, including after Drain or failure.
//
// All access to one Loop must be serialized. State-changing calls must also be
// non-reentrant, including callbacks reached during evaluation or resumption.
// A Loop must not be copied after construction. Panics through callbacks are
// outside the runner's abort contract. Replies must remain valid through batch
// accounting and failure; discarded values require an admitted disposition.
type Loop[B Backend[B], R any] struct {
	backend            B
	memory             CompletionMemory
	pending            table[Token, pending[R]]
	admission, replies queue
	fresh              int
	slab               []Completion // original slice for CompletionMemory.Release
	maxCompletions     int
	results            []R
	fatal              error
}

// NewLoop provisions capacity computation records. Capacity must be positive.
// [WithMaxCompletions] independently bounds offers, observations and resumptions
// per Poll. [WithMemory] selects the cold completion-slab provider. Construction
// provisions all bookkeeping; arbitrary programs and backends can still allocate.
func NewLoop[B Backend[B], R any](b B, capacity int, opts ...Option) *Loop[B, R] {
	if capacity <= 0 {
		panic("takt: capacity must be positive")
	}
	cfg := resolveLoopConfig(opts)
	slab, limit := newCompletionBuf(cfg.memory, cfg.maxCompletions)
	// Each reply consumes one live token and one observation before any
	// successor can be offered. Stale observations still use the full window.
	replyLimit := min(capacity, limit)
	return &Loop[B, R]{
		backend:        b,
		memory:         cfg.memory,
		pending:        newTable[Token, pending[R]](capacity),
		admission:      newQueue(capacity),
		replies:        newQueue(replyLimit),
		slab:           slab,
		maxCompletions: limit,
		results:        make([]R, 0, replyLimit),
	}
}

func newCompletionBuf(mem CompletionMemory, maxCompletions int) ([]Completion, int) {
	if maxCompletions > 0 {
		buf := mem.CompletionBuf(WithSize(maxCompletions))
		if len(buf) < maxCompletions {
			panic("takt: CompletionMemory returned short completion buffer")
		}
		return buf, maxCompletions
	}
	buf := mem.CompletionBuf()
	if len(buf) == 0 {
		panic("takt: CompletionMemory returned empty default completion buffer")
	}
	return buf, len(buf)
}

// SubmitExpr reserves before evaluating m. Local capacity refusal returns
// iox.ErrWouldBlock without executing a program prefix. A suspended result is
// queued locally; backend acceptance occurs in a later Poll.
func (l *Loop[B, R]) SubmitExpr(m kont.Expr[R]) (R, bool, error) {
	var zero R
	if l.fatal != nil {
		return zero, false, l.fatal
	}
	i := l.pending.reserve()
	if i == -1 {
		return zero, false, iox.ErrWouldBlock
	}
	result, susp := kont.StepExpr(m)
	return result, l.finishSubmit(i, susp), nil
}

// Submit reserves capacity before stepping m, so refusal executes no prefix.
func (l *Loop[B, R]) Submit(m kont.Eff[R]) (R, bool, error) {
	var zero R
	if l.fatal != nil {
		return zero, false, l.fatal
	}
	i := l.pending.reserve()
	if i == -1 {
		return zero, false, iox.ErrWouldBlock
	}
	result, susp := kont.Step(m)
	return result, l.finishSubmit(i, susp), nil
}

func (l *Loop[B, R]) finishSubmit(i int, susp *kont.Suspension[R]) bool {
	if susp == nil {
		l.pending.release(i)
		return true
	}
	l.enqueue(i, susp, false)
	return false
}

// SubmitSuspension transfers a reached suspension on nil. Any returned error
// leaves it unconsumed and owned by the caller. susp must be non-nil and unused.
func (l *Loop[B, R]) SubmitSuspension(susp *kont.Suspension[R]) error {
	if l.fatal != nil {
		return l.fatal
	}
	i := l.pending.reserve()
	if i == -1 {
		return iox.ErrWouldBlock
	}
	l.enqueue(i, susp, false)
	return nil
}

func (l *Loop[B, R]) enqueue(i int, susp *kont.Suspension[R], deferred bool) {
	l.pending.entries[i].value = pending[R]{susp: susp, deferred: deferred}
	l.admission.push(i)
	if !deferred {
		l.fresh++
	}
}

// Ready reports fresh admissions or retained replies while the loop is healthy.
// A stored failure makes it false even while an earlier reply resumes.
// Deferred retries alone keep the loop pending. The backend decides which offers
// it accepts. External drivers supply readiness wakes or retry deadlines before parking.
func (l *Loop[B, R]) Ready() bool {
	return l.fatal == nil && (l.fresh > 0 || l.replies.size > 0)
}

// Poll runs one bounded driver round: offer a FIFO snapshot, service the backend,
// account the whole batch, then resume replies in observation order. Successors
// are offered in later rounds. Each explicit call permits bounded deferred retries.
// WouldBlock preserves the reached suspension; completion-level WouldBlock also
// requires that the old request retired with no reply or hidden partial progress.
// More is unsupported by this one-shot runner.
//
// Replies before a fatal observation may resume under the binding's stable-reply
// and abort premises; their successors are discarded. The scalar abort profile
// disposes the remaining batch. Resource-producing bindings must separately own
// every undelivered result. Results already completed precede the stored error.
//
// A healthy round that resumes work without finishing a computation returns
// a non-nil empty slice. An idle round returns nil. The returned slice has
// capacity equal to its length. Copy results before the next Poll, Run or
// Drain, which clears the borrowed entries.
func (l *Loop[B, R]) Poll() ([]R, error) {
	clear(l.results)
	n, resumed := l.step(l.results[:cap(l.results)])
	l.results = l.results[:n]
	if n == 0 && (!resumed || l.fatal != nil) {
		return nil, l.fatal
	}
	return l.results[:n:n], nil
}

// step writes completed results to dst and reports how many it wrote and
// whether any suspension resumed. Poll reserves one slot per possible reply.
// Run reserves one per pending computation. A fatal round leaves none pending.
func (l *Loop[B, R]) step(dst []R) (int, bool) {
	if l.fatal != nil {
		return 0, false
	}
	for range min(l.admission.size, l.maxCompletions) {
		i := l.admission.pop()
		p := &l.pending.entries[i].value
		if !p.deferred {
			l.fresh--
		}
		token, err := l.backend.Submit(p.susp.Op())
		if iox.IsWouldBlock(err) {
			p.deferred = true
			l.admission.push(i)
			continue
		}
		if err != nil {
			l.poison(err)
			return 0, false
		}
		if !l.pending.insert(i, token, uint64(token)) {
			l.poison(ErrLiveTokenReuse)
			return 0, false
		}
	}
	completions := l.slab[:l.maxCompletions:l.maxCompletions]
	n, err := l.backend.Poll(completions)
	if n > 0 {
		defer clearCompletions(completions[:n])
	}
	if err != nil && !iox.IsWouldBlock(err) {
		l.poison(err)
		return 0, false
	}
	for j := range n {
		c := &completions[j]
		// Every fetched entry has the binding's disposal, including a fatal suffix.
		if l.fatal != nil {
			continue
		}
		i := l.pending.remove(c.Token, uint64(c.Token))
		if i == -1 {
			continue
		}
		p := &l.pending.entries[i].value
		switch iox.Classify(c.Err) {
		case iox.OutcomeWouldBlock:
			l.enqueue(i, p.susp, true)
		case iox.OutcomeMore:
			l.fatal = ErrUnsupportedMultishot
		default:
			p.reply = j
			l.replies.push(i)
		}
	}
	written := 0
	resumed := l.replies.size > 0
	for range l.replies.size {
		i := l.replies.pop()
		p := &l.pending.entries[i].value
		result, next := p.susp.Resume(completions[p.reply].ResumeValue())
		p.susp = nil
		p.reply = 0
		if next == nil {
			dst[written] = result
			written++
			l.pending.release(i)
		} else if l.fatal != nil {
			next.Discard()
			l.pending.release(i)
		} else {
			l.enqueue(i, next, false)
		}
	}
	if l.fatal != nil {
		l.discard()
	}
	return written, resumed
}

func (l *Loop[B, R]) poison(err error) {
	if l.fatal == nil {
		l.fatal = err
	}
	l.discard()
}

func (l *Loop[B, R]) discard() int {
	n := l.pending.count
	for i := range l.pending.entries {
		if l.pending.entries[i].used {
			if s := l.pending.entries[i].value.susp; s != nil {
				s.Discard()
			}
			l.pending.release(i)
		}
	}
	for i := range l.pending.buckets {
		l.pending.buckets[i] = -1
	}
	l.admission.size = 0
	l.replies.size = 0
	l.fresh = 0
	return n
}

// Pending counts local lineages, including queued and deferred work.
// Zero does not establish native settlement or safe backing-storage release.
func (l *Loop[B, R]) Pending() int { return l.pending.count }

// Failed returns the first terminal runner error, preserved by later calls.
func (l *Loop[B, R]) Failed() error { return l.fatal }

// Drain abandons every owned capture once under the binding's abort contract.
// It releases the completion slab once and costs O(capacity). The native owner
// must continue servicing outstanding requests and resource uses.
func (l *Loop[B, R]) Drain() int {
	if l.fatal == nil {
		l.fatal = ErrDisposed
	}
	n := l.discard()
	if l.slab != nil {
		l.memory.Release(l.slab)
		l.slab = nil
		l.memory = nil
	}
	clear(l.results)
	l.results = nil
	return n
}

// Run collects pending results into a caller-owned allocating slice. It uses
// adaptive backoff as a retry timer. Fresh local work prevents parking; mere
// refusal or rearming does not reset backoff. It is not a native cleanup driver.
func (l *Loop[B, R]) Run() ([]R, error) {
	clear(l.results)
	l.results = l.results[:0]
	if l.Pending() == 0 {
		return nil, l.fatal
	}
	all := make([]R, l.Pending())
	written := 0
	var bo iox.Backoff
	for {
		n, resumed := l.step(all[written:])
		written += n
		if l.Pending() == 0 {
			return all[:written], l.fatal
		}
		if resumed {
			bo.Reset()
		} else if !l.Ready() {
			bo.Wait()
		}
	}
}
