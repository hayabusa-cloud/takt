// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package takt

import (
	"sync"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
)

type errorDispatcher[E any] interface {
	DispatchError(*kont.ErrorContext[E]) (kont.Resumed, bool)
}

// dispatchError applies the same resumption rule to blocking and stepped calls.
func dispatchError[E any](op errorDispatcher[E], ctx *kont.ErrorContext[E]) (kont.Resumed, bool) {
	v, resume := op.DispatchError(ctx)
	return v, resume && !ctx.HasErr
}

func errorAnswer[E, R any](ctx *kont.ErrorContext[E], v kont.Resumed) kont.Either[E, R] {
	if ctx.HasErr {
		return kont.Left[E, R](ctx.Err)
	}
	return resultOrZero[kont.Either[E, R]](v)
}

// A handler can stop with a nil answer. Keep the decision and the original
// answer together until kont has discarded the continuation.
type errorRun struct {
	ctx     kont.Erased // *kont.ErrorContext[E] after the first matching operation
	answer  kont.Resumed
	stopped bool
}

var errorRuns = sync.Pool{New: func() any { return new(errorRun) }}

func (r *errorRun) release() {
	// A custom operation can retain its context. Only reuse the private record.
	*r = errorRun{}
	errorRuns.Put(r)
}

type dispatcherErrorHandler[D Dispatcher[D], E any] struct {
	d D
	*errorRun
}

func newErrorHandler[E any, D Dispatcher[D]](d D) dispatcherErrorHandler[D, E] {
	return dispatcherErrorHandler[D, E]{d, errorRuns.Get().(*errorRun)}
}

func (h dispatcherErrorHandler[D, E]) context() *kont.ErrorContext[E] {
	return h.ctx.(*kont.ErrorContext[E])
}

func (h dispatcherErrorHandler[D, E]) Dispatch(op kont.Operation) (kont.Resumed, bool) {
	eop, ok := op.(errorDispatcher[E])
	if !ok {
		return dispatchWait(h.d, op), true
	}
	if h.ctx == nil {
		h.ctx = new(kont.ErrorContext[E])
	}
	v, resume := dispatchError(eop, h.context())
	if resume {
		return v, true
	}
	h.answer, h.stopped = v, true
	return nil, false
}

// ExecError runs a [kont.Eff] computation with error handling.
// A normal return produces Right. A matching [kont.Throw] produces Left.
//
// As in [kont.RunError], a body that bypasses its continuation can return
// a final [kont.Either] directly or nil for Right of the zero value of R.
// A custom DispatchError can finish with (answer, false), where answer is
// a [kont.Either] or nil for Left of the zero value of E. A raised error
// takes precedence over both the reply and the decision to resume.
//
// Matching operations handled by this run share one [kont.ErrorContext].
// The runner leaves it as the operation set it. [kont.CatchError] runs
// its body and recovery under separate error-only handlers. Handle other
// effects inside those computations. They cannot reach the outer dispatcher.
func ExecError[E any, D Dispatcher[D], R any](d D, m kont.Eff[R]) kont.Either[E, R] {
	// A Shift body can inspect its continuation's answer, so wrap it here.
	body := func(k func(kont.Resumed) kont.Resumed) kont.Resumed {
		return m(func(r R) kont.Resumed { return k(kont.Right[E](r)) })
	}
	h := newErrorHandler[E](d)
	defer h.release()
	answer := kont.Handle(body, h)
	if h.stopped {
		return errorAnswer[E, R](h.context(), h.answer)
	}
	if answer == nil {
		var zero R
		return kont.Right[E](zero)
	}
	return answer.(kont.Either[E, R])
}

// ExecErrorExpr is the [kont.Expr] form of [ExecError].
// It waits on [iox.ErrWouldBlock] via adaptive backoff.
func ExecErrorExpr[E any, D Dispatcher[D], R any](d D, m kont.Expr[R]) kont.Either[E, R] {
	if isReturnFrame(m.Frame) {
		return kont.Right[E](m.Value)
	}
	h := newErrorHandler[E](d)
	defer h.release()
	r := kont.HandleExpr(m, h)
	if h.stopped {
		return errorAnswer[E, R](h.context(), h.answer)
	}
	return kont.Right[E](r)
}

func isReturnFrame(frame kont.Frame) bool {
	switch frame.(type) {
	case kont.ReturnFrame, *kont.ReturnFrame:
		return true
	}
	return false
}

// rightFrame wraps a normal return and preserves kont's terminal nil-to-zero rule.
type rightFrame[E, R any] struct{ kont.ReturnFrame }

func (rightFrame[E, R]) Unwind(value kont.Erased) (kont.Erased, kont.Frame) {
	return kont.Right[E](resultOrZero[R](value)), kont.ReturnFrame{}
}

func resultOrZero[R any](value kont.Erased) R {
	var result R
	if value != nil {
		result = value.(R)
	}
	return result
}

// StepError returns (Right(result), nil) on completion. At the first operation,
// including a matching [kont.Throw], it returns (zero, suspension).
// Use [AdvanceError] to handle the operation.
func StepError[E, R any](m kont.Expr[R]) (kont.Either[E, R], *kont.Suspension[kont.Either[E, R]]) {
	if isReturnFrame(m.Frame) {
		return kont.Right[E](m.Value), nil
	}
	// Preserve the first frame's input. A direct Resume must still deliver Right.
	first := kont.AcquireThenFrame()
	first.Second = kont.Expr[kont.Erased]{Value: m.Value, Frame: m.Frame}
	first.Next = rightFrame[E, R]{}
	return kont.StepExpr(kont.ExprSuspend[kont.Either[E, R]](first))
}

// AdvanceError dispatches the suspended operation. Each matching error
// operation receives a fresh [kont.ErrorContext].
// A matching Throw or a terminal DispatchError answer discards the suspension
// and returns the result described by [ExecError]. For dispatcher operations,
// a nil dispatch error and [iox.ErrMore] resume the suspension.
// [iox.ErrWouldBlock] and ordinary failure return it unchanged.
// Wrapped errors follow [iox.Classify].
func AdvanceError[E any, D Dispatcher[D], R any](d D, susp *kont.Suspension[kont.Either[E, R]]) (kont.Either[E, R], *kont.Suspension[kont.Either[E, R]], error) {
	op := susp.Op()
	if eop, ok := op.(errorDispatcher[E]); ok {
		var ctx kont.ErrorContext[E]
		v, resume := dispatchError(eop, &ctx)
		if resume {
			result, next := susp.Resume(v)
			return result, next, nil
		}
		susp.Discard()
		return errorAnswer[E, R](&ctx, v), nil, nil
	}
	v, err := d.Dispatch(op)
	if iox.IsProgress(err) {
		result, next := susp.Resume(v)
		return result, next, err
	}
	var zero kont.Either[E, R]
	return zero, susp, err
}
