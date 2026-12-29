// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package takt_test

import (
	"errors"
	"testing"

	"code.hybscloud.com/cove/step"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
)

var _ takt.SuspensionLike[step.View[string, int], int] = step.View[string, int]{}

func TestStepPure(t *testing.T) {
	m := kont.ExprReturn[int](42)
	result, susp := takt.Step[int](m)
	if susp != nil {
		t.Fatal("expected nil suspension for pure computation")
	}
	if result != 42 {
		t.Fatalf("got %d, want 42", result)
	}
}

func TestStepEffectful(t *testing.T) {
	m := kont.ExprPerform(echoOp{})
	result, susp := takt.Step[int](m)
	if susp == nil {
		t.Fatal("expected suspension for effectful computation")
	}
	defer susp.Discard()
	if result != 0 {
		t.Fatalf("got %d, want 0 (zero value)", result)
	}
	if _, ok := susp.Op().(echoOp); !ok {
		t.Fatalf("expected echoOp, got %T", susp.Op())
	}
}

func TestAdvanceNil(t *testing.T) {
	m := kont.ExprPerform(echoOp{})
	_, susp := takt.Step[int](m)

	d := &testDispatcher{value: 99}
	result, next, err := takt.Advance(d, susp)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if next != nil {
		t.Fatal("expected nil suspension after single-effect computation")
	}
	if result != 99 {
		t.Fatalf("got %d, want 99", result)
	}
}

func TestAdvanceErrMore(t *testing.T) {
	m := kont.ExprPerform(echoOp{})
	_, susp := takt.Step[int](m)

	d := &errMoreDispatcher{value: 77}
	result, next, err := takt.Advance(d, susp)
	if !iox.IsMore(err) {
		t.Fatalf("expected ErrMore, got %v", err)
	}
	if next != nil {
		t.Fatal("expected nil suspension after single-effect computation")
	}
	if result != 77 {
		t.Fatalf("got %d, want 77", result)
	}
}

func TestAdvanceWouldBlock(t *testing.T) {
	m := kont.ExprPerform(echoOp{})
	_, susp := takt.Step[int](m)
	defer susp.Discard()

	d := &wouldBlockDispatcher{value: 42, blocksN: 100}
	result, retrySusp, err := takt.Advance(d, susp)
	if !iox.IsWouldBlock(err) {
		t.Fatalf("expected ErrWouldBlock, got %v", err)
	}
	if retrySusp != susp {
		t.Fatal("suspension should be returned unconsumed on WouldBlock")
	}
	if result != 0 {
		t.Fatalf("got %d, want 0 (zero value)", result)
	}
}

func TestAdvanceFailure(t *testing.T) {
	m := kont.ExprPerform(echoOp{})
	_, susp := takt.Step[int](m)
	defer susp.Discard()

	d := &failDispatcher{}
	result, retrySusp, err := takt.Advance(d, susp)
	if err == nil {
		t.Fatal("expected error on failure")
	}
	if errors.Is(err, iox.ErrWouldBlock) || errors.Is(err, iox.ErrMore) {
		t.Fatalf("expected non-iox error, got %v", err)
	}
	if retrySusp != susp {
		t.Fatal("suspension should be returned unconsumed on failure")
	}
	if result != 0 {
		t.Fatalf("got %d, want 0 (zero value)", result)
	}
}

func TestAdvanceSuspensionWithContextPreservesContext(t *testing.T) {
	cont := kont.Bind(kont.Perform(echoOp{}), func(v int) kont.Eff[int] {
		return kont.Bind(kont.Perform(echoOp{}), func(w int) kont.Eff[int] {
			return kont.Pure(v + w)
		})
	})

	_, pending := step.Start("ctx", cont)
	if pending.Suspension == nil {
		t.Fatal("expected suspension")
	}

	d := &testDispatcher{value: 10}
	result, next, err := takt.AdvanceSuspension(d, pending)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if result != 0 {
		t.Fatalf("got %d, want 0 (zero value)", result)
	}
	if next.Suspension == nil {
		t.Fatal("expected next suspension")
	}
	if next.Ctx != "ctx" {
		t.Fatalf("unexpected ctx: %v", next.Ctx)
	}

	result, done, err := takt.AdvanceSuspension(d, next)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if done.Suspension != nil {
		t.Fatal("expected completion after second advance")
	}
	if done.Ctx != "ctx" {
		t.Fatalf("unexpected completion ctx: %q", done.Ctx)
	}
	if result != 20 {
		t.Fatalf("got %d, want 20", result)
	}
}

func TestAdvanceSuspensionWouldBlockReturnsObservedSuspension(t *testing.T) {
	_, pending := step.StartExpr("ctx", kont.ExprPerform(echoOp{}))
	if pending.Suspension == nil {
		t.Fatal("expected suspension")
	}
	defer pending.Suspension.Discard()

	d := &wouldBlockDispatcher{value: 42, blocksN: 1}
	result, retry, err := takt.AdvanceSuspension(d, pending)
	if !iox.IsWouldBlock(err) {
		t.Fatalf("expected ErrWouldBlock, got %v", err)
	}
	if result != 0 {
		t.Fatalf("got %d, want 0 (zero value)", result)
	}
	if retry.Suspension != pending.Suspension {
		t.Fatal("expected suspension to remain unconsumed")
	}
	if retry.Ctx != "ctx" {
		t.Fatalf("unexpected ctx: %v", retry.Ctx)
	}
}

