// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

// Package takt runs [code.hybscloud.com/kont] computations by dispatching
// operations directly or matching asynchronous replies to waiting computations.
//
// A suspension holds an operation and the rest of the computation. One reply
// consumes that suspension and can produce another. A write that fills a
// buffer partway through a message can stay suspended while its dispatcher
// remembers the offset. The next attempt then writes only the remaining bytes.
//
// # Direct dispatch
//
// Use [Step] to run a kont.Expr until it returns a result or suspends.
// Pass the pending suspension to [Advance] for one [Dispatcher] call.
// Keep the returned pointer. A nil pointer marks the final result, even when
// the result is the zero value. To abandon a pending suspension, call
// [code.hybscloud.com/kont.Suspension.Discard]. This skips the continuation.
// The caller must still account for any bytes the dispatcher already accepted.
//
// [code.hybscloud.com/iox.Classify] determines whether to deliver a reply.
// A nil error or [code.hybscloud.com/iox.ErrMore] delivers it once. The
// latter leaves the interaction live. [code.hybscloud.com/iox.ErrWouldBlock]
// and other failures return the original suspension. The dispatcher retains
// any partial progress. Advance returns the dispatch error unchanged.
// WouldBlock takes precedence when a wrapped error matches both signals.
//
// Use [AdvanceSuspension] with a [code.hybscloud.com/cove/step.View]
// to carry context across a step. For example, track writability and peer
// permission with [code.hybscloud.com/tempo.Both]. Pair a fresh observation
// with the pending operation using [code.hybscloud.com/cove/step.Observe].
// Check both conditions with [code.hybscloud.com/cove/step.View.PendingIf]
// before each attempt and keep them valid through dispatch and resumption.
//
// When the caller can wait, [Exec] runs a kont.Eff and [ExecExpr] runs a
// kont.Expr. Both retry WouldBlock with adaptive backoff and panic on
// dispatch failure. [Reify] and [Reflect] convert between representations.
// Copies of a pending reified expression share a single invocation.
//
// [ExecError] and [ExecErrorExpr] handle matching error effects before
// dispatch and return a [code.hybscloud.com/kont.Either]. A normal return
// produces Right. For manual execution, [StepError] suspends even at a
// [code.hybscloud.com/kont.Throw]. [AdvanceError] handles a matching throw
// by discarding the suspension and returning Left.
//
// # One reply per request
//
// [Loop] drives a [Backend] on the caller's goroutine. [Loop.Submit] and
// [Loop.SubmitExpr] reserve a slot before evaluating the program. On local
// capacity refusal, the caller can submit the untouched program later.
// [Loop.SubmitSuspension] transfers a pending suspension only on success.
//
// [Loop.Poll] offers queued operations, accounts for the entire batch of
// completions, then resumes eligible replies in observation order. Successors
// reuse the same slot in a later round. [WithMaxCompletions] limits each
// phase independently. [Loop.Pending] counts local computations. [Loop.Ready]
// excludes deferred retries. Arrange a wake or retry deadline before waiting.
//
// WouldBlock has different meanings at each backend call. A refused Submit
// leaves the operation queued. An idle Poll returns no completions. A matched
// WouldBlock completion permits retry only if the old request retired with
// no reply or hidden partial progress.
//
// Each live [Token] must be unique. A matched success or operation failure
// delivers [Completion.ResumeValue], which must include any operation error.
// A matched ErrMore records [ErrUnsupportedMultishot]. Earlier stable replies
// in that batch can still finish. Poll returns their results before reporting
// the stored error on the next call. [Loop.Run] uses adaptive backoff and
// returns collected results together with any error.
//
// # Repeated events
//
// [SubscriptionLoop] starts a route through a [SubscriptionBackend].
// Each [RouteID] pairs a token with its originating generation.
// The More field of [StreamCompletion] keeps the route live independently
// of the value and payload error. A final [StreamEvent] retires it. After a
// successful [SubscriptionLoop.Cancel], keep polling for that final event.
//
// # Ownership
//
// Give each loop one owner. Pass the loop by pointer, serialize all access
// including status reads, and defer state changes until callbacks return.
// Copy borrowed results before the next Poll, Run or Drain. Stream events
// expire at the next Poll or Drain. Run returns a caller-owned slice.
// Referenced payloads follow the backend's own lifetime rules.
//
// [HeapMemory] supplies the default completion buffer. [WithMemory] selects
// a [CompletionMemory] provider such as [BoundedMemory]. Call [Loop.Drain]
// even after completion or failure to return the buffer. [SubscriptionLoop.Drain]
// requests outstanding cancellations and retires local routes. The binding
// remains responsible for native requests, storage and undelivered resources
// until their own release conditions hold.
package takt
