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

type benchBackend struct {
	value kont.Resumed
}

func (b *benchBackend) Submit(op kont.Operation) (takt.Token, error) {
	return 1, nil
}

func (b *benchBackend) Poll(completions []takt.Completion) (int, error) {
	if len(completions) > 0 {
		completions[0] = takt.Completion{
			Token: 1,
			Value: b.value,
			Err:   nil,
		}
		return 1, nil
	}
	return 0, nil
}

type benchOp struct{ kont.Phantom[int] }

func benchCont(val int) kont.Expr[int] {
	return kont.ExprBind(
		kont.ExprPerform(benchOp{}),
		func(v int) kont.Expr[int] {
			return kont.ExprReturn(v)
		},
	)
}

func BenchmarkGuardedWriteRetry(b *testing.B) {
	route := takt.NewRouteID(3, 7)
	s := startWrite(route, "ping", 2)
	s.onEvent(route, peerGranted)
	_, _, err := s.onEvent(route, socketWritable) // Fill the buffer and retain the pending write.
	if !iox.IsWouldBlock(err) {
		b.Fatalf("first write: %v", err)
	}
	pending := s.pending
	b.ReportAllocs()
	for b.Loop() {
		_, _, err = s.onEvent(route, socketWritable)
	}
	if !iox.IsWouldBlock(err) || s.pending != pending {
		b.Fatalf("retry: err=%v same suspension=%t", err, s.pending == pending)
	}
	pending.Discard()
}

func BenchmarkLoopSubmitPoll(b *testing.B) {
	backend := &benchBackend{value: kont.Erased(42)}
	loop := takt.NewLoop[*benchBackend, int](backend, 1024, takt.WithMaxCompletions(1))
	expr := benchCont(42)

	b.ResetTimer()
	for b.Loop() {
		_, done, _ := loop.SubmitExpr(expr)
		if done {
			b.Fatal("expected pending")
		}
		res, _ := loop.Poll()
		if len(res) != 1 || res[0] != 42 {
			b.Fatal("unexpected result")
		}
	}
}

func BenchmarkLoopSubmitPure(b *testing.B) {
	backend := &benchBackend{}
	loop := takt.NewLoop[*benchBackend, int](backend, 1024, takt.WithMaxCompletions(1))
	expr := kont.ExprReturn(42)

	b.ResetTimer()
	for b.Loop() {
		res, done, _ := loop.SubmitExpr(expr)
		if !done || res != 42 {
			b.Fatal("unexpected result")
		}
	}
}

func BenchmarkLoopBoundedRound(b *testing.B) {
	l := takt.NewLoop[*benchBackend, int](&benchBackend{value: 42}, 1, takt.WithMaxCompletions(1))
	defer l.Drain()
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := l.SubmitExpr(kont.ExprPerform(echoOp{})); err != nil {
			b.Fatal(err)
		}
		if _, err := l.Poll(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLoopRunAccumulatedResults(b *testing.B) {
	const pending = 64

	d := &testDispatcher{value: 7}
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		backend := &immediateBackend{dispatch: d.Dispatch}
		loop := takt.NewLoop[*immediateBackend, int](backend, 1024, takt.WithMaxCompletions(pending))
		for j := 0; j < pending; j++ {
			if _, done, err := loop.SubmitExpr(kont.ExprPerform(echoOp{})); err != nil || done {
				b.Fatalf("submit[%d]: done=%v err=%v", j, done, err)
			}
		}
		b.StartTimer()

		results, err := loop.Run()
		if err != nil {
			b.Fatal(err)
		}
		if len(results) != pending {
			b.Fatalf("got %d results, want %d", len(results), pending)
		}
	}
}

func BenchmarkLoopRunChainedSingleCompletion(b *testing.B) {
	d := &testDispatcher{value: 1}
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		backend := &immediateBackend{dispatch: d.Dispatch}
		loop := takt.NewLoop[*immediateBackend, int](backend, 1024, takt.WithMaxCompletions(1))
		if _, done, err := loop.SubmitExpr(echoChain(64)); err != nil || done {
			b.Fatalf("submit: done=%v err=%v", done, err)
		}
		b.StartTimer()

		results, err := loop.Run()
		if err != nil {
			b.Fatal(err)
		}
		if len(results) != 1 || results[0] != 64 {
			b.Fatalf("results = %#v, want [64]", results)
		}
	}
}

func BenchmarkStepErrorPure(b *testing.B) {
	expr := kont.ExprReturn(42)

	b.ResetTimer()
	for b.Loop() {
		res, _ := takt.StepError[string, int](expr)
		if !res.IsRight() {
			b.Fatal("unexpected result")
		}
	}
}

func BenchmarkStepErrorBindChain(b *testing.B) {
	// Bind on a completed expression runs immediately. Start with an operation
	// so the reply drives all ten callbacks inside the timed loop.
	expr := kont.ExprPerform(echoOp{})
	for range 10 {
		expr = kont.ExprBind(expr, func(v int) kont.Expr[int] {
			return kont.ExprReturn(v + 1)
		})
	}

	b.ReportAllocs()
	for b.Loop() {
		_, pending := takt.StepError[string](expr)
		if pending == nil {
			b.Fatal("expected a pending operation")
		}
		result, next := pending.Resume(32)
		if next != nil || result != kont.Right[string](42) {
			b.Fatalf("Resume = (%v, %v), want (Right(42), nil)", result, next)
		}
	}
}

func BenchmarkExecErrorExpr(b *testing.B) {
	d := &testDispatcher{value: 42}

	b.ResetTimer()
	for b.Loop() {
		expr := kont.ExprBind(kont.ExprPerform(echoOp{}), func(n int) kont.Expr[int] {
			return kont.ExprReturn(1)
		})
		res := takt.ExecErrorExpr[string](d, expr)
		if !res.IsRight() {
			b.Fatal("unexpected result")
		}
	}
}

func BenchmarkExecErrorPrebuilt(b *testing.B) {
	d := &testDispatcher{value: 42}
	b.Run("large-throw", func(b *testing.B) {
		m := kont.ExprThrowError[string, [4096]byte]("stop")
		b.ReportAllocs()
		for b.Loop() {
			if err, ok := takt.ExecErrorExpr[string](d, m).GetLeft(); !ok || err != "stop" {
				b.Fatal(err)
			}
		}
	})
	b.Run("closure", func(b *testing.B) {
		m := kont.Perform(echoOp{})
		b.ReportAllocs()
		for b.Loop() {
			if got := takt.ExecError[string](d, m); got != kont.Right[string](42) {
				b.Fatal(got)
			}
		}
	})
	for _, tc := range []struct {
		name string
		expr kont.Expr[int]
		want kont.Either[string, int]
	}{
		{"return", kont.ExprReturn(42), kont.Right[string](42)},
		{"perform", kont.ExprPerform(echoOp{}), kont.Right[string](42)},
		{"throw", kont.ExprThrowError[string, int]("stop"), kont.Left[string, int]("stop")},
		{"exit", kont.ExprMap(kont.ExprPerform(errorExit{}), func(error) int { return 42 }), kont.Left[string, int]("")},
		{"right", kont.ExprMap(kont.ExprPerform(errorExit{value: kont.Right[string](1 << 20)}), func(error) int { return 42 }), kont.Right[string](1 << 20)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if got := takt.ExecErrorExpr[string](d, tc.expr); got != tc.want {
					b.Fatal(got)
				}
			}
		})
	}
}