func TestWriteAfterDiscard(t *testing.T) {
	buf := &sendBuffer{data: make([]byte, 0, 2)}
	_, first := takt.Step(kont.ExprPerform(&writeMessage{text: "ping"}))
	_, pending, err := takt.Advance(buf, first)
	if !iox.IsWouldBlock(err) || pending != first {
		t.Fatalf("first write: same suspension=%t err=%v", pending == first, err)
	}
	pending.Discard()
	if string(buf.data) != "pi" {
		t.Fatalf("buffer after discard = %q, want pi", buf.data)
	}

	buf.data = buf.data[:0] // Drain the accepted prefix.
	_, second := takt.Step(kont.ExprPerform(&writeMessage{text: "ok"}))
	n, next, err := takt.Advance(buf, second)
	if err != nil || next != nil || n != 2 || string(buf.data) != "ok" {
		t.Fatalf("new write: n=%d done=%t err=%v buffer=%q", n, next == nil, err, buf.data)
	}
}

func TestGuardedWriteRetry(t *testing.T) {
	route := takt.NewRouteID(3, 7)
	for _, tc := range []struct {
		name          string
		first, second writeEvent
	}{
		{"writable first", socketWritable, peerGranted},
		{"permission first", peerGranted, socketWritable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startWrite(route, "ping", 2)
			pending := s.pending
			checkWaiting := func(id takt.RouteID, e writeEvent) {
				t.Helper()
				n, done, err := s.onEvent(id, e)
				if n != 0 || done || err != nil || s.pending != pending || len(s.buffer.data) != 0 {
					t.Fatalf("event %d: n=%d done=%t err=%v same suspension=%t buffer=%q", e, n, done, err, s.pending == pending, s.buffer.data)
				}
			}
			checkWaiting(route, tc.first)
			checkWaiting(takt.NewRouteID(3, 6), tc.second)
			checkWaiting(takt.NewRouteID(4, 7), tc.second)

			n, done, err := s.onEvent(route, tc.second)
			if n != 0 || done || !iox.IsWouldBlock(err) || s.pending != pending || string(s.buffer.data) != "pi" {
				t.Fatalf("partial write: n=%d done=%t err=%v same suspension=%t buffer=%q", n, done, err, s.pending == pending, s.buffer.data)
			}
			s.buffer.data = s.buffer.data[:0]
			checkWaiting(route, peerGranted) // The buffer still needs a writable wake.
			checkWaiting(route, peerRevoked)
			checkWaiting(route, socketWritable) // Writability alone cannot restore permission.
			checkWaiting(takt.NewRouteID(3, 6), peerGranted)

			n, done, err = s.onEvent(route, peerGranted)
			if n != 4 || !done || err != nil || s.pending != nil || string(s.buffer.data) != "ng" {
				t.Fatalf("retry: n=%d done=%t err=%v buffer=%q", n, done, err, s.buffer.data)
			}
		})
	}
}

func TestGuardedWriteReportsCompletionOnce(t *testing.T) {
	route := takt.NewRouteID(3, 7)
	for _, message := range []string{"", "ping"} {
		s := startWrite(route, message, 2)
		s.onEvent(route, peerGranted)
		var written []byte
		var results []int
		// Two wakes suffice for "ping". A third can arrive after completion.
		for range 3 {
			n, done, err := s.onEvent(route, socketWritable)
			if err != nil && !iox.IsWouldBlock(err) {
				t.Fatalf("write %q: %v", message, err)
			}
			if done {
				results = append(results, n)
			}
			written = append(written, s.buffer.data...)
			s.buffer.data = s.buffer.data[:0]
		}
		if string(written) != message || len(results) != 1 || results[0] != len(message) {
			t.Errorf("write %q: buffered %q, completions %v, want [%d]", message, written, results, len(message))
		}
	}
}

func TestAdvanceSuspensionWithContextPreservesContextOnErrMore(t *testing.T) {
	cont := kont.Bind(kont.Perform(echoOp{}), func(v int) kont.Eff[int] {
		return kont.Bind(kont.Perform(echoOp{}), func(w int) kont.Eff[int] {
			return kont.Pure(v + w)
		})
	})

	_, pending := step.Start("ctx", cont)
	if pending.Suspension == nil {
		t.Fatal("expected suspension")
	}

	d := &errMoreDispatcher{value: 15}
	result, next, err := takt.AdvanceSuspension(d, pending)
	if !iox.IsMore(err) {
		t.Fatalf("expected ErrMore, got %v", err)
	}
	if result != 0 {
		t.Fatalf("got %d, want 0 (zero value)", result)
	}
	if next.Suspension == nil {
		t.Fatal("expected next suspension")
	}
	if next.Ctx != "ctx" {
		t.Fatalf("unexpected ctx: %v", next.Ctx)
	}

	result, done, err := takt.AdvanceSuspension(d, next)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if done.Suspension != nil {
		t.Fatal("expected completion")
	}
	if done.Ctx != "ctx" {
		t.Fatalf("unexpected completion ctx: %q", done.Ctx)
	}
	if result != 31 {
		t.Fatalf("got %d, want 31", result)
	}
}

func TestFullStepLoop(t *testing.T) {
	// Multi-step: echo three times, sum results
	m := kont.ExprBind(kont.ExprPerform(echoOp{}), func(a int) kont.Expr[int] {
		return kont.ExprBind(kont.ExprPerform(echoOp{}), func(b int) kont.Expr[int] {
			return kont.ExprBind(kont.ExprPerform(echoOp{}), func(c int) kont.Expr[int] {
				return kont.ExprReturn[int](a + b + c)
			})
		})
	})

	d := &testDispatcher{value: 10}
	result, susp := takt.Step[int](m)
	for susp != nil {
		var err error
		result, susp, err = takt.Advance(d, susp)
		if err != nil {
			t.Fatalf("Advance error: %v", err)
		}
	}
	if result != 30 {
		t.Fatalf("got %d, want 30", result)
	}
}
