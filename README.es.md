# takt

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/takt.svg)](https://pkg.go.dev/code.hybscloud.com/takt)
[![Benchmarks](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml/badge.svg)](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml)
[![Coverage Status](https://codecov.io/gh/hayabusa-cloud/takt/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/takt)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | **Español** | [日本語](README.ja.md) | [Français](README.fr.md)

Despacho directo y ejecución por notificaciones de finalización en Go.

## Descripción general

El paquete takt es una biblioteca de Go que ejecuta cálculos de [kont](https://code.hybscloud.com/kont) cuyas operaciones pueden responder de inmediato o completarse más tarde.

Supongamos que al escribir `"ping"` solo caben los dos primeros bytes, `"pi"`, en el búfer. Si se repite la escritura desde el principio, esos bytes se envían dos veces. Una *suspensión* conserva la operación pendiente y el resto del cálculo. El código que inició la escritura guarda la suspensión y el despachador recuerda cuántos bytes aceptó. Cuando vuelve a haber espacio, el siguiente intento escribe `"ng"` y el cálculo recibe una sola respuesta por los cuatro bytes.

El mismo principio se aplica cuando varias solicitudes se completan en distinto orden. `Loop` usa un identificador para asociar cada respuesta con el cálculo que la espera. Si una sola solicitud genera una serie de eventos, `SubscriptionLoop` mantiene la suscripción activa hasta el último evento.

## Instalación

```bash
go get code.hybscloud.com/takt
```

Se necesita Go 1.27 o posterior. Los ejemplos usan `fmt`, `code.hybscloud.com/iox`, `code.hybscloud.com/kont` y `code.hybscloud.com/takt`.

## Ejecución paso a paso

Un `Dispatcher` intenta ejecutar una operación por llamada. En este [ejemplo de escritura en memoria](write_session_example_test.go#L52), `kont.Phantom[int]` declara el tipo de la respuesta. Cree un `writeMessage` para cada escritura. El despachador guarda en él la posición del siguiente byte que debe escribir.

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

Al llamar a `Step` con una expresión `kont.Expr`, el cálculo avanza hasta que devuelve un resultado o se suspende. Cada llamada a `Advance` invoca al despachador una vez. El búfer tiene espacio para dos bytes. Vaciarlo entre llamadas simula que la capa de transporte ha retirado esos bytes.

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

La primera llamada devuelve la suspensión original. La segunda la consume y devuelve nil en lugar de una nueva suspensión. **El resultado es definitivo cuando la suspensión devuelta es nil.** Incluso si el despacho tiene éxito, puede quedar otra operación pendiente, como en el [ejemplo de las dos sumas](example_test.go#L27).

Conserve el puntero devuelto y llame a `Discard` si decide abandonar el cálculo pendiente. Si abandona la escritura tras la primera llamada, `"pi"` permanece en el búfer. La siguiente escritura comienza con el primer byte de su propio mensaje.

### Resultados del despacho

[iox](https://code.hybscloud.com/iox) clasifica el error de `Dispatch`. `Advance` lo devuelve sin modificar. La clasificación reconoce las señales incluso dentro de otros errores. Si coinciden ambas señales, prevalece `ErrWouldBlock`.

| Error de despacho | `Advance` o `AdvanceSuspension` | `Exec` o `ExecExpr` |
|---|---|---|
| `nil` | Reanuda una vez con la respuesta | Reanuda el cálculo |
| `iox.ErrMore` | Reanuda una vez y la interacción sigue activa | Reanuda el cálculo |
| `iox.ErrWouldBlock` | Conserva la suspensión para otro intento | Espera con pausas adaptativas y vuelve a intentarlo |
| Otro error | Conserva la suspensión para recuperarse o descartarla | Provoca un panic |

Si todavía no puede entregar una respuesta, el despachador conserva el progreso parcial. Una respuesta válida también puede indicar un fallo de la operación, por ejemplo con el número de bytes escritos y un error de escritura.

### Permiso para volver a intentarlo

El socket puede volver a admitir escrituras después de que el otro extremo haya revocado el permiso. El [ejemplo de escritura con control de permisos](write_session_example_test.go#L133) sigue ambas condiciones con [tempo](https://code.hybscloud.com/tempo). Antes de cada intento, [`step.Observe`](write_session_example_test.go#L117) de [cove/step](https://code.hybscloud.com/cove) asocia la observación más reciente con la escritura pendiente.

| Evento | Acción | Contenido del búfer |
|---|---|---|
| Hay permiso y el socket admite escrituras | `AdvanceSuspension` intenta escribir y devuelve `iox.ErrWouldBlock` | `"pi"` |
| Se revoca el permiso, se vacía el búfer y el socket vuelve a admitir escrituras | `view.PendingIf` devuelve `false`, por lo que se conserva la suspensión original | `""` |
| Se restablece el permiso | Avanzar con la vista validada y usar el resultado cuando `next.Suspension == nil` | `"ng"` |

Las condiciones comprobadas deben mantenerse durante el despacho y la reanudación. Si un intento se bloquea, compruébelas de nuevo con el estado más reciente antes de reintentar la operación.

## Ejecución bloqueante

Si el código que llama puede esperar, `Exec` ejecuta un `kont.Eff` basado en cierres y `ExecExpr` ejecuta una expresión `kont.Expr` con marcos explícitos. Aquí caben las dos escrituras. Si el búfer se llenara, haría falta otro mecanismo para liberar espacio durante la espera.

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

`Reify` ejecuta un `Eff` hasta que devuelve un resultado o encuentra la primera operación y produce una expresión `Expr`. `Reflect` convierte una `Expr` en un `Eff`. Si queda una operación pendiente, la expresión resultante, sus copias y su conversión inversa comparten una sola invocación. Para cada ejecución de un programa reutilizable, vuelva a llamar a Reify.

### Errores de la aplicación

`ExecError` y `ExecErrorExpr` procesan los efectos de error del tipo indicado antes de invocar al despachador. Devuelven un `kont.Either` con `Right` si el cálculo termina con éxito o `Left` si lanza un error. Para avanzar paso a paso, combine `StepError` con `AdvanceError`.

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

`StepError` suspende el cálculo al llegar a la operación que lanza el error. `AdvanceError` devuelve `Left("denied")` con un error de despacho nulo porque nunca se ejecutó la escritura.

## Bucle de eventos

`Loop` controla un `Backend` mediante `Submit` y `Poll`. Es el patrón *Proactor*. El backend acepta una solicitud e informa más tarde de su finalización. Debe admitir las operaciones que reciba, incluidos los efectos de error de la aplicación.

Pase una capacidad positiva a `NewLoop`. `Loop.Submit` y `SubmitExpr` reservan una plaza antes de ejecutar el programa. Si no hay plazas, el bucle devuelve `iox.ErrWouldBlock` sin evaluarlo. En caso de éxito, `done` distingue un resultado inmediato de una operación en la cola local. Use `SubmitSuspension` para transferir una suspensión existente. Si la llamada devuelve un error, la suspensión sigue en poder de quien hizo la llamada.

En este [ejemplo](example_test.go#L95), el bucle tiene dos plazas y el [backend aritmético](example_test.go#L43) solo puede guardar una respuesta. El fragmento usa `add` y `queuedArithmetic` de ese archivo. En la primera ronda, el bucle ofrece ambas sumas al backend, que acepta la primera y rechaza la segunda.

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

Solo hay que volver a enviar el tercer programa, que devuelve `9` de inmediato. El bucle conserva la segunda suma incluso cuando `Ready()` devuelve false. Al recoger la primera respuesta se libera espacio en el backend, así que el bucle puede reintentar la segunda suma en la ronda siguiente y devolver `7`.

### Una ronda de sondeo

Cada llamada a `Poll` ofrece las operaciones en cola, recoge un lote de notificaciones, asocia cada una con su solicitud y reanuda los cálculos correspondientes en orden de llegada. `WithMaxCompletions(n)` limita por separado las ofertas, las notificaciones y las reanudaciones. La operación siguiente conserva la plaza y espera a otra ronda.

| Dónde aparece `iox.ErrWouldBlock` | Paso siguiente |
|---|---|
| `Loop.Submit` o `SubmitExpr` | Se puede volver a enviar el programa intacto cuando quede una plaza libre. |
| `Backend.Submit` | El backend no ha aceptado la operación. El bucle la conserva para otra ronda. |
| `Backend.Poll` | El lote está vacío. El código que controla el bucle programa otro sondeo. |
| `Completion.Err` de una solicitud identificada | El bucle vuelve a intentar la operación. La solicitud anterior debe haber terminado sin respuesta ni progreso parcial pendiente de comunicar. |

`Pending()` cuenta los cálculos sin terminar. Mientras el bucle funciona sin fallos, `Ready()` indica si hay trabajo nuevo o respuestas por entregar. Antes de esperar, prevea una notificación del backend o un plazo para el siguiente intento. [`Run`](example_test.go#L70) permite avanzar con pausas adaptativas y recoger los resultados en un slice que pertenece a quien hizo la llamada.

### Finalizaciones y fallos

Cada `Token` debe identificar una sola solicitud activa. El bucle ignora los identificadores desconocidos y falla con `ErrLiveTokenReuse` si se repite uno activo. Tanto en caso de éxito como de fallo ordinario de la operación, `Completion.ResumeValue()` proporciona la respuesta, incluido cualquier error de la operación. Lee `Value` o decodifica las dos palabras sin punteros que recibe `NewInlineCompletion`. La decodificación puede reservar memoria.

Si una notificación asociada a una solicitud activa lleva `iox.ErrMore`, el bucle registra `ErrUnsupportedMultishot`. Las respuestas anteriores del lote aún pueden completar sus cálculos. `Poll` devuelve primero los resultados terminados y comunica el error en la llamada siguiente. Si no hay resultados, lo comunica de inmediato. `Run` devuelve juntos los resultados y el error. El [contrato de ejecución](docs/execution.md) detalla los errores del backend y la liberación de recursos.

## Suscripciones

Use `SubscriptionLoop` si una solicitud puede generar varios eventos. Indique una capacidad positiva de rutas y limite el tamaño del lote con `WithMaxStreamCompletions`. Si `Subscribe` tiene éxito, el backend ya ha aceptado la ruta. Si no quedan plazas, el bucle devuelve `iox.ErrWouldBlock` antes de llamar al backend.

La [fuente de lecturas](subscription_example_test.go#L15) entrega una lectura por sondeo. El ejemplo usa `readings` y `readingSource` de ese archivo. La primera lectura vale cero. En esta fuente, cancelar antes del siguiente sondeo suprime la segunda lectura.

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

`HasValue` distingue un cero de la ausencia de lectura. `EventErr` indica por separado un error en los datos. `StreamCompletion.More` mantiene activa la ruta y `Final` marca el último evento. Si `Cancel` tiene éxito, siga sondeando hasta recibir el evento final. Otros backends pueden seguir entregando valores durante la cancelación.

Use cada suscripción solo con el bucle que la emitió. Un `RouteID` combina un identificador y una generación. Cada evento debe llevar la generación asignada al enviar la solicitud para evitar que un evento tardío cierre una suscripción posterior. Véase [identidad y cancelación de rutas](docs/execution.md#subscriptions).

## Propiedad y almacenamiento

Pase cada bucle por puntero y serialice todas las llamadas, incluidas las consultas de estado. Los callbacks pueden consultar el estado. Espere a que terminen antes de modificarlo.

| Slice devuelto | Vigencia |
|---|---|
| Resultados de `Loop.Poll` | Hasta la siguiente llamada a `Poll`, `Run` o `Drain` |
| Eventos de `SubscriptionLoop.Poll` | Hasta la siguiente llamada a `Poll` o `Drain` |
| Resultados de `Loop.Run` | Pertenecen a quien hizo la llamada |

Copie las entradas que necesite conservar. Los búferes a los que hagan referencia tienen su propio ciclo de vida. Llame a `Drain` incluso tras un fallo. Libera los recursos locales y conserva el primer error fatal en `Failed()`. Aunque `Pending() == 0`, el adaptador del backend debe seguir atendiendo las solicitudes nativas hasta poder liberar su almacenamiento.

### Memoria para las notificaciones

`NewLoop` usa `HeapMemory` de forma predeterminada. Con `WithMemory` se puede compartir un proveedor por puntero o usar una implementación propia de `CompletionMemory`. Este bucle admite 128 cálculos pendientes, limita cada fase del sondeo a 64 entradas y usa una reserva de cuatro búferes.

```go
pool := takt.NewBoundedMemory(takt.WithPoolCapacity(4))
loop := takt.NewLoop[*queuedArithmetic, int](
	&queuedArithmetic{}, 128,
	takt.WithMemory(pool),
	takt.WithMaxCompletions(64),
)
defer loop.Drain()
```

`BoundedMemory` limita el número de búferes de tamaño predeterminado que conserva. Cada uno dispone de un presupuesto de 512 KiB. Si la reserva se agota o una solicitud supera ese tamaño, puede asignarse más memoria. Cada bucle activo necesita un búfer exclusivo. Véanse los [requisitos de almacenamiento](docs/execution.md#completion-storage-and-native-resources) y la [guía de rendimiento](docs/performance.md).

## Ejecución de los ejemplos

Ejecute los ejemplos desde la raíz del módulo para comprobar la salida.

```bash
GOWORK=off go test -run '^Example' -v .
```

[Referencia de la API](https://pkg.go.dev/code.hybscloud.com/takt) · [Verificación](docs/verification.md)

## Referencias

- Tarmo Uustalu and Varmo Vene. 2008. Comonadic Notions of Computation. *Electronic Notes in Theoretical Computer Science* 203, 5 (June 2008), 263–284. https://doi.org/10.1016/j.entcs.2008.05.029
- Gordon D. Plotkin and Matija Pretnar. 2009. Handlers of Algebraic Effects. In *Proc. 18th European Symposium on Programming (ESOP '09)*. LNCS 5502, 80–94. https://doi.org/10.1007/978-3-642-00590-9_7
- Andrej Bauer and Matija Pretnar. 2015. Programming with Algebraic Effects and Handlers. *Journal of Logical and Algebraic Methods in Programming* 84, 1 (Jan. 2015), 108–123. https://arxiv.org/abs/1203.1539
- Daniel Leijen. 2017. Type Directed Compilation of Row-Typed Algebraic Effects. In *Proc. 44th ACM SIGPLAN Symposium on Principles of Programming Languages (POPL '17)*. 486–499. https://doi.org/10.1145/3009837.3009872
- Danel Ahman and Andrej Bauer. 2020. Runners in Action. In *Proc. 29th European Symposium on Programming (ESOP '20)*. LNCS 12075, 29–55. https://arxiv.org/abs/1910.11629
- Daniel Hillerström, Sam Lindley, and Robert Atkey. 2020. Effect Handlers via Generalised Continuations. *Journal of Functional Programming* 30 (2020), e5. https://bentnib.org/handlers-cps-journal.pdf

## Licencia

Licencia MIT. Consulte [LICENSE](LICENSE) para más detalles.

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
