// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package takt_test

import (
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
)

type errorExit struct {
	kont.Phantom[error]
	value  kont.Resumed
	resume bool
	raise  bool
}

func (op errorExit) DispatchError(ctx *kont.ErrorContext[string]) (kont.Resumed, bool) {
	if op.raise {
		ctx.Err, ctx.HasErr = "raised", true
	}
	return op.value, op.resume
}

func TestErrorRunnersHonorDispatchExit(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   errorExit
		want kont.Either[string, int]
	}{
		{"nil reply", errorExit{resume: true}, kont.Right[string](42)},
		{"nil exit", errorExit{}, kont.Left[string, int]("")},
		{"left", errorExit{value: kont.Left[string, int]("stop")}, kont.Left[string, int]("stop")},
		{"right", errorExit{value: kont.Right[string](7)}, kont.Right[string](7)},
		{"raised", errorExit{value: kont.Right[string](7), raise: true}, kont.Left[string, int]("raised")},
		{"raised with resume", errorExit{value: 99, resume: true, raise: true}, kont.Left[string, int]("raised")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &testDispatcher{}
			after := func(error) int {
				if !tc.op.resume || tc.op.raise {
					t.Error("resumed after a terminal answer")
				}
				return 42
			}
			m := kont.Map(kont.Perform(tc.op), after)
			expr := func() kont.Expr[int] { return kont.ExprMap(kont.ExprPerform(tc.op), after) }
			if got := takt.ExecError[string](d, m); got != tc.want {
				t.Errorf("ExecError = %v, want %v", got, tc.want)
			}
			if got := takt.ExecErrorExpr[string](d, expr()); got != tc.want {
				t.Errorf("ExecErrorExpr = %v, want %v", got, tc.want)
			}
			_, pending := takt.StepError[string](expr())
			if pending == nil {
				t.Fatal("StepError skipped the operation")
			}
			got, next, err := takt.AdvanceError(d, pending)
			if got != tc.want || next != nil || err != nil {
				t.Errorf("AdvanceError = (%v, %v, %v), want (%v, nil, nil)", got, next, err, tc.want)
			}
			if _, _, ok := pending.TryResume(nil); ok {
				t.Error("AdvanceError left the suspension live")
			}
		})
	}
}

func TestExecErrorDirectAnswer(t *testing.T) {
	d := &testDispatcher{value: 42}
	for _, tc := range []struct {
		name   string
		answer kont.Resumed
	}{
		{"bare nil", nil},
		{"explicit answer", kont.Right[string](7)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := kont.Suspend(func(func(int) kont.Resumed) kont.Resumed { return tc.answer })
			want := kont.RunError[string](body)
			if got := takt.ExecError[string](d, body); got != want {
				t.Errorf("direct answer = %v, want %v", got, want)
			}
			if got := takt.ExecError[string](d, kont.Then(kont.Perform(echoOp{}), body)); got != want {
				t.Errorf("answer after dispatch = %v, want %v", got, want)
			}
		})
	}
}

func TestExecErrorSuccess(t *testing.T) {
	d := &testDispatcher{value: 42}
	m := kont.Bind(kont.Perform(echoOp{}), func(n int) kont.Eff[int] {
		return kont.Pure(n + 1)
	})
	result := takt.ExecError[string](d, m)
	if !result.IsRight() {
		t.Fatal("expected Right")
	}
	rv, _ := result.GetRight()
	if rv != 43 {
		t.Fatalf("got %d, want 43", rv)
	}
}

func TestExecErrorThrow(t *testing.T) {
	d := &testDispatcher{value: 42}
	m := kont.Bind(kont.Perform(echoOp{}), func(n int) kont.Eff[int] {
		return kont.ThrowError[string, int]("boom")
	})
	result := takt.ExecError[string](d, m)
	if !result.IsLeft() {
		t.Fatal("expected Left")
	}
	errVal, _ := result.GetLeft()
	if errVal != "boom" {
		t.Fatalf("got %q, want %q", errVal, "boom")
	}
}

