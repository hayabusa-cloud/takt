# takt

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/takt.svg)](https://pkg.go.dev/code.hybscloud.com/takt)
[![Benchmarks](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml/badge.svg)](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml)
[![Coverage Status](https://codecov.io/gh/hayabusa-cloud/takt/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/takt)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**English** | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

Direct dispatch and completion-driven execution for Go.

## Overview

Package takt is a Go library for running [kont](https://code.hybscloud.com/kont) computations whose operations can return a reply immediately or finish later.

Suppose a writer accepts only `"pi"` from `"ping"` before its buffer fills. Starting the write over would send the first two bytes twice. A *suspension* holds the pending operation and the rest of the computation. The caller keeps the suspension. The dispatcher that performs the write remembers how many bytes it accepted. When space becomes available, the next attempt writes `"ng"` and the computation receives one reply for all four bytes.

The same idea works when several requests finish out of order. A `Loop` uses a token to match each reply to the computation waiting for it. For a single request that produces a series of events, a `SubscriptionLoop` keeps the subscription active until the final event.

## Installation

```bash
go get code.hybscloud.com/takt
```

The package requires Go 1.27 or later. The examples use `fmt`, `code.hybscloud.com/iox`, `code.hybscloud.com/kont` and `code.hybscloud.com/takt`.

## Stepping

A `Dispatcher` attempts one operation per call. In this [in-memory writer](write_session_example_test.go#L52), `kont.Phantom[int]` declares the reply type. Give each write a fresh `writeMessage`. The dispatcher saves the byte offset there between attempts.

```go
type writeMessage struct {
	kont.Phantom[int]
	text   string
	offset int
}

type sendBuffer struct {
	data []byte
}

func (b *sendBuffer) Dispatch(op kont.Operation) (kont.Resumed, error) {
	w := op.(*writeMessage)
	remaining := w.text[w.offset:]
	n := min(len(remaining), cap(b.data)-len(b.data))
	b.data = append(b.data, remaining[:n]...)
	w.offset += n
	if w.offset < len(w.text) {
		return nil, iox.ErrWouldBlock
	}
	return w.offset, nil
}
```

Call `Step` on a `kont.Expr` to run it until it returns a result or suspends. Each `Advance` calls the dispatcher once. Here the buffer holds two bytes. Clearing it between calls simulates the transport draining those bytes.

```go
buf := &sendBuffer{data: make([]byte, 0, 2)}
_, pending := takt.Step(kont.ExprPerform(&writeMessage{text: "ping"}))

_, next, err := takt.Advance(buf, pending)
fmt.Printf("%q blocked=%t same=%t\n", buf.data, iox.IsWouldBlock(err), next == pending)

buf.data = buf.data[:0]
n, next, err := takt.Advance(buf, next)
fmt.Printf("%q total=%d done=%t err=%v\n", buf.data, n, next == nil, err)
```

```text
"pi" blocked=true same=true
"ng" total=4 done=true err=<nil>
```

The first call returns the original suspension. The second call consumes it and returns a nil successor. **Use the result when the successor is nil.** Even a successful dispatch can leave another operation pending, as in the [two additions](example_test.go#L27).

Keep the pointer to any pending suspension and call `Discard` if you abandon it. Discarding the write after the first call leaves `"pi"` in the buffer. A new write starts at the beginning of its own message.

### Dispatch outcomes

[iox](https://code.hybscloud.com/iox) classifies the error from `Dispatch`. `Advance` returns that error unchanged. Classification recognizes wrapped errors and gives `ErrWouldBlock` precedence when both signals match.

| Dispatch error | `Advance` or `AdvanceSuspension` | `Exec` or `ExecExpr` |
|---|---|---|
| `nil` | Resume once with the reply | Resume |
| `iox.ErrMore` | Resume once while the interaction stays live | Resume |
| `iox.ErrWouldBlock` | Keep the same suspension for retry | Wait with adaptive backoff and retry |
| Other error | Keep the same suspension for recovery or disposal | Panic |

The dispatcher retains partial progress whenever it cannot deliver a reply. An operation can also report a failure as part of a valid reply, such as a byte count paired with a write error.

### Permission to retry

A socket can become writable after the peer has revoked permission. The [guarded write](write_session_example_test.go#L133) tracks both conditions with [tempo](https://code.hybscloud.com/tempo). Before each attempt, [`step.Observe`](write_session_example_test.go#L117) from [cove/step](https://code.hybscloud.com/cove) pairs the latest observation with the pending write.

| Event | Action | Bytes in the buffer |
|---|---|---|
| Permission granted and socket writable | `AdvanceSuspension` attempts the write and returns `iox.ErrWouldBlock` | `"pi"` |
| Permission revoked, buffer drained, socket writable again | `view.PendingIf` returns `false`, so keep the original suspension | `""` |
| Permission restored | Advance the checked view and use the result when `next.Suspension == nil` | `"ng"` |

Keep the checked conditions valid through dispatch and resumption. After a blocked attempt, check again with the latest observation.

## Blocking evaluation

When the caller can wait, `Exec` runs a closure-based `kont.Eff` and `ExecExpr` runs a `kont.Expr` with explicit frames. Here the buffer has room for both writes. A full buffer would need another way to make space while the caller waits.

```go
buf := &sendBuffer{data: make([]byte, 0, 4)}
fmt.Println(takt.Exec(buf, kont.Perform(&writeMessage{text: "pi"})))
fmt.Println(takt.ExecExpr(buf, kont.ExprPerform(&writeMessage{text: "ng"})))
fmt.Println(string(buf.data))
```

```text
2
2
ping
```

`Reify` runs an `Eff` up to its first return or operation and produces an `Expr`. `Reflect` converts an `Expr` to an `Eff`. A pending reified expression, its copies and its reflection share one invocation. For a reusable program, call Reify again for each run.

### Application errors

`ExecError` and `ExecErrorExpr` handle matching error effects before calling the dispatcher. They return a `kont.Either` with `Right` for success or `Left` for a thrown error. For manual stepping, pair `StepError` with `AdvanceError`.

```go
buf := &sendBuffer{}
program := kont.ExprThrowError[string, int]("denied")
_, pending := takt.StepError[string](program)
result, next, err := takt.AdvanceError[string](buf, pending)
reason, ok := result.GetLeft()
fmt.Println(reason, ok, next == nil, err)
```

```text
denied true true <nil>
```

`StepError` suspends at the throw. `AdvanceError` returns `Left("denied")` with a nil dispatch error because the writer never ran.

## Event loop

In the *Proactor* pattern, a backend accepts a request and reports its completion later. A `Loop` drives a `Backend` through `Submit` and `Poll`. The backend must support every operation it receives, including application error effects.

Give `NewLoop` a positive capacity. `Loop.Submit` and `SubmitExpr` reserve a slot before running the program. A full loop returns `iox.ErrWouldBlock` without evaluating it. On success, `done` distinguishes an immediate result from a locally queued operation. To transfer an existing suspension, use `SubmitSuspension`. The caller retains it on any error.

In this [example](example_test.go#L95), the loop has two slots and the [arithmetic backend](example_test.go#L43) can hold one reply. The snippet uses `add` and `queuedArithmetic` from that file. The first poll offers both additions. The backend accepts the first and refuses the second.

```go
backend := &queuedArithmetic{}
loop := takt.NewLoop[*queuedArithmetic, int](backend, 2, takt.WithMaxCompletions(2))
defer loop.Drain()

for _, op := range []add{{a: 1, b: 2}, {a: 3, b: 4}} {
	if _, _, err := loop.SubmitExpr(kont.ExprPerform(op)); err != nil {
		panic(err)
	}
}
third := kont.ExprReturn(9)
_, _, err := loop.SubmitExpr(third)
fmt.Println("full", iox.IsWouldBlock(err), "pending", loop.Pending())

values, err := loop.Poll()
fmt.Println(values, err, "pending", loop.Pending(), "ready", loop.Ready())

value, done, err := loop.SubmitExpr(third)
fmt.Println(value, err, "done", done)
values, err = loop.Poll()
fmt.Println(values, err, "pending", loop.Pending())
```

```text
full true pending 2
[3] <nil> pending 1 ready false
9 <nil> done true
[7] <nil> pending 0
```

The caller resubmits only the third program, which returns `9` immediately. The loop still owns the second addition even though `Ready()` is false. Collecting the first reply freed the backend’s slot, so the next poll can retry the addition and return `7`.

### One poll

Each `Poll` offers queued work to the backend and collects a batch of completions. It matches the entire batch before resuming computations in the order their replies arrived. `WithMaxCompletions(n)` limits offers, observations and resumptions separately. A successor keeps its slot and waits for a later poll.

| Where `iox.ErrWouldBlock` occurs | What happens next |
|---|---|
| `Loop.Submit` or `SubmitExpr` | The caller may submit the untouched program when a slot opens. |
| `Backend.Submit` | The backend accepted nothing. The loop keeps the operation for another poll. |
| `Backend.Poll` | The batch is empty. The driver schedules another poll. |
| Matched `Completion.Err` | The loop retries the operation. The old request must have retired without a reply or hidden partial progress. |

`Pending()` counts unfinished computations. `Ready()` reports fresh work or replies awaiting delivery in a healthy loop. Before waiting, arrange a backend wake or a retry deadline. Use [`Run`](example_test.go#L70) to drive pending work with adaptive backoff and collect results in a caller-owned slice.

### Completions and failures

A `Token` must identify one live submission. The loop skips unknown tokens and fails with `ErrLiveTokenReuse` on a live duplicate. For success and ordinary operation failures, `Completion.ResumeValue()` supplies the reply, including any operation error. It reads `Value` or decodes the two non-pointer words passed to `NewInlineCompletion`. Decoding may allocate.

If a matching completion carries `iox.ErrMore`, the loop records `ErrUnsupportedMultishot`. Earlier replies in the batch can still complete their computations. `Poll` returns completed results first and reports the stored error on its next call, or immediately if there are no results. `Run` returns collected results and the error together. See the [execution contract](docs/execution.md) for backend errors and disposal.

## Subscriptions

Use `SubscriptionLoop` when one request can yield several events. Set a positive route capacity and use `WithMaxStreamCompletions` to limit the batch size. A successful `Subscribe` means the backend accepted a route. At capacity, the loop returns `iox.ErrWouldBlock` before calling the backend.

The [subscription example](subscription_example_test.go#L15) defines `readings` and `readingSource` to deliver one reading per poll. The first reading is zero. In this implementation, canceling before the next poll suppresses the second reading.

```go
source := &readingSource{}
loop := takt.NewSubscriptionLoop[*readingSource, int](source, 1, takt.WithMaxStreamCompletions(1))
defer loop.Drain()

sub, err := loop.Subscribe(readings{values: []int{0, 7}})
if err != nil {
	panic(err)
}
poll := func() {
	events, err := loop.Poll()
	if err != nil {
		panic(err)
	}
	for _, event := range events {
		if event.HasValue {
			fmt.Println("reading", event.Value)
		}
		fmt.Println("final", event.Final, "error", event.EventErr)
	}
}

poll()
if err := loop.Cancel(sub); err != nil {
	panic(err)
}
fmt.Println("pending after cancel", loop.Pending())
poll()
fmt.Println("pending after final event", loop.Pending())
```

```text
reading 0
final false error <nil>
pending after cancel 1
final true error <nil>
pending after final event 0
```

`HasValue` distinguishes zero from an absent reading. `EventErr` reports a payload error independently. `StreamCompletion.More` keeps the route live, and `Final` marks its last event. After `Cancel` succeeds, keep polling for the final event. Other backends may still deliver values during cancellation.

Use the handle only with its issuing loop. A `RouteID` combines a token and a generation. Each event must carry the generation assigned at submission so a delayed event cannot retire a newer subscription. See [route identity and cancellation](docs/execution.md#subscriptions).

## Ownership and storage

Pass each loop by pointer and serialize all calls, including status reads. Callbacks may read status. Wait for them to return before changing loop state.

| Returned slice | Lifetime |
|---|---|
| `Loop.Poll` results | Until the next `Poll`, `Run` or `Drain` |
| `SubscriptionLoop.Poll` events | Until the next `Poll` or `Drain` |
| `Loop.Run` results | Owned by the caller |

Copy entries you need to keep. Referenced buffers have their own lifetimes. Call `Drain` even after failure. It releases local resources and preserves the first fatal error in `Failed()`. The backend binding must still settle native requests and release their storage even when `Pending() == 0`.

### Completion memory

`NewLoop` defaults to `HeapMemory`. Use `WithMemory` to share a provider by pointer or install a custom `CompletionMemory`. This loop allows 128 unfinished computations, limits each poll phase to 64 entries and uses a pool of four buffers.

```go
pool := takt.NewBoundedMemory(takt.WithPoolCapacity(4))
loop := takt.NewLoop[*queuedArithmetic, int](
	&queuedArithmetic{}, 128,
	takt.WithMemory(pool),
	takt.WithMaxCompletions(64),
)
defer loop.Drain()
```

`BoundedMemory` limits how many default buffers it retains. Each has a 512 KiB budget. The provider can allocate additional storage if the pool is empty or a request exceeds that budget. Each live loop needs an exclusive buffer. See [storage requirements](docs/execution.md#completion-storage-and-native-resources) and [performance](docs/performance.md).

## Running the examples

Run the examples from the module root to check their output.

```bash
GOWORK=off go test -run '^Example' -v .
```

[API reference](https://pkg.go.dev/code.hybscloud.com/takt) · [Verification](docs/verification.md)

## References

- Tarmo Uustalu and Varmo Vene. 2008. Comonadic Notions of Computation. *Electronic Notes in Theoretical Computer Science* 203, 5 (June 2008), 263–284. https://doi.org/10.1016/j.entcs.2008.05.029
- Gordon D. Plotkin and Matija Pretnar. 2009. Handlers of Algebraic Effects. In *Proc. 18th European Symposium on Programming (ESOP '09)*. LNCS 5502, 80–94. https://doi.org/10.1007/978-3-642-00590-9_7
- Andrej Bauer and Matija Pretnar. 2015. Programming with Algebraic Effects and Handlers. *Journal of Logical and Algebraic Methods in Programming* 84, 1 (Jan. 2015), 108–123. https://arxiv.org/abs/1203.1539
- Daniel Leijen. 2017. Type Directed Compilation of Row-Typed Algebraic Effects. In *Proc. 44th ACM SIGPLAN Symposium on Principles of Programming Languages (POPL '17)*. 486–499. https://doi.org/10.1145/3009837.3009872
- Danel Ahman and Andrej Bauer. 2020. Runners in Action. In *Proc. 29th European Symposium on Programming (ESOP '20)*. LNCS 12075, 29–55. https://arxiv.org/abs/1910.11629
- Daniel Hillerström, Sam Lindley, and Robert Atkey. 2020. Effect Handlers via Generalised Continuations. *Journal of Functional Programming* 30 (2020), e5. https://bentnib.org/handlers-cps-journal.pdf

## License

MIT License. See [LICENSE](LICENSE) for details.

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
