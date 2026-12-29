# Advance a suspended operation

Use `Step` for a `kont.Expr`. For a `kont.Eff`, start with `kont.Step` or convert it with `takt.Reify`. A pending reified expression and its copies share one invocation. Give the returned suspension pointer one owner.

1. If the suspension is nil, use the result. Otherwise call `Advance` with the pending operation’s dispatcher. Keep the returned suspension even on error.
2. Classify the dispatch error with `iox.Classify`. On success or `ErrMore`, the reply has consumed this suspension. Continue with the returned successor, if any. On `ErrWouldBlock`, arrange a wake and retry the same suspension. On failure, decide whether to recover or call `Discard` on the pending handle.
3. Track partial progress separately for each operation. In the [write example](../write_session_example_test.go), the dispatcher saves offset 2 on the message after accepting `"pi"`. A retry starts at `"ng"`. If you discard the suspension, the accepted bytes remain in the buffer. Start each new write with a fresh `writeMessage`.

For a guarded operation, update `tempo.Both` only for events matching the current route and generation. Pair a fresh observation and the pending pointer with `step.Observe` from `code.hybscloud.com/cove/step`. Call `view.PendingIf` on that pair. If the check fails, keep the original pointer. If it passes, protect the conditions through `AdvanceSuspension` and save `next.Suspension`. Check again on retry. Writability alone cannot restore a revoked grant.

For application errors, `StepError` suspends at the first operation, including a throw. Pass the pending pointer to `AdvanceError`. A matching throw ends the computation with `Left` and a nil dispatch error. For a checked view, assign the returned pointer to `view.Suspension` and keep `view.Ctx`. Read the [application result](../docs/execution.md#application-errors) only when the pointer is nil.

```bash
go test -run '^(ExampleAdvance.*|TestGuardedWriteRetry|TestAdvanceErrorThrow)$' -v .
```
