# Bounded execution contract

## Dispatch

A [kont suspension](https://pkg.go.dev/code.hybscloud.com/kont#Suspension) holds a pending operation and the continuation that needs its reply. In direct dispatch, a `Dispatcher` attempts the operation. In the [Proactor pattern](https://www.dre.vanderbilt.edu/~schmidt/PDF/proactor.pdf), a backend accepts the operation and assigns a token. The loop uses that token to match a later completion to the suspension.

`Step` yields a value or an affine suspension $s=(o,k)$. One driver owns the suspension pointer and may discard it or resume the continuation $k$ once with a valid reply $v$ to $o$. `Advance` and `AdvanceSuspension` dispatch before resuming and return the dispatch error.

```math
\begin{array}{l|ll}
\mathrm{iox.Classify}(\mathit{err}) & \text{direct dispatch error} & \text{matched }\mathtt{Completion.Err}\\ \hline
\mathsf{OK}         & k(v)           & \text{deliver reply in this poll}\\
\mathsf{WouldBlock} & \text{keep }s  & \text{defer }s\\
\mathsf{More}       & k(v)           & \text{record }\mathtt{ErrUnsupportedMultishot}\\
\mathsf{Failure}    & \text{keep }s  & \text{deliver reply in this poll}
\end{array}
```

These columns describe different calls. A direct dispatch failure leaves the operation with its caller. A one-shot completion can represent a failed operation with a valid reply, such as a byte count and a write error. The backend must encode that error in the reply. The loop calls `Completion.ResumeValue()` to obtain it. A backend that reports an error from `Poll` itself must return zero entries.

Wrapped errors follow `iox.Classify`. WouldBlock takes precedence when both signals match. On a blocked dispatch, the dispatcher keeps all operands and partial progress. `Exec` and `ExecExpr` retry with adaptive backoff and panic on dispatch failure. For manual stepping, keep the returned suspension after each attempt. A successful reply may lead to another operation.

The [write session](../write_session_example_test.go) tracks writability and peer permission with `tempo.Both`. On events for its route, it pairs the observation with the pending write using `step.Observe` and checks both conditions with `view.PendingIf` before dispatch. If the peer revokes permission, the next writable event leaves the suffix pending. Permission must hold through dispatch and resumption.

After a partial write, the caller keeps the suspension and the dispatcher records the accepted byte count on that write's `writeMessage`. Retrying the suspension continues at that offset. Calling `Discard` skips the continuation and leaves the accepted bytes in the buffer. Give each new write a fresh `writeMessage` so it starts at byte zero.

## Application errors

`ExecError` and `ExecErrorExpr` wrap a normal result in `Right`, even when the result is itself a `kont.Either`. A matching throw ends the computation with `Left(reason)`.

For manual execution, `StepError` suspends at the first operation, including a throw. The suspension wraps a normal return in `Right` even if you resume it directly. Use `AdvanceError` to interpret error operations. A matching throw consumes the suspension and returns `Left(reason)` with a nil dispatch error. Read the result only when there is no successor.

In `ExecError` and `ExecErrorExpr`, matching operations that reach the same handler share one `kont.ErrorContext` per run. Each `AdvanceError` call supplies a fresh context to a matching operation.

`kont.CatchError` runs its body and recovery in separate calls to `kont.RunError`. Each has its own error context. Handle other effects inside the body or recovery. An unhandled operation there panics before the outer dispatcher can see it.

A custom `DispatchError` chooses how to finish the operation. Returning a terminal answer leaves the context as the operation set it. For example, returning `Left(reason)` with `HasErr` clear ends the computation and keeps `HasErr` clear.

| Decision | Effect |
|---|---|
| Set `HasErr` | Stop with `Left(Err)` regardless of the returned pair. |
| Return `(reply, true)` with `HasErr` clear | Resume once with the reply, which may be nil. |
| Return `(answer, false)` with `HasErr` clear | Discard the continuation and return the supplied `Either`. A nil answer gives `Left` of the zero error value. |

In `ExecError`, a `kont.Shift` body sees the wrapped answer when its continuation completes. A `kont.Suspend` or `kont.Shift` body that skips the continuation can supply the final `Either` directly. A bare nil from that body means `Right` of the zero result, as in `kont.RunError`.

## One-shot computations

`NewLoop(backend, capacity, options...)` provisions a positive number $C$ of computation records. Each unfinished computation keeps a single slot across suspensions, so $\operatorname{Pending}()\le C$. The poll limit $W$ comes from `WithMaxCompletions` or the provider’s default buffer length.

`Submit` and `SubmitExpr` reserve before evaluating a program. If the loop is full, they return `iox.ErrWouldBlock` without executing any part of the program. An immediate return releases the record and reports `done == true`. A pending operation enters the local queue. `SubmitSuspension` transfers an unused non-nil suspension on success. On any error the caller retains it.

### One poll

1. **Offer queued operations.** The loop takes a FIFO snapshot and offers at most $W$ operations. A `Backend.Submit` error means the backend accepted no work for that attempt. WouldBlock queues the same suspension for a later round. Other submission errors abort the loop. An accepted token must be unique among live submissions. Live reuse causes `ErrLiveTokenReuse`. Before reusing a retired token, exclude any delayed observations or control references that could be mistaken for the new submission.
2. **Collect completions.** `Backend.Poll` fills the first $n$ entries and returns $0\le n\le\mathrm{len}(\mathit{out})$. Poll-level WouldBlock means an idle round. Other poll errors abort the loop. Return any valid batch with a nil error before reporting a later service failure.
3. **Match the full batch.** The loop skips unknown tokens and removes each matched token before classifying its completion. A WouldBlock completion permits a new offer only after the old submission retired without a reply or hidden partial progress. A matched `iox.ErrMore` means the operation remains live. The loop records `ErrUnsupportedMultishot` and skips delivery of the rest of that batch.
4. **Resume in observation order.** Eligible replies refer to positions in the current completion buffer. The loop consumes all of them before clearing or reusing it. Each successor reuses the same record and enters a later offer round.

The backend can report up to $W$ observations even if only one computation is pending. Each reply consumes a distinct live token, so at most $\min(C,W)$ computations resume in a poll. The fixed index accepts all valid token distributions. Lookup, synchronous fatal disposal and `Drain` each cost O(capacity) in the worst case. See [performance](performance.md) for the index, queues and measurement limits.

`Completion.ResumeValue()` returns `Value` for an ordinary completion. For an inline completion, it invokes the `CompletionDecoder` on the two non-pointer words supplied to `NewInlineCompletion`. This can avoid boxing during the backend poll. Decoding may still allocate.

### Driving and stopping

`Ready()` reports fresh requests or eligible replies while the loop is healthy. Deferred retries alone count toward `Pending()` and leave `Ready()` false. A stored failure also makes it false, even while an earlier reply resumes. Each call to `Poll` allows bounded retries. External drivers must account for native readiness, retry deadlines and cleanup before parking. `Run` retries with `iox.Backoff` and resets it when a suspension resumes.

A binding must keep replies and any conditions on their delivery valid through batch processing. On a batch fault, earlier stable replies can still resume. The loop discards their successors and the remaining pending suspensions. If the prefix produced results, `Poll` returns them first and reports the stored error on the next call. With no results it reports the error immediately. `Run` returns collected results and the error together. Resource-producing operations need an independent owner for every undelivered descriptor, buffer or other value.

`Poll` returns a slice borrowed until the next `Poll`, `Run` or `Drain`. Its capacity equals its length. Copy results that must survive that boundary. The runner clears expired references even on idle and fatal returns. `Run` collects results directly in a caller-owned slice. Provisioned runner bookkeeping allocates no heap storage during transitions. Program construction, continuations, decoding, backend calls and result collection have separate costs.

## Subscriptions

`NewSubscriptionLoop(backend, capacity, options...)` provisions a positive number of routes. `WithMaxStreamCompletions` independently caps observations per poll. At capacity, `Subscribe` returns `iox.ErrWouldBlock` before calling the backend. A backend refusal leaves no route. Success means the backend accepted the route. Pass the returned handle only to the loop that issued it.

A `RouteID` pairs a token with a generation. The zero pair and reuse of a live pair cause fatal errors (`ErrInvalidRouteID` and `ErrLiveRouteReuse`). Use a fresh generation whenever an older handle or completion for the token could still reach the loop. Report the generation assigned at submission on every event. The loop ignores unknown and retired routes.

`SubscriptionLoop.Poll` emits one event per matching completion, with $\mathrm{Final}=\neg\mathrm{More}$. A live event can carry a value, a payload error or neither. A final event can also carry a value or error. Inspect `HasValue` and `EventErr` independently. `StreamCompletion.RouteOutcome()` returns `iox.OutcomeMore` whenever `More` is true, otherwise `iox.OutcomeFailure` on a payload error and `iox.OutcomeOK` on success. Poll-level errors follow the same empty-batch rule as one-shot requests.

A successful `Cancel` keeps the route live. Repeated calls for that live route return nil without another backend request. A refusal leaves the cancellation available for retry. A final event, local disposal or a fatal error retires the route. `Subscription.IsZero` tests only the handle’s identity. A copied handle stays nonzero after retirement, and a healthy loop returns `ErrUnknownSubscription` for a zero or retired handle.

The event slice has capacity equal to its length. Copy any events you need beyond the next `Poll` or `Drain`. The loop clears expired value and error references, including the unused tail after a smaller batch. Referenced payloads follow their own release conditions.

`Drain` retires every local route and requests cancellation once for each route without an accepted cancellation request. The native binding must handle refused cancellations and dispose of buffered or late resources.

## Completion storage and native resources

Give each loop one owner, pass it by pointer and serialize all access, including status reads. Callbacks may inspect status. Wait for them to return before making state changes. The abort contract assumes callbacks return normally. Both loops preserve their first fatal error in `Failed()`. An explicit `Drain` is idempotent and records `ErrDisposed` if there was no earlier failure.

A custom `CompletionMemory` provider must give each live loop exclusive, non-overlapping storage. In `CompletionBuf`, use `takt.CompletionBufSize(defaultSize, opts...)` to read the last `WithSize` request or select your own default. Return a nonempty slice with at least the requested number of entries.

For example, with `WithMaxCompletions(8)` the provider can return a 16-entry buffer. `Backend.Poll` borrows a slice of length and capacity 8 for one call. `Loop.Drain` returns the original 16-entry slice with its original capacity to the provider exactly once, even after completion or failure.

Share `HeapMemory` and `BoundedMemory` providers by pointer. `HeapMemory` uses a `sync.Pool` for default-sized buffers only. `BoundedMemory` pools buffers sized for a 512 KiB budget. `WithPoolCapacity` sets the number retained, rounded up to a power of two. Pool exhaustion allocates another default-sized buffer. Oversized requests allocate exact-size buffers. The pool drops overflow buffers on release. Live storage can exceed the pool capacity.

`urex.LoopBackend` adapts the native backend for `takt.Loop`. The caller retains ownership of the backend and its ring. A ring binding retains backing storage, request identities and cleanup capacity until both target and control requests can retire, even if `Pending() == 0`. See [proof scope](../proofs/README.md).