func TestExecErrorCatchRecovery(t *testing.T) {
	d := &testDispatcher{value: 10}
	m := kont.Bind(
		kont.CatchError(
			kont.ThrowError[string, string]("fail"),
			func(e string) kont.Eff[string] {
				return kont.Pure("recovered: " + e)
			},
		),
		func(s string) kont.Eff[string] {
			return kont.Bind(kont.Perform(echoOp{}), func(n int) kont.Eff[string] {
				return kont.Pure(s)
			})
		},
	)
	result := takt.ExecError[string](d, m)
	if !result.IsRight() {
		t.Fatal("expected Right")
	}
	rv, _ := result.GetRight()
	if rv != "recovered: fail" {
		t.Fatalf("got %q, want %q", rv, "recovered: fail")
	}
}

func TestExecErrorExprSuccess(t *testing.T) {
	d := &testDispatcher{value: 42}
	m := kont.ExprBind(kont.ExprPerform(echoOp{}), func(n int) kont.Expr[int] {
		return kont.ExprReturn[int](n + 1)
	})
	result := takt.ExecErrorExpr[string](d, m)
	if !result.IsRight() {
		t.Fatal("expected Right")
	}
	rv, _ := result.GetRight()
	if rv != 43 {
		t.Fatalf("got %d, want 43", rv)
	}
}

func TestErrorExprPreservesFirstFrameInput(t *testing.T) {
	m := kont.Expr[int]{Value: 41, Frame: &kont.MapFrame[any, any]{
		F:    func(v any) any { return v.(int) + 1 },
		Next: kont.ReturnFrame{},
	}}
	t.Run("blocking", func(t *testing.T) {
		r := takt.ExecErrorExpr[string](&testDispatcher{}, m)
		if got, ok := r.GetRight(); !ok || got != 42 {
			t.Fatalf("got %v, want Right(42)", r)
		}
	})
	t.Run("stepping", func(t *testing.T) {
		r, susp := takt.StepError[string](m)
		if got, ok := r.GetRight(); !ok || got != 42 || susp != nil {
			t.Fatalf("got %v, %v, want Right(42), nil", r, susp)
		}
	})
}

func TestErrorRunnersNilResult(t *testing.T) {
	t.Run("interface", func(t *testing.T) { checkErrorResult[any](t, nil) })
	t.Run("error", func(t *testing.T) { checkErrorResult[error](t, nil) })
	t.Run("pointer", func(t *testing.T) { checkErrorResult[*int](t, nil) })
	t.Run("typed-nil-interface", func(t *testing.T) {
		checkErrorResult[any](t, (*int)(nil))
	})
}

func checkErrorResult[R comparable](t *testing.T, want R) {
	t.Helper()
	t.Run("closure", func(t *testing.T) {
		m := kont.Then(kont.Perform(echoOp{}), kont.Pure(want))
		result := takt.ExecError[string](&testDispatcher{value: 42}, m)
		if got, ok := result.GetRight(); !ok || got != want {
			t.Fatalf("got (%v, %v), want Right(%v)", got, ok, want)
		}
	})
	// Force both runners through an effect. A typed nil must retain its dynamic type.
	expr := kont.ExprThen(kont.ExprPerform(echoOp{}), kont.ExprReturn(want))
	t.Run("blocking", func(t *testing.T) {
		result := takt.ExecErrorExpr[string](&testDispatcher{value: 42}, expr)
		if got, ok := result.GetRight(); !ok || got != want {
			t.Fatalf("got (%v, %v), want Right(%v)", got, ok, want)
		}
	})
	t.Run("stepping", func(t *testing.T) {
		_, susp := takt.StepError[string](expr)
		if susp == nil {
			t.Fatal("expected effect suspension")
		}
		defer susp.Discard()
		result, next, err := takt.AdvanceError[string](&testDispatcher{value: 42}, susp)
		if next != nil {
			next.Discard()
			t.Fatal("unexpected successor suspension")
		}
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := result.GetRight(); !ok || got != want {
			t.Fatalf("got (%v, %v), want Right(%v)", got, ok, want)
		}
	})
}

func TestExecErrorExprThrow(t *testing.T) {
	d := &testDispatcher{value: 42}
	m := kont.ExprBind(kont.ExprPerform(echoOp{}), func(n int) kont.Expr[int] {
		return kont.ExprThrowError[string, int]("expr-boom")
	})
	result := takt.ExecErrorExpr[string](d, m)
	if !result.IsLeft() {
		t.Fatal("expected Left")
	}
	errVal, _ := result.GetLeft()
	if errVal != "expr-boom" {
		t.Fatalf("got %q, want %q", errVal, "expr-boom")
	}
}

