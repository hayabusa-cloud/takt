# Follow a subscription

Choose `SubscriptionLoop` for many observations of one request. A new operation after a reply still fits the [one-shot loop](loop.md).

1. Call `Subscribe` with an available route slot. Success means the backend accepted the route. Keep the handle with the issuing loop. Each completion must carry the token and generation assigned at submission.
2. On each `Poll`, read `Value` when `HasValue` is true, handle `EventErr` independently and use `Final` to decide whether the route has ended. A zero value can be a reading. A final event can also carry a reading.
3. To stop early, call `Cancel`. A refusal leaves cancellation with the caller. After acceptance, keep polling for the final event. A copied handle stays nonzero after retirement.
4. Copy any events needed past the next `Poll` or `Drain`. Before releasing a payload, check its own borrowing rules. On local disposal the binding must handle refused cancellations and late resources.

The [reading source](../subscription_example_test.go) reports zero, accepts cancellation and emits an empty final event. When reusing a token, change the generation while an older handle or completion can still reach the loop. Test that a stale event cannot end the replacement route.

```bash
go test -run '^(ExampleSubscriptionLoop|TestSubscriptionLoop(CancelPreservesRouteUntilTerminal|LivePayloadErrorKeepsRoute|TokenReuse))$' -v .
```
