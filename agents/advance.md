# Advance a suspended operation

Use `Step` for a `kont.Expr`. For a `kont.Eff`, start with `kont.Step` or convert it with `takt.Reify`. A pending reified expression and its copies share one invocation. Give the returned suspension pointer one owner.

1. If the suspension is nil, use the result. Otherwise call `Advance` with the pending operation’s dispatcher. Keep the returned suspension even on error.
2. Classify the dispatch error with `iox.Classify`. On success or `ErrMore`, the reply has consumed this suspension. Continue with the returned successor, if any. On `ErrWouldBlock`, arrange a wake and retry the same suspension. On failure, decide whether to recover or call `Discard` on the pending handle.
3. Keep any partial transfer in the dispatcher. In the [write example](../write_session_example_test.go), the buffer accepts `"pi"` and holds offset 2. The next attempt starts at `"ng"`.

For a guarded operation, update `tempo.Both` only for events matching the current route and generation. Pass a fresh observation and the pending pointer to `cove.CheckSuspension`. If the check fails, keep the original pointer. If it passes, protect the conditions through `AdvanceSuspension` and save `next.Suspension`. Check again on retry. Writability alone cannot restore a revoked grant.

For application errors, pair `StepError` with `AdvanceError`. For a checked view, assign the returned pointer to `view.Suspension` and keep `view.Ctx`. A matching throw ends the computation with `Left`.

```bash
go test -run '^(ExampleAdvance.*|TestGuardedWriteRetry|TestAdvanceErrorThrow)$' -v .
```