func TestErrorExprPure(t *testing.T) {
	d := &testDispatcher{}
	for _, frame := range []kont.Frame{kont.ReturnFrame{}, &kont.ReturnFrame{}} {
		m := kont.Expr[int]{Value: 42, Frame: frame}
		if got := takt.ExecErrorExpr[string](d, m); got != kont.Right[string](42) {
			t.Fatalf("%T: ExecErrorExpr = %v, want Right(42)", frame, got)
		}
		result, susp := takt.StepError[string](m)
		if result != kont.Right[string](42) || susp != nil {
			t.Fatalf("%T: StepError = (%v, %v), want (Right(42), nil)", frame, result, susp)
		}
	}
}

func TestErrorExprDistinguishesDataFromAnswer(t *testing.T) {
	d := &testDispatcher{value: 42}
	payload := kont.Left[string, any]("payload")
	want := kont.Right[string, any](payload)
	m := kont.ExprMap(kont.ExprPerform(echoOp{}), func(int) any { return payload })
	if got := takt.ExecErrorExpr[string](d, m); got != want {
		t.Fatalf("normal return = %v, want %v", got, want)
	}
	_, pending := takt.StepError[string](m)
	if pending == nil {
		t.Fatal("StepError skipped the operation")
	}
	if got, next := pending.Resume(42); got != want || next != nil {
		t.Fatalf("direct resume = (%v, %v), want (%v, nil)", got, next, want)
	}

	for _, answer := range []kont.Either[string, any]{
		payload, want, kont.Right[string, any](nil), kont.Right[string, any]((*int)(nil)),
	} {
		exit := kont.ExprMap(kont.ExprPerform(errorExit{value: answer}), func(error) any {
			t.Fatal("resumed after a terminal answer")
			return nil
		})
		if got := takt.ExecErrorExpr[string](d, exit); got != answer {
			t.Fatalf("handler exit = %#v, want %#v", got, answer)
		}
	}
}

func TestExecErrorShiftSeesRight(t *testing.T) {
	body := kont.Shift(func(k func(int) kont.Resumed) kont.Resumed {
		if got := k(41); got != kont.Right[string](41) {
			t.Fatalf("continuation = %v, want Right(41)", got)
		}
		return kont.Right[string](42)
	})
	m := kont.Then(kont.Perform(echoOp{}), body)
	if got := takt.ExecError[string](&testDispatcher{}, m); got != kont.Right[string](42) {
		t.Fatalf("ExecError = %v, want Right(42)", got)
	}
}

func TestExecErrorExprConsumesReifiedInvocation(t *testing.T) {
	m := takt.Reify(kont.Then(kont.Perform(echoOp{}), kont.ThrowError[string, int]("stop")))
	if got := takt.ExecErrorExpr[string](&testDispatcher{}, m); got != kont.Left[string, int]("stop") {
		t.Fatalf("ExecErrorExpr = %v, want Left(stop)", got)
	}
	defer func() {
		if recover() == nil {
			t.Error("stepping a copy exposed the same operation twice")
		}
	}()
	takt.Step(m)
}

func TestAdvanceErrorDispatcherNil(t *testing.T) {
	m := kont.ExprPerform(echoOp{})
	_, susp := takt.StepError[string](m)
	if susp == nil {
		t.Fatal("expected suspension")
	}

	d := &testDispatcher{value: 99}
	result, next, err := takt.AdvanceError[string](d, susp)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if next != nil {
		t.Fatal("expected nil suspension")
	}
	if !result.IsRight() {
		t.Fatal("expected Right")
	}
	rv, _ := result.GetRight()
	if rv != 99 {
		t.Fatalf("got %d, want 99", rv)
	}
}

func TestAdvanceErrorDispatcherErrMore(t *testing.T) {
	m := kont.ExprPerform(echoOp{})
	_, susp := takt.StepError[string](m)
	if susp == nil {
		t.Fatal("expected suspension")
	}

	d := &errMoreDispatcher{value: 77}
	result, next, err := takt.AdvanceError[string](d, susp)
	if !iox.IsMore(err) {
		t.Fatalf("expected ErrMore, got %v", err)
	}
	if next != nil {
		t.Fatal("expected nil suspension")
	}
	if !result.IsRight() {
		t.Fatal("expected Right")
	}
	rv, _ := result.GetRight()
	if rv != 77 {
		t.Fatalf("got %d, want 77", rv)
	}
}

