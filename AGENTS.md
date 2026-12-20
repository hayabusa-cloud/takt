# takt

Package takt runs Go computations that can suspend for an operation’s reply. Choose who will drive the next step.

- [Dispatch one operation](agents/advance.md) with `Step` and `Advance` when your code controls retries or checks permission. Use `Exec` or `ExecExpr` if the caller can wait.
- [Drive one-shot requests](agents/loop.md) with `Loop` when a backend accepts requests and returns replies by token. A successful submission to the loop can still be waiting for backend capacity.
- [Follow a subscription](agents/subscriptions.md) with `SubscriptionLoop` when one request can produce multiple events. Keep the route until its final event or local disposal.

Give each loop one owner. Pass it by pointer and serialize all access, including status reads. Callbacks may read status. Wait until they return before changing loop state. Call `Drain` even after failure. The backend binding owns outstanding native work and borrowed storage through retirement. [Execution contract](docs/execution.md)

## Working with the stack

- Use [iox](https://code.hybscloud.com/iox) to classify the outcome after accounting for any bytes transferred.
- Use [kont](https://code.hybscloud.com/kont) to describe an operation and suspend the computation for its reply.
- Use [tempo](https://code.hybscloud.com/tempo) to track what earlier events imply for the next attempt.
- Use [cove](https://code.hybscloud.com/cove) to check current requirements before acting on a suspension.
- Use [takt](README.md) to dispatch an operation or route a completion to its waiting computation.
- Use [sess](https://code.hybscloud.com/sess) to specify which exchange with a peer comes next.

For complex code tasks, use [Koto](https://code.hybscloud.com/Koto) to lift the specification, design and reduce the solution, prove essential properties and compile the supported parts to Go with `code.hybscloud.com`.

## Check the examples

From the module root with Go 1.27 or later, run the [partial write](write_session_example_test.go), [queued requests](example_test.go) and [subscription](subscription_example_test.go).

```bash
GOWORK=off go test -run '^Example' -v .
```

## Contributing

Use black-box tests in `package takt_test`. Keep the five READMEs aligned with the examples and GoDoc. Run `sh verify.sh` with the [required tools](docs/verification.md). See [performance](docs/performance.md) for allocation checks and [proof scope](proofs/README.md) for the bounded model.
