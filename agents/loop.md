# Drive one-shot requests

Use `NewLoop` when each accepted operation will retire with a single completion. Choose a positive capacity for unfinished computations. Use `WithMaxCompletions` to bound offers, observations and resumptions separately per poll. A successor keeps its computation’s slot.

| Where `iox.ErrWouldBlock` occurs | Who acts next |
|---|---|
| `Loop.Submit` or `SubmitExpr` | The caller can submit the program later. No part ran. |
| `Loop.SubmitSuspension` | The caller still owns the pending pointer on any error. |
| `Backend.Submit` | The backend accepted nothing. The loop queues the same operation for another poll. |
| `Backend.Poll` | The backend has no batch. The driver arranges the next poll. |
| Matched `Completion.Err` | The loop can retry only if the old request retired without a reply or hidden partial progress. |

On successful admission, consume an immediate result when `done` is true. Otherwise drive the loop. In the [two-slot example](../example_test.go#L95), the caller resubmits only the third program. The loop still owns the second when `Pending() == 1` and `Ready() == false`. Before parking, arrange a backend wake or retry deadline and account for cleanup.

Keep each live token unique. Deliver a valid `Completion.ResumeValue()` even for an operation failure. Ensure required permissions hold through delivery. Keep an independent owner for undelivered resources if [a batch fails](../docs/execution.md#one-shot-computations).

Copy results before the next `Poll`, `Run` or `Drain`. `Run` collects a caller-owned slice. Both paths leave referenced buffers subject to their own release conditions.

```bash
go test -run '^(ExampleLoop.*|TestCapacityRefusalDoesNotEvaluateOrConsume|TestTerminalWouldBlockIsDeferred|TestPollReturnsResultsBeforeStoredFatal)$' -v .
```
