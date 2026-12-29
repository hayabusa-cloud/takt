# takt

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/takt.svg)](https://pkg.go.dev/code.hybscloud.com/takt)
[![Benchmarks](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml/badge.svg)](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml)
[![Coverage Status](https://codecov.io/gh/hayabusa-cloud/takt/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/takt)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | **简体中文** | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

在 Go 中直接调度操作，或根据完成通知推进计算。

## 概述

Go 语言的 takt 包用于运行 [kont](https://code.hybscloud.com/kont) 计算。计算中的操作既可以立即返回应答，也可以稍后完成。

假设要写入 `"ping"`，但缓冲区只容得下 `"pi"`。如果从头重写，前两个字节就会发送两次。*挂起对象*保存着等待应答的操作以及收到应答后要继续执行的计算。调用方保留这个对象，调度器则记住已经接收的字节数。缓冲区有了空间后，下一次尝试只写入 `"ng"`，整个计算收到一次应答，得知四个字节已全部写入。

多个请求也可以按不同于提交的顺序完成。`Loop` 通过令牌找到等待各个应答的计算。如果一个请求会产生一系列事件，`SubscriptionLoop` 会保留该订阅，直到收到最后一个事件。

## 安装

```bash
go get code.hybscloud.com/takt
```

需要 Go 1.27 或更高版本。示例使用 `fmt`、`code.hybscloud.com/iox`、`code.hybscloud.com/kont` 和 `code.hybscloud.com/takt`。

## 单步执行

`Dispatcher` 每次尝试执行一个操作。在这个[内存写入示例](write_session_example_test.go#L52)中，`kont.Phantom[int]` 声明了应答类型。每次写入都要创建一个新的 `writeMessage`。调度器在其中记录下一个待写入字节的位置。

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

对 `kont.Expr` 调用 `Step`，计算会一直运行到返回结果或挂起。每次调用 `Advance` 都会调用一次调度器。这里的缓冲区只能容纳两个字节。两次调用之间清空缓冲区，模拟传输层取走这些字节。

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

第一次调用返回原来的挂起对象。第二次调用将其消耗，返回的后继对象为 nil。**后继对象为 nil 时，才能使用计算的最终结果。** 一次调度成功后，仍可能有下一个操作等待执行，参见[两次加法](example_test.go#L27)。

保留返回的指针，放弃计算时对仍挂起的对象调用 `Discard`。第一次调用后放弃写入，缓冲区中仍保留着 `"pi"`。下一次写入从新消息的第一个字节开始。

### 调度结果

[iox](https://code.hybscloud.com/iox) 对 `Dispatch` 返回的错误进行分类。`Advance` 原样返回该错误。分类时也会识别包装过的信号，同时匹配两个信号时以 `ErrWouldBlock` 为准。

| 调度错误 | `Advance` 或 `AdvanceSuspension` | `Exec` 或 `ExecExpr` |
|---|---|---|
| `nil` | 用应答恢复一次计算 | 恢复计算 |
| `iox.ErrMore` | 用应答恢复一次计算，交互仍在继续 | 恢复计算 |
| `iox.ErrWouldBlock` | 保留原挂起对象，等待重试 | 自适应退避后重试 |
| 其他错误 | 保留原挂起对象，以便恢复或放弃 | 触发 panic |

如果暂时无法交付应答，调度器要保留已完成的部分。操作本身的失败也可以放在有效应答中，例如将写入的字节数和写入错误一起返回。

### 重试前的权限检查

对端撤销许可后，套接字仍可能再次变为可写。[带权限检查的写入示例](write_session_example_test.go#L133)用 [tempo](https://code.hybscloud.com/tempo) 跟踪这两个条件。每次尝试前，用 [cove/step](https://code.hybscloud.com/cove) 的 [`step.Observe`](write_session_example_test.go#L117) 将最新的观测结果与挂起的写入操作配对。

| 事件 | 操作 | 缓冲区内容 |
|---|---|---|
| 对端已授权，套接字可写 | `AdvanceSuspension` 尝试写入，返回 `iox.ErrWouldBlock` | `"pi"` |
| 对端撤销许可，缓冲区清空，套接字再次可写 | `view.PendingIf` 返回 `false`，保留原挂起对象 | `""` |
| 对端重新授权 | 推进检查通过的视图，在 `next.Suspension == nil` 时使用结果 | `"ng"` |

从检查通过到调度和恢复计算结束，都要确保条件仍然成立。一次尝试受阻后，重试前应根据最新状态重新检查。

## 阻塞执行

调用方可以等待时，用 `Exec` 运行基于闭包的 `kont.Eff`，用 `ExecExpr` 运行带有显式执行帧的 `kont.Expr`。这里的缓冲区足以容纳两次写入。如果缓冲区已满，就需要有其他机制在调用方等待时腾出空间。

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

`Reify` 将 `Eff` 运行到首次返回或遇到第一个操作，生成 `Expr`。`Reflect` 将 `Expr` 转换为 `Eff`。如果转换时计算仍处于挂起状态，生成的表达式、它的副本及其转换回去的计算共享同一次调用。对于可以重复运行的程序，每次运行都要重新调用 Reify。

### 应用错误

`ExecError` 和 `ExecErrorExpr` 在调用调度器之前处理类型匹配的错误效应。它们返回 `kont.Either`，成功时为 `Right`，抛出错误时为 `Left`。手动单步执行时，将 `StepError` 与 `AdvanceError` 配合使用。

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

`StepError` 在抛出错误的操作处挂起计算。`AdvanceError` 返回 `Left("denied")`。写入逻辑没有运行，因此调度错误为 nil。

## 事件循环

`Loop` 通过 `Submit` 和 `Poll` 驱动 `Backend`。这就是 *Proactor* 模式，后端先接受请求，随后报告完成结果。后端需要支持收到的各类操作，包括应用错误效应。

为 `NewLoop` 指定正容量。`Loop.Submit` 和 `SubmitExpr` 在运行程序前先预留一个槽位。如果槽位已满，循环直接返回 `iox.ErrWouldBlock`，程序尚未执行。提交成功后，`done` 为真表示程序已立即返回结果，为假表示操作已在本地排队。若要移交已有的挂起对象，调用 `SubmitSuspension`。如果调用返回错误，挂起对象仍归调用方所有。

在这个[示例](example_test.go#L95)中，循环有两个槽位，而[加法后端](example_test.go#L43)只能暂存一个应答。下面的代码使用该文件中的 `add` 和 `queuedArithmetic`。第一次轮询时，循环向后端提交两个加法操作。后端接受第一个，拒绝第二个。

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

调用方只需重新提交第三个程序。它会立即返回 `9`。即使 `Ready()` 为假，第二个加法操作仍由循环保管。取走第一个应答后，后端就有了空位。下一次轮询可以重试第二个加法操作并返回 `7`。

### 一轮轮询

每次 `Poll` 先提交队列中的操作，收集一批完成通知，完成整批匹配后，再按收到通知的顺序恢复相应的计算。`WithMaxCompletions(n)` 分别限制每轮提交、观察和恢复的数量。后继操作沿用原来的槽位，等待下一轮轮询。

| 出现 `iox.ErrWouldBlock` 的位置 | 后续处理 |
|---|---|
| `Loop.Submit` 或 `SubmitExpr` | 有空闲槽位后，调用方可以重新提交尚未执行的程序。 |
| `Backend.Submit` | 后端未接受本次请求。循环保留该操作，等待下次轮询。 |
| `Backend.Poll` | 本批为空。驱动程序安排下一次轮询。 |
| 匹配到的 `Completion.Err` | 循环会重试。此时旧请求必须已经结束，没有应答，也没有未报告的部分进度。 |

`Pending()` 统计尚未完成的计算。循环正常时，`Ready()` 表示有新工作或有应答等待交付。进入等待前，安排由后端唤醒，或设定重试期限。也可以用 [`Run`](example_test.go#L70) 推进剩余工作，在等待时自动调整退避时间，将结果收集到归调用方所有的切片中。

### 完成通知与失败

每个 `Token` 必须唯一标识一个仍在处理的请求。循环会跳过未知令牌。如果后端重复使用仍然有效的令牌，循环会以 `ErrLiveTokenReuse` 失败。无论操作成功还是发生普通错误，`Completion.ResumeValue()` 都会提供应答，其中应包含操作错误。它读取 `Value`，或解码传给 `NewInlineCompletion` 的两个非指针字。解码可能分配内存。

如果匹配到的完成通知带有 `iox.ErrMore`，循环就会记录 `ErrUnsupportedMultishot`。同一批中排在它之前的应答仍可能让计算完成。`Poll` 先返回已完成的结果，下次调用时再报告保存的错误。若没有结果，则立即报告错误。`Run` 会一并返回收集到的结果和错误。后端错误和资源清理详见[执行约定](docs/execution.md)。

## 订阅

当一个请求可以产生多个事件时，使用 `SubscriptionLoop`。将路由容量设为正数，用 `WithMaxStreamCompletions` 限制批大小。`Subscribe` 成功意味着后端已接受该路由。容量已满时，循环在调用后端之前就会返回 `iox.ErrWouldBlock`。

[读数源](subscription_example_test.go#L15)每轮报告一个读数。示例使用该文件中的 `readings` 和 `readingSource`。第一个读数是零。在这个实现中，如果在下次轮询前取消订阅，就不会再收到第二个读数。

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

`HasValue` 区分读数为零和没有读数两种情况。`EventErr` 独立报告与数据有关的错误。`StreamCompletion.More` 表示路由仍然有效，`Final` 标记该路由的最后一个事件。`Cancel` 成功后，继续轮询直到收到最后一个事件。其他后端在取消期间可能仍会交付数据。

订阅句柄只能用于创建它的循环。`RouteID` 由令牌和代次组成。每个事件都必须携带提交请求时分配的代次，以免迟到的事件终止新一代订阅。参见[路由标识与取消](docs/execution.md#subscriptions)。

## 所有权与存储

通过指针传递循环，所有调用都要串行执行，包括读取状态。回调可以读取状态。需要更改循环状态时，等回调返回后再操作。

| 返回的切片 | 有效期 |
|---|---|
| `Loop.Poll` 的结果 | 到下次调用 `Poll`、`Run` 或 `Drain` 为止 |
| `SubscriptionLoop.Poll` 的事件 | 到下次调用 `Poll` 或 `Drain` 为止 |
| `Loop.Run` 的结果 | 归调用方所有 |

需要保留的条目应及时复制。条目所引用的缓冲区有各自的生命周期。即使发生故障，也要调用 `Drain`。它释放本地资源，`Failed()` 仍会返回第一个致命错误。即使 `Pending() == 0`，后端适配层也必须处理完原生请求并释放相关存储。

### 完成通知缓冲区

`NewLoop` 默认使用 `HeapMemory`。通过 `WithMemory` 可以让多个循环共享同一个提供者指针，也可以传入自定义的 `CompletionMemory`。下面的循环允许同时保留 128 个未完成的计算，每个轮询阶段最多处理 64 项，缓冲池可保留四个缓冲区。

```go
pool := takt.NewBoundedMemory(takt.WithPoolCapacity(4))
loop := takt.NewLoop[*queuedArithmetic, int](
	&queuedArithmetic{}, 128,
	takt.WithMemory(pool),
	takt.WithMaxCompletions(64),
)
defer loop.Drain()
```

`BoundedMemory` 限制池中保留的默认缓冲区数量，每个缓冲区的空间预算为 512 KiB。池耗尽或请求过大时可能分配额外存储。每个仍在使用的循环都需要独占的缓冲区。参见[存储要求](docs/execution.md#completion-storage-and-native-resources)和[性能指南](docs/performance.md)。

## 运行示例

在模块根目录中运行示例，核对输出。

```bash
GOWORK=off go test -run '^Example' -v .
```

[API 参考](https://pkg.go.dev/code.hybscloud.com/takt) · [验证](docs/verification.md)

## 参考文献

- Tarmo Uustalu and Varmo Vene. 2008. Comonadic Notions of Computation. *Electronic Notes in Theoretical Computer Science* 203, 5 (June 2008), 263–284. https://doi.org/10.1016/j.entcs.2008.05.029
- Gordon D. Plotkin and Matija Pretnar. 2009. Handlers of Algebraic Effects. In *Proc. 18th European Symposium on Programming (ESOP '09)*. LNCS 5502, 80–94. https://doi.org/10.1007/978-3-642-00590-9_7
- Andrej Bauer and Matija Pretnar. 2015. Programming with Algebraic Effects and Handlers. *Journal of Logical and Algebraic Methods in Programming* 84, 1 (Jan. 2015), 108–123. https://arxiv.org/abs/1203.1539
- Daniel Leijen. 2017. Type Directed Compilation of Row-Typed Algebraic Effects. In *Proc. 44th ACM SIGPLAN Symposium on Principles of Programming Languages (POPL '17)*. 486–499. https://doi.org/10.1145/3009837.3009872
- Danel Ahman and Andrej Bauer. 2020. Runners in Action. In *Proc. 29th European Symposium on Programming (ESOP '20)*. LNCS 12075, 29–55. https://arxiv.org/abs/1910.11629
- Daniel Hillerström, Sam Lindley, and Robert Atkey. 2020. Effect Handlers via Generalised Continuations. *Journal of Functional Programming* 30 (2020), e5. https://bentnib.org/handlers-cps-journal.pdf

## 许可证

MIT 许可证。详见 [LICENSE](LICENSE)。

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