func TestAdvanceErrorThrow(t *testing.T) {
	m := kont.ExprThrowError[string, int]("thrown")
	_, susp := takt.StepError[string](m)
	if susp == nil {
		t.Fatal("expected suspension")
	}

	d := &testDispatcher{value: 42}
	result, next, err := takt.AdvanceError[string](d, susp)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if next != nil {
		t.Fatal("expected nil suspension after throw")
	}
	if !result.IsLeft() {
		t.Fatal("expected Left")
	}
	errVal, _ := result.GetLeft()
	if errVal != "thrown" {
		t.Fatalf("got %q, want %q", errVal, "thrown")
	}
}

func TestAdvanceErrorWouldBlock(t *testing.T) {
	m := kont.ExprPerform(echoOp{})
	_, susp := takt.StepError[string](m)
	if susp == nil {
		t.Fatal("expected suspension")
	}
	defer susp.Discard()

	d := &wouldBlockDispatcher{value: 42, blocksN: 100}
	_, retrySusp, err := takt.AdvanceError[string](d, susp)
	if !iox.IsWouldBlock(err) {
		t.Fatalf("expected ErrWouldBlock, got %v", err)
	}
	if retrySusp != susp {
		t.Fatal("suspension should be returned unconsumed on WouldBlock")
	}
}

func TestAdvanceErrorFailure(t *testing.T) {
	m := kont.ExprPerform(echoOp{})
	_, susp := takt.StepError[string](m)
	if susp == nil {
		t.Fatal("expected suspension")
	}
	defer susp.Discard()

	d := &failDispatcher{}
	_, retrySusp, err := takt.AdvanceError[string](d, susp)
	if err == nil {
		t.Fatal("expected error on failure")
	}
	if retrySusp != susp {
		t.Fatal("suspension should be returned unconsumed on failure")
	}
}

func TestCombinedDispatcherErrorChain(t *testing.T) {
	// Multi-step: dispatcher effect → error throw → catch recovery
	d := &testDispatcher{value: 42}
	m := kont.Bind(kont.Perform(echoOp{}), func(n int) kont.Eff[int] {
		return kont.CatchError(
			kont.ThrowError[string, int]("oops"),
			func(e string) kont.Eff[int] {
				return kont.Pure(n + 100)
			},
		)
	})
	result := takt.ExecError[string](d, m)
	if !result.IsRight() {
		t.Fatal("expected Right")
	}
	rv, _ := result.GetRight()
	if rv != 142 {
		t.Fatalf("got %d, want 142", rv)
	}
}

func TestAdvanceErrorCatchStepping(t *testing.T) {
	// Stepping through Catch that succeeds
	body := kont.Pure[string]("ok")
	caught := kont.CatchError[string](body, func(e string) kont.Eff[string] {
		return kont.Pure("caught: " + e)
	})
	protocol := takt.Reify(caught)

	result, susp := takt.StepError[string, string](protocol)
	if susp == nil {
		t.Fatalf("expected suspension for Catch, got result %v", result)
	}

	d := &testDispatcher{value: 42}
	for susp != nil {
		var err error
		result, susp, err = takt.AdvanceError[string](d, susp)
		if err != nil {
			t.Fatalf("AdvanceError error: %v", err)
		}
	}
	if !result.IsRight() {
		t.Fatal("expected Right")
	}
	rv, _ := result.GetRight()
	if rv != "ok" {
		t.Fatalf("got %q, want %q", rv, "ok")
	}
}

func TestExecErrorWaitsPastWouldBlock(t *testing.T) {
	d := &wouldBlockDispatcher{value: 42, blocksN: 3}
	m := kont.Perform(echoOp{})
	result := takt.ExecError[string](d, m)
	if !result.IsRight() {
		t.Fatal("expected Right")
	}
	rv, _ := result.GetRight()
	if rv != 42 {
		t.Fatalf("got %d, want 42", rv)
	}
}

func TestExecErrorFailurePanics(t *testing.T) {
	d := &failDispatcher{}
	m := kont.Perform(echoOp{})
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected panic on failure")
		}
	}()
	takt.ExecError[string](d, m)
}

