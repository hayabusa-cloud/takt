# takt

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/takt.svg)](https://pkg.go.dev/code.hybscloud.com/takt)
[![Benchmarks](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml/badge.svg)](https://github.com/hayabusa-cloud/takt/actions/workflows/benchmarks.yml)
[![Coverage Status](https://codecov.io/gh/hayabusa-cloud/takt/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/takt)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | **Français**

Exécution directe ou pilotée par les notifications de fin d’opération en Go.

## Présentation

Le paquet takt est une bibliothèque Go qui exécute des calculs [kont](https://code.hybscloud.com/kont) dont les opérations peuvent répondre immédiatement ou se terminer plus tard.

Supposons qu’en écrivant `"ping"`, seuls les deux premiers octets, `"pi"`, tiennent dans le tampon. Reprendre l’écriture depuis le début enverrait ces deux octets deux fois. Une *suspension* conserve l’opération en attente et la suite du calcul. L’appelant garde cette suspension et le répartiteur mémorise le nombre d’octets acceptés. Dès que de la place se libère, la tentative suivante écrit `"ng"` et le calcul reçoit une seule réponse pour les quatre octets.

Le même principe s’applique lorsque plusieurs requêtes se terminent dans le désordre. Une boucle `Loop` utilise un jeton pour associer chaque réponse au calcul qui l’attend. Lorsqu’une seule requête produit une série d’événements, `SubscriptionLoop` maintient l’abonnement actif jusqu’au dernier événement.

## Installation

```bash
go get code.hybscloud.com/takt
```

Go 1.27 ou une version ultérieure est nécessaire. Les exemples utilisent `fmt`, `code.hybscloud.com/iox`, `code.hybscloud.com/kont` et `code.hybscloud.com/takt`.

## Exécution pas à pas

Un répartiteur `Dispatcher` tente d’exécuter une opération par appel. Dans cet [exemple d’écriture en mémoire](write_session_example_test.go#L52), `kont.Phantom[int]` déclare le type de la réponse. Créez un `writeMessage` pour chaque écriture. Le répartiteur y mémorise la position du prochain octet à écrire.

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

Un appel à `Step` sur une expression `kont.Expr` fait avancer le calcul jusqu’à ce qu’il renvoie un résultat ou se suspende. Chaque appel à `Advance` sollicite le répartiteur une fois. Ici, le tampon peut contenir deux octets. Le vider entre les appels simule le passage de ces octets à la couche de transport.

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

Le premier appel renvoie la suspension initiale. Le second la consomme et renvoie nil à la place de la suspension suivante. **Le résultat est définitif quand la suspension renvoyée est nil.** Même si l’opération réussit, une autre peut rester en attente, comme dans [l’exemple des deux additions](example_test.go#L27).

Conservez le pointeur renvoyé et appelez `Discard` si vous abandonnez le calcul en attente. Si vous abandonnez l’écriture après le premier appel, `"pi"` reste dans le tampon. L’écriture suivante commence au premier octet de son propre message.

### Résultats du répartiteur

[iox](https://code.hybscloud.com/iox) classe l’erreur de `Dispatch`. `Advance` renvoie cette erreur telle quelle. La classification reconnaît les signaux encapsulés dans d’autres erreurs. Si les deux signaux sont présents, `ErrWouldBlock` a priorité.

| Erreur de répartition | `Advance` ou `AdvanceSuspension` | `Exec` ou `ExecExpr` |
|---|---|---|
| `nil` | Reprendre une fois avec la réponse | Reprendre le calcul |
| `iox.ErrMore` | Reprendre une fois, l’interaction restant active | Reprendre le calcul |
| `iox.ErrWouldBlock` | Conserver la même suspension pour réessayer | Attendre avec un délai adaptatif, puis réessayer |
| Autre erreur | Conserver la suspension pour reprendre ou abandonner le calcul | Déclencher un panic |

Tant qu’il ne peut pas fournir de réponse, le répartiteur conserve la trace du travail déjà effectué. Une réponse valide peut aussi signaler un échec de l’opération, par exemple en associant le nombre d’octets écrits à une erreur d’écriture.

### Autorisation de réessayer

Le socket peut redevenir prêt pour l’écriture après que le pair a retiré son autorisation. L’[exemple d’écriture sous condition](write_session_example_test.go#L133) suit ces deux conditions avec [tempo](https://code.hybscloud.com/tempo). Avant chaque tentative, [`step.Observe`](write_session_example_test.go#L117) de [cove/step](https://code.hybscloud.com/cove) associe la dernière observation à l’écriture en attente.

| Événement | Action | Contenu du tampon |
|---|---|---|
| Le pair donne son accord et le socket est prêt | `AdvanceSuspension` tente l’écriture et renvoie `iox.ErrWouldBlock` | `"pi"` |
| Le pair retire son accord, le tampon se vide et le socket est de nouveau prêt | `view.PendingIf` renvoie `false`, on conserve donc la suspension initiale | `""` |
| Le pair donne à nouveau son accord | Avancer avec la vue validée et utiliser le résultat lorsque `next.Suspension == nil` | `"ng"` |

Les conditions vérifiées doivent rester valides pendant l’exécution de l’opération et la reprise du calcul. Après un blocage, vérifiez-les de nouveau à partir de l’état le plus récent.

## Exécution bloquante

Si l’appelant peut attendre, `Exec` exécute un `kont.Eff` composé de fermetures et `ExecExpr` une expression `kont.Expr` à cadres explicites. Le tampon a ici assez de place pour les deux écritures. S’il se remplissait, il faudrait un autre mécanisme pour libérer de la place pendant l’attente.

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

`Reify` exécute un `Eff` jusqu’au premier résultat ou à la première opération et produit une expression `Expr`. `Reflect` convertit une `Expr` en `Eff`. Si une opération reste en attente, l’expression obtenue, ses copies et sa conversion inverse partagent une seule invocation. Pour exécuter plusieurs fois un programme réutilisable, rappelez Reify à chaque exécution.

### Erreurs de l’application

`ExecError` et `ExecErrorExpr` traitent les effets d’erreur du type indiqué avant d’appeler le répartiteur. Ils renvoient un `kont.Either` contenant `Right` en cas de succès ou `Left` si le calcul lève une erreur. Pour avancer pas à pas, associez `StepError` à `AdvanceError`.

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

`StepError` suspend le calcul sur l’opération qui lève l’erreur. `AdvanceError` renvoie `Left("denied")` avec une erreur de répartition nulle puisque le code d’écriture n’a jamais été appelé.

## Boucle d’événements

`Loop` pilote un `Backend` au moyen de `Submit` et de `Poll`. C’est le principe du modèle *Proactor*. Le backend accepte une requête, puis en signale la fin. Il doit prendre en charge les opérations qu’il reçoit, y compris les effets d’erreur de l’application.

Indiquez une capacité strictement positive à `NewLoop`. `Loop.Submit` et `SubmitExpr` réservent une place avant d’exécuter le programme. Si la boucle est pleine, elle renvoie `iox.ErrWouldBlock` sans l’évaluer. En cas de succès, `done` distingue un résultat immédiat d’une opération placée dans la file locale. Pour transférer une suspension existante, utilisez `SubmitSuspension`. L’appelant en garde la responsabilité si l’appel renvoie une erreur.

Dans cet [exemple](example_test.go#L95), la boucle dispose de deux places et le [backend arithmétique](example_test.go#L43) peut conserver une seule réponse. Le code utilise `add` et `queuedArithmetic` définis dans ce fichier. Au premier tour, la boucle propose les deux additions au backend, qui accepte la première et refuse la seconde.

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

L’appelant soumet à nouveau uniquement le troisième programme. Celui-ci renvoie immédiatement `9`. La boucle conserve la deuxième addition même si `Ready()` renvoie false. Une fois la première réponse récupérée, le backend a de nouveau une place libre. Ainsi, la boucle peut réessayer la deuxième addition au tour suivant et renvoyer `7`.

### Un tour de boucle

Chaque appel à `Poll` propose les opérations en file d’attente, recueille un lot de notifications et les associe aux requêtes avant de reprendre les calculs concernés dans l’ordre d’arrivée. `WithMaxCompletions(n)` limite séparément le nombre de soumissions, de notifications et de reprises. L’opération suivante conserve la même place et attend un prochain tour.

| Origine de `iox.ErrWouldBlock` | Suite du traitement |
|---|---|
| `Loop.Submit` ou `SubmitExpr` | L’appelant peut soumettre le programme intact dès qu’une place se libère. |
| `Backend.Submit` | Le backend n’a rien accepté. La boucle conserve l’opération pour un autre tour. |
| `Backend.Poll` | Le lot est vide. Le code qui pilote la boucle prévoit un prochain tour. |
| `Completion.Err` d’une requête identifiée | La boucle réessaie l’opération. La requête précédente doit avoir pris fin sans réponse et sans progrès partiel non signalé. |

`Pending()` compte les calculs inachevés. Tant que la boucle fonctionne sans défaillance, `Ready()` indique si de nouveaux travaux ou des réponses à transmettre sont en attente. Avant de vous mettre en attente, prévoyez un réveil par le backend ou un délai avant la prochaine tentative. [`Run`](example_test.go#L70) fait avancer les calculs en adaptant le délai entre les tentatives et rassemble les résultats dans une tranche appartenant à l’appelant.

### Notifications de fin et erreurs

Chaque `Token` doit identifier une seule requête active. La boucle ignore les jetons inconnus et échoue avec `ErrLiveTokenReuse` en cas de réutilisation d’un jeton actif. Que l’opération réussisse ou signale une erreur ordinaire, `Completion.ResumeValue()` fournit la réponse, erreur éventuelle comprise. Cette méthode lit `Value` ou décode les deux mots sans pointeurs fournis à `NewInlineCompletion`. Le décodage peut allouer de la mémoire.

Si une notification associée à une requête active porte `iox.ErrMore`, la boucle enregistre `ErrUnsupportedMultishot`. Les réponses précédentes du lot peuvent encore mener leurs calculs à terme. `Poll` renvoie d’abord les résultats disponibles, puis signale l’erreur enregistrée à l’appel suivant. En l’absence de résultat, l’erreur est immédiate. `Run` renvoie les résultats recueillis avec l’erreur. Le [contrat d’exécution](docs/execution.md) précise le traitement des erreurs du backend et la libération des ressources.

## Abonnements

Utilisez `SubscriptionLoop` lorsqu’une requête peut produire plusieurs événements. Fixez un nombre maximal de routes strictement positif et limitez la taille des lots avec `WithMaxStreamCompletions`. Si `Subscribe` réussit, le backend a accepté la route. Faute de place, la boucle renvoie `iox.ErrWouldBlock` avant d’appeler le backend.

La [source de mesures](subscription_example_test.go#L15) fournit une mesure par tour. L’exemple utilise `readings` et `readingSource` définis dans ce fichier. La première mesure vaut zéro. Avec cette source, annuler l’abonnement avant le tour suivant supprime la deuxième mesure.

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

`HasValue` permet de distinguer une mesure égale à zéro de l’absence de mesure. `EventErr` signale indépendamment une erreur liée aux données. `StreamCompletion.More` maintient la route active et `Final` indique le dernier événement. Une fois `Cancel` accepté, continuez à interroger la source jusqu’à l’événement final. D’autres backends peuvent encore livrer des valeurs pendant l’annulation.

Utilisez l’abonnement uniquement avec la boucle qui l’a émis. Un `RouteID` associe un jeton à une génération. Chaque événement doit porter la génération attribuée à la soumission pour éviter qu’un événement tardif mette fin à un nouvel abonnement. Voir [identité et annulation des routes](docs/execution.md#subscriptions).

## Propriété et stockage

Passez chaque boucle par pointeur et sérialisez tous les appels, y compris les lectures de l’état. Les fonctions de rappel peuvent consulter l’état. Attendez leur retour avant de le modifier.

| Tranche renvoyée | Durée de validité |
|---|---|
| Résultats de `Loop.Poll` | Jusqu’au prochain appel à `Poll`, `Run` ou `Drain` |
| Événements de `SubscriptionLoop.Poll` | Jusqu’au prochain appel à `Poll` ou `Drain` |
| Résultats de `Loop.Run` | Appartiennent à l’appelant |

Copiez les entrées à conserver. Les tampons auxquels elles font référence ont leur propre durée de vie. Appelez `Drain` même après un échec. Cet appel libère les ressources locales et préserve la première erreur fatale dans `Failed()`. Même lorsque `Pending() == 0`, l’adaptateur du backend doit encore assurer le suivi des requêtes natives et libérer leur mémoire au terme de leur traitement.

### Mémoire des notifications

`NewLoop` utilise `HeapMemory` par défaut. Avec `WithMemory`, on peut partager un fournisseur par pointeur ou installer sa propre implémentation de `CompletionMemory`. Cette boucle accepte 128 calculs en cours, limite chaque phase à 64 entrées et utilise une réserve de quatre tampons.

```go
pool := takt.NewBoundedMemory(takt.WithPoolCapacity(4))
loop := takt.NewLoop[*queuedArithmetic, int](
	&queuedArithmetic{}, 128,
	takt.WithMemory(pool),
	takt.WithMaxCompletions(64),
)
defer loop.Drain()
```

`BoundedMemory` limite le nombre de tampons de taille standard conservés en réserve. Chacun dispose d’un budget de 512 Kio. Une réserve épuisée ou une demande de taille supérieure peut entraîner une allocation supplémentaire. Chaque boucle active doit disposer de son propre tampon. Voir les [exigences de stockage](docs/execution.md#completion-storage-and-native-resources) et le [guide des performances](docs/performance.md).

## Exécution des exemples

Exécutez les exemples depuis la racine du module pour vérifier leur sortie.

```bash
GOWORK=off go test -run '^Example' -v .
```

[Référence de l’API](https://pkg.go.dev/code.hybscloud.com/takt) · [Vérification](docs/verification.md)

## Références

- Tarmo Uustalu and Varmo Vene. 2008. Comonadic Notions of Computation. *Electronic Notes in Theoretical Computer Science* 203, 5 (June 2008), 263–284. https://doi.org/10.1016/j.entcs.2008.05.029
- Gordon D. Plotkin and Matija Pretnar. 2009. Handlers of Algebraic Effects. In *Proc. 18th European Symposium on Programming (ESOP '09)*. LNCS 5502, 80–94. https://doi.org/10.1007/978-3-642-00590-9_7
- Andrej Bauer and Matija Pretnar. 2015. Programming with Algebraic Effects and Handlers. *Journal of Logical and Algebraic Methods in Programming* 84, 1 (Jan. 2015), 108–123. https://arxiv.org/abs/1203.1539
- Daniel Leijen. 2017. Type Directed Compilation of Row-Typed Algebraic Effects. In *Proc. 44th ACM SIGPLAN Symposium on Principles of Programming Languages (POPL '17)*. 486–499. https://doi.org/10.1145/3009837.3009872
- Danel Ahman and Andrej Bauer. 2020. Runners in Action. In *Proc. 29th European Symposium on Programming (ESOP '20)*. LNCS 12075, 29–55. https://arxiv.org/abs/1910.11629
- Daniel Hillerström, Sam Lindley, and Robert Atkey. 2020. Effect Handlers via Generalised Continuations. *Journal of Functional Programming* 30 (2020), e5. https://bentnib.org/handlers-cps-journal.pdf

## Licence

Licence MIT. Voir [LICENSE](LICENSE) pour les détails.

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
