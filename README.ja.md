# takt

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/takt.svg)](https://pkg.go.dev/code.hybscloud.com/takt)
[![Benchmarks](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml/badge.svg)](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml)
[![Coverage Status](https://codecov.io/gh/hayabusa-cloud/takt/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/takt)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | **日本語** | [Français](README.fr.md)

Go で操作を直接実行する方法と、完了通知を受けて処理を進める方法を提供します。

## 概要

takt パッケージは、[kont](https://code.hybscloud.com/kont) の計算を実行し、各操作の応答を受け取った時点で処理を再開する Go ライブラリです。応答はすぐに返ることも、後から届くこともあります。

たとえば、`"ping"` を書き込もうとしたところ、`"pi"` だけでバッファがいっぱいになったとします。最初から書き直すと、先頭の 2 バイトを二重に送ってしまいます。*中断オブジェクト*には、応答待ちの操作と、応答を受け取った後に実行する処理が入っています。呼び出し側はこのオブジェクトを保持し、ディスパッチャは受け入れたバイト数を記録します。空きができたら、次の試行で `"ng"` だけを書き込み、計算には 4 バイト分の応答を一度だけ返します。

複数のリクエストが送信順とは異なる順序で完了しても、`Loop` はトークンを使って各応答を待っている計算を特定できます。1 件のリクエストから複数のイベントが届く場合は、`SubscriptionLoop` が最後のイベントまで購読を維持します。

## インストール

```bash
go get code.hybscloud.com/takt
```

Go 1.27 以降が必要です。例では `fmt`、`code.hybscloud.com/iox`、`code.hybscloud.com/kont`、`code.hybscloud.com/takt` を使います。

## ステップ実行

`Dispatcher` は呼び出しごとに 1 つの操作を試みます。この[メモリ上の書き込み例](write_session_example_test.go#L52)では、`kont.Phantom[int]` で応答の型を宣言します。書き込みごとに新しい `writeMessage` を用意します。ディスパッチャは次に書き込むバイトの位置をそこに記録します。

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

`kont.Expr` に対して `Step` を呼ぶと、計算が結果を返すか中断するまで実行されます。`Advance` はディスパッチャを 1 回呼び出します。ここではバッファに 2 バイト入ります。呼び出しの合間にバッファを空にして、転送処理がその 2 バイトを取り出した状況を再現します。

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

1 回目は元の中断オブジェクトが返ります。2 回目でそのオブジェクトを消費すると、後続の操作がないため nil が返ります。**後続が nil のときに計算結果が確定します。** ディスパッチに成功しても、[2 回の加算の例](example_test.go#L27)のように次の操作が残ることがあります。

返されたポインタを保持し、途中で計算を打ち切るときは `Discard` を呼んでください。1 回目の呼び出しの後で書き込みを打ち切っても、`"pi"` はバッファに残ります。次の書き込みは新しいメッセージの先頭から始まります。

### ディスパッチの結果

[iox](https://code.hybscloud.com/iox) が `Dispatch` の返すエラーを分類し、`Advance` はそのエラーをそのまま返します。ラップされたシグナルも判定の対象です。両方に一致した場合は `ErrWouldBlock` が優先されます。

| ディスパッチ時のエラー | `Advance` または `AdvanceSuspension` | `Exec` または `ExecExpr` |
|---|---|---|
| `nil` | 応答を渡して一度だけ再開 | 計算を再開 |
| `iox.ErrMore` | 応答を渡して一度だけ再開し、やり取りは継続 | 計算を再開 |
| `iox.ErrWouldBlock` | 同じ中断オブジェクトを保持して再試行に備える | バックオフで待ち時間を調整しながら再試行 |
| その他のエラー | 復旧または破棄のために同じ中断オブジェクトを保持 | panic が発生 |

応答を渡せない場合、ディスパッチャはそれまでの進捗を保持します。操作自体の失敗は有効な応答の一部としても伝えられます。たとえば、書き込んだバイト数と書き込みエラーをまとめて返せます。

### 再試行前の許可の確認

相手が許可を取り消した後で、ソケットが再び書き込み可能になることがあります。[許可を確認して書き込む例](write_session_example_test.go#L133)では、[tempo](https://code.hybscloud.com/tempo) で両方の条件を追跡します。試行のたびに [cove/step](https://code.hybscloud.com/cove) の [`step.Observe`](write_session_example_test.go#L117) で最新の観測結果と保留中の書き込みを組み合わせます。

| イベント | 処理 | バッファの内容 |
|---|---|---|
| 許可があり、ソケットが書き込み可能になる | `AdvanceSuspension` が書き込みを試み、`iox.ErrWouldBlock` を返す | `"pi"` |
| 許可が取り消され、バッファが空になり、再び書き込み可能になる | `view.PendingIf` が `false` を返すので、元の中断オブジェクトを保持する | `""` |
| 再び許可される | 確認済みのビューで処理を進め、`next.Suspension == nil` になったら結果を使う | `"ng"` |

確認した条件がディスパッチと計算の再開を終えるまで成立するようにしてください。処理が進まなかったときは、再試行の前に最新の状態で確認し直します。

## ブロッキング実行

呼び出し側が待機できる場合は、クロージャで表した `kont.Eff` を `Exec` で、明示的なフレームを持つ `kont.Expr` を `ExecExpr` で実行できます。ここではバッファに 2 回分の書き込みが収まります。満杯になる場合は、呼び出し側が待っている間に空きを作る仕組みが別途必要です。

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

`Reify` は `Eff` が結果を返すか最初の操作に達するまで実行し、`Expr` を生成します。`Reflect` は `Expr` を `Eff` に変換します。操作が保留中であれば、変換した式、そのコピー、逆変換した計算は 1 回分の呼び出しを共有します。再利用可能なプログラムを繰り返し実行するには、毎回 Reify を呼び直します。

### アプリケーションエラー

`ExecError` と `ExecErrorExpr` は、ディスパッチャを呼ぶ前に型が一致するエラーエフェクトを処理します。戻り値の `kont.Either` は成功時に `Right`、エラーが送出されたときに `Left` になります。ステップ実行には `StepError` と `AdvanceError` を組み合わせます。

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

`StepError` はエラーを送出する操作で計算を中断します。`AdvanceError` は `Left("denied")` を返します。書き込み処理は呼ばれていないので、ディスパッチのエラーは nil です。

## イベントループ

`Loop` は `Submit` と `Poll` を通じて `Backend` を駆動します。これは、バックエンドがリクエストを受け付けて後から完了を通知する *Proactor* パターンです。バックエンドは、アプリケーションのエラーエフェクトを含め、受け取る操作すべてを扱える必要があります。

`NewLoop` には正の容量を指定します。`Loop.Submit` と `SubmitExpr` はプログラムを実行する前にスロットを確保します。満杯ならプログラムを評価せずに `iox.ErrWouldBlock` を返します。成功時は `done` で、結果がすぐに得られたか、操作がローカルキューに入ったかを区別します。既存の中断オブジェクトを渡すには `SubmitSuspension` を使います。エラーが返った場合は呼び出し側が引き続き所有します。

この[例](example_test.go#L95)では、ループにスロットが 2 つありますが、[加算用バックエンド](example_test.go#L43)が保持できる応答は 1 件です。コードは同じファイルの `add` と `queuedArithmetic` を使います。最初のポーリングでループが 2 件の加算を依頼すると、バックエンドは 1 件目を受け付け、2 件目を断ります。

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

呼び出し側が再投入するのは 3 番目のプログラムだけです。これはすぐに `9` を返します。`Ready()` が false でも、2 件目の加算はループが保持しています。最初の応答を取り出したことでバックエンドに空きができたため、次のポーリングで 2 件目を再試行して `7` を返せます。

### 1 回のポーリング

`Poll` はキュー内の操作をバックエンドに渡し、完了通知をまとめて受け取ります。バッチ全体の照合を終えてから、通知順に対象の計算を再開します。`WithMaxCompletions(n)` は操作の依頼数、通知の取得数、計算の再開数にそれぞれ上限を設けます。後続の操作は同じスロットを使い、次回以降のポーリングを待ちます。

| `iox.ErrWouldBlock` の発生箇所 | 次の処理 |
|---|---|
| `Loop.Submit` または `SubmitExpr` | スロットが空いたら、呼び出し側は未実行のプログラムを再投入できる。 |
| `Backend.Submit` | バックエンドは操作を受け付けていない。ループが次回以降のために操作を保持する。 |
| `Backend.Poll` | バッチは空。ループを駆動する側が次のポーリングを予定する。 |
| 照合できた `Completion.Err` | ループが操作を再試行する。前のリクエストは応答を返さず、未報告の進捗も残さずに終了している必要がある。 |

`Pending()` は未完了の計算数を返します。正常なループで `Ready()` が示すのは、新しい仕事または配信待ちの応答があるかどうかです。待機に入る前にバックエンドからの通知を受け取れるようにするか、再試行の期限を設定します。[`Run`](example_test.go#L70) を使うと、バックオフで待ち時間を調整しながら未完了の計算を進め、結果を呼び出し側が所有するスライスにまとめられます。

### 完了通知と失敗

`Token` は処理中のリクエストを一意に識別する必要があります。ループは未知のトークンを無視し、使用中のトークンが再利用されると `ErrLiveTokenReuse` で失敗します。操作の成功時も通常の失敗時も、`Completion.ResumeValue()` から操作のエラーを含む応答を取得します。このメソッドは `Value` を読み取るか、`NewInlineCompletion` に渡されたポインタを含まない 2 ワードをデコードします。デコードでメモリを確保する場合があります。

照合した完了通知が `iox.ErrMore` を含むと、ループは `ErrUnsupportedMultishot` を記録します。同じバッチのそれより前の応答で計算が完了することがあります。`Poll` は完了済みの結果を先に返し、次の呼び出しで保存したエラーを報告します。結果がなければすぐに報告します。`Run` は集めた結果とエラーを一緒に返します。バックエンドのエラーと後処理については[実行時の契約](docs/execution.md)を参照してください。

## 購読

1 件のリクエストから複数のイベントが届く場合は `SubscriptionLoop` を使います。ルート数の上限には正の値を指定し、バッチサイズは `WithMaxStreamCompletions` で制限します。`Subscribe` が成功した時点でバックエンドはルートを受け付けています。空きがなければ、ループはバックエンドを呼ぶ前に `iox.ErrWouldBlock` を返します。

[測定値を返すデータソース](subscription_example_test.go#L15)は、ポーリングごとに 1 件の値を返します。例ではこのファイルの `readings` と `readingSource` を使います。最初の値はゼロです。この実装では、次のポーリングの前に購読を取り消すと 2 件目の値は届きません。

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

`HasValue` で、値がゼロの場合と値がない場合を区別できます。データに関するエラーは `EventErr` が別に伝えます。`StreamCompletion.More` が真ならルートは有効なままで、`Final` は最後のイベントを示します。`Cancel` が成功した後も、最後のイベントを受け取るまでポーリングを続けます。バックエンドによっては取り消し中にも値が届きます。

購読ハンドルは発行元のループだけで使います。`RouteID` はトークンと世代番号の組です。遅れて届いたイベントが新しい購読を終了させないよう、各イベントにリクエストの受付時に割り当てた世代番号を付けます。[ルートの識別と取り消し](docs/execution.md#subscriptions)を参照してください。

## 所有権と記憶領域

ループはポインタで渡し、状態の読み取りも含めてすべての呼び出しを直列化します。コールバックは状態を読み取れます。状態の変更はコールバックが戻るまで待ってください。

| 返されたスライス | 有効期間 |
|---|---|
| `Loop.Poll` の結果 | 次に `Poll`、`Run`、`Drain` のいずれかを呼ぶまで |
| `SubscriptionLoop.Poll` のイベント | 次に `Poll` または `Drain` を呼ぶまで |
| `Loop.Run` の結果 | 呼び出し側が所有 |

残したい要素はコピーします。要素が参照するバッファにはそれぞれの有効期間があります。失敗した後も `Drain` を呼んでください。ローカルの資源が解放され、最初の致命的なエラーは `Failed()` から引き続き取得できます。`Pending() == 0` でも、バックエンドのアダプタはネイティブのリクエストを最後まで処理し、関連する記憶領域を解放する必要があります。

### 完了通知用のメモリ

`NewLoop` はデフォルトで `HeapMemory` を使います。`WithMemory` を使えば、プロバイダをポインタで共有したり、独自の `CompletionMemory` を指定したりできます。次のループでは最大 128 件の計算を保持し、ポーリングの各段階で最大 64 件を処理します。プールには 4 個のバッファを保持できます。

```go
pool := takt.NewBoundedMemory(takt.WithPoolCapacity(4))
loop := takt.NewLoop[*queuedArithmetic, int](
	&queuedArithmetic{}, 128,
	takt.WithMemory(pool),
	takt.WithMaxCompletions(64),
)
defer loop.Drain()
```

`BoundedMemory` はプールに保持する標準サイズのバッファ数を制限します。1 個あたりの上限は 512 KiB です。プールに空きがない場合や要求サイズが大きい場合には追加のメモリを確保できます。使用中のループにはそれぞれ専用のバッファが必要です。[記憶領域の要件](docs/execution.md#completion-storage-and-native-resources)と[性能ガイド](docs/performance.md)も参照してください。

## 実行例の確認

モジュールのルートで実行例の出力を確認できます。

```bash
GOWORK=off go test -run '^Example' -v .
```

[API リファレンス](https://pkg.go.dev/code.hybscloud.com/takt) · [検証](docs/verification.md)

## 参考文献

- Tarmo Uustalu and Varmo Vene. 2008. Comonadic Notions of Computation. *Electronic Notes in Theoretical Computer Science* 203, 5 (June 2008), 263–284. https://doi.org/10.1016/j.entcs.2008.05.029
- Gordon D. Plotkin and Matija Pretnar. 2009. Handlers of Algebraic Effects. In *Proc. 18th European Symposium on Programming (ESOP '09)*. LNCS 5502, 80–94. https://doi.org/10.1007/978-3-642-00590-9_7
- Andrej Bauer and Matija Pretnar. 2015. Programming with Algebraic Effects and Handlers. *Journal of Logical and Algebraic Methods in Programming* 84, 1 (Jan. 2015), 108–123. https://arxiv.org/abs/1203.1539
- Daniel Leijen. 2017. Type Directed Compilation of Row-Typed Algebraic Effects. In *Proc. 44th ACM SIGPLAN Symposium on Principles of Programming Languages (POPL '17)*. 486–499. https://doi.org/10.1145/3009837.3009872
- Danel Ahman and Andrej Bauer. 2020. Runners in Action. In *Proc. 29th European Symposium on Programming (ESOP '20)*. LNCS 12075, 29–55. https://arxiv.org/abs/1910.11629
- Daniel Hillerström, Sam Lindley, and Robert Atkey. 2020. Effect Handlers via Generalised Continuations. *Journal of Functional Programming* 30 (2020), e5. https://bentnib.org/handlers-cps-journal.pdf

## ライセンス

MIT ライセンス。詳細は [LICENSE](LICENSE) を参照してください。

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