type contextOp struct {
	kont.Phantom[int]
	dispatch func(*kont.ErrorContext[string]) (kont.Resumed, bool)
}

func (op contextOp) DispatchError(ctx *kont.ErrorContext[string]) (kont.Resumed, bool) {
	return op.dispatch(ctx)
}

func TestErrorAnswerPreservesContext(t *testing.T) {
	t.Parallel()
	d := &testDispatcher{}
	for _, answer := range []kont.Resumed{nil, kont.Left[string, int]("stop")} {
		var observed *kont.ErrorContext[string]
		op := contextOp{dispatch: func(ctx *kont.ErrorContext[string]) (kont.Resumed, bool) {
			observed = ctx
			return answer, false
		}}
		want := kont.RunErrorExpr[string](kont.ExprPerform(op))
		check := func(name string, got kont.Either[string, int]) {
			t.Helper()
			if got != want || observed == nil || *observed != (kont.ErrorContext[string]{}) {
				t.Errorf("%s returned %v with context %+v, want %v and a clear context", name, got, observed, want)
			}
		}
		observed = nil
		check("ExecError", takt.ExecError[string](d, kont.Perform(op)))
		observed = nil
		check("ExecErrorExpr", takt.ExecErrorExpr[string](d, kont.ExprPerform(op)))
	}
}

func TestExecErrorCatchContexts(t *testing.T) {
	t.Parallel()
	var seen []*kont.ErrorContext[string]
	observe := kont.Perform(contextOp{dispatch: func(ctx *kont.ErrorContext[string]) (kont.Resumed, bool) {
		seen = append(seen, ctx)
		return 1, true
	}})
	body := kont.Then(observe, kont.ThrowError[string, int]("recover"))
	caught := kont.CatchError(body, func(string) kont.Eff[int] { return observe })
	m := kont.Then(observe, kont.Then(caught, observe))
	if got := takt.ExecError[string](&testDispatcher{}, m); got != kont.Right[string](1) || len(seen) != 4 {
		t.Fatalf("got %v and %d observations, want Right(1) and 4", got, len(seen))
	}
	before, inside, recovery, after := seen[0], seen[1], seen[2], seen[3]
	if before != after {
		t.Error("outer context changed across CatchError")
	}
	if inside == before || recovery == before || inside == recovery {
		t.Error("outer run, catch body and recovery must have distinct contexts")
	}
}

func TestErrorContextLifetime(t *testing.T) {
	t.Parallel()
	d := &testDispatcher{}
	var observed *kont.ErrorContext[string]
	first := contextOp{dispatch: func(ctx *kont.ErrorContext[string]) (kont.Resumed, bool) {
		if ctx == observed || ctx.HasErr || ctx.Err != "" {
			t.Fatal("expected a fresh context for each run")
		}
		observed = ctx
		return 1, true
	}}
	last := contextOp{dispatch: func(ctx *kont.ErrorContext[string]) (kont.Resumed, bool) {
		if ctx != observed {
			t.Fatal("matching operations in one run must share a context")
		}
		inner := takt.ExecError[int](d, kont.ThrowError[int, int](7))
		if inner != kont.Left[int, int](7) {
			t.Fatalf("nested run = %v, want Left(7)", inner)
		}
		return kont.Right[string](42), false
	}}
	m := kont.ExprThen(kont.ExprPerform(first), kont.ExprPerform(last))
	for range 2 {
		if got := takt.ExecErrorExpr[string](d, m); got != kont.Right[string](42) {
			t.Fatalf("outer run = %v, want Right(42)", got)
		}
	}
	if got := takt.ExecError[string](d, kont.Then(kont.Perform(first), kont.Perform(last))); got != kont.Right[string](42) {
		t.Fatalf("closure = %v, want Right(42)", got)
	}

	// Each manual dispatch must satisfy first's fresh-context check.
	op := kont.ExprPerform(first)
	_, pending := takt.StepError[string](kont.ExprThen(op, op))
	_, next, err := takt.AdvanceError(d, pending)
	if err != nil || next == nil {
		t.Fatalf("first dispatch = (%v, %v), want another operation", next, err)
	}
	result, next, err := takt.AdvanceError(d, next)
	if err != nil || next != nil || result != kont.Right[string](1) {
		t.Fatalf("second dispatch = (%v, %v, %v), want (Right(1), nil, nil)", result, next, err)
	}
}
