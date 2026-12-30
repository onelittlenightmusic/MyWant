# トレース（記録と OpenTelemetry への出口）

起きたことは、すべてこのサーバーの SQLite（`~/.mywant/trace/<期間>.db`）に残る。
OpenTelemetry の受け手（Jaeger、Grafana Tempo、Honeycomb など）は、外に出したいときに別に立て、その宛先を設定するだけでよい。
受け手が止まっていても、記録は失われない。再開すると、続きから送られる。

## 何が残るか

時間のかかる処理は **区間**（span）として、一瞬の出来事は **ログ** として残る。両方とも **トレース ID** でつながる。

| 名前 | 種類 | 何か |
|---|---|---|
| `want.answered` / `want.failed` | 区間（答えのトレース） | want に新しい答えが出た・失敗した。答えのトレースは答えの ID（result history の `out-…`）から決まり（`AnswerContext`）、want のトレースにつなぐ。答えた言葉は `text.answer` |
| `want.said` | 区間（答えのトレース） | want が答えを言った。そのつぶやきと通知の行は、このトレースで生まれる。答えに ID がなければ、それだけのトレース |
| `theme.tell` → `theme.walk` | 区間（答えのトレース） | テーマを受け持つキャラクターが、トリガ（`spec.watch.triggers`）の型の tell に合った答えを、人に伝えに行くことにした（`server/character_theme.go`）。`tell.capability`、`tell.rule`（YAML の条件を 1 行で）、`tell.at`（伝えることの時刻）、`output.id`、`text.say`、終わり方は `theme.outcome`（told / noticed / not reached / no start）。お試しの静かな日に控えたものは `theme.held: trial`。毎回の見回りは残さず、出かけたときだけ残す。`theme.walk` は歩いた道（`walk.steps`、`walk.arrived`） |
| `theme.visit`、`visit.shown` / `visit.yes` / `visit.later` / `visit.dismissed` / `visit.ignored` / `visit.expired` | ログ（答えのトレース） | 伝えた（`visit.here`：画面の前でそばに来た／通知で）、そのあと画面に出た・答えた・通知を払った・答えずに帰った・時間切れ。チャットの一言と通知の行も、このトレースで生まれる |
| `push.web` | 区間 | Web Push を送った |
| `notice.slot` / `notice.slack` | 区間 | 通知の枠を作り直して SSE に送った / Slack を更新した |
| `murmur.heard` | 区間 | want がつぶやきを聞いた（つぶやきのトレースの中） |
| `near.come` / `near.go` | 区間（それだけのトレース、want のトレースにつなぐ） | キャラクターが want やほかのキャラクターの 5 マス（言葉の届く距離）に近づいた・遠ざかった（`server/neighborhood.go`）。受け手が何かをしたときだけ残し、何をしたかを `near.acted`（`near.listener`: offer-end / overhear / passing）として中に書く |
| `offer.made` | 区間（それだけのトレース、選んだ want のトレースにつなぐ） | ロボット・キャラクター・want が勧めを出した（`server/offer_model.go`）。`offer.trigger`、候補と選んだものの鍵（`offer.candidates` / `offer.picked`：`heard:`・`reask:`・`cap:`・`restart:` など、どの規則から出たか）、言葉（`text.offer.words`）。何も選ばなかったときは残さない |
| `ride.asked` / `ride.ride` / `ride.decline` / `ride.took` / `ride.used` / `ride.<結末>` | 出来事（勧めに「はい」と答えたトレースの中） | キャラクターが人を乗せて連れて行く流れ（`server/ride_flow.go`）：乗るかを聞いた（`ride.vehicle`）、答え、want に着いた（`ride.arrived`）、代わりに capability を使った、終わり方（断られた・答えがない・終わった） |
| `ask.asked` | 区間 | want が人に聞いた（聞いたつぶやきのトレースの中。なければ自分のトレース） |
| `errand.asked` → `errand` → `errand.wait` / `errand.judge` / `model.generate` | 区間 | キャラクターのおつかい。頼まれてから、待って、判定して、報告し、通知が読まれるまでが 1 つのトレースになる |
| `mind.turn` | 区間 | キャラクターの心が 1 回答えた |
| `plugin.run` | 区間 | トレースの中で呼ばれたプラグイン（`TRACEPARENT` を渡す）。トレースの外の、毎回の実行は残さない |
| `POST /api/v1/wants/{id}` など | 区間 | want・質問・通知・つぶやき・キャラクターなどを変える要求。`traceparent` を付けた要求は、すべて残る |
| `row.created` / `row.murmur` / `row.notice` / `row.ask.<state>` / `row.rated` / `row.read` / `row.linked` | ログ | 通知の記録（R1）の行の変化。行が生まれたトレースに入る |
| `want.status` / `want.log` / `want.state` | ログ | want の状態の変化、ログ（同じ文の繰り返しは残さない）、state の答えの欄 |

主体（`actor.kind` / `actor.id`）は want に限らない。`want`・`character`・`robot`・`person`（端末）・`outside`・`engine` がある。対象（`target.*`）も付く。

通知の記録の行には、次の 3 つが入る。受け手がなくても、ここから読める。

- `trace`：生まれたトレース
- `links`：つながり。`heard_from`（聞いたつぶやき）、`said_by`（言った want）、`changed` / `made`（答えで変えた・作った want）、`caused_by`（おつかい、または近傍：kind `near`、id はその `near.*` のトレース ID。勧めが遠ざかって終わったとき）がある
- `readers`：読んだ人。どう読んだか、いつ、どの端末で、どのキャラクターとしてか

## 読む

```sh
mywant traces list [--since 2h] [--want <id>] [--character <id>] [-o yaml]
mywant traces get <trace-id | traceparent> [-o yaml]   # 区間を木で、ログをその下に
```

API：`GET /api/v1/traces`、`GET /api/v1/traces/{id}`、`GET /api/v1/traces/files`。

## 設定（`mywant config env set NAME value`、再起動で効く）

| 変数 | 既定 | 意味 |
|---|---|---|
| `MYWANT_TRACE` | on | `off` で何も残さない |
| `MYWANT_TRACE_SHARD` | month | ファイルの単位：`month`、`day` |
| `MYWANT_TRACE_KEEP` | 0（消さない） | これより古いファイルを消す：`90d`、`720h` |
| `MYWANT_TRACE_FLUSH` | 1s | 書き込みをまとめる間隔 |
| `MYWANT_TRACE_STATE` | answer | want の state のうち何を残すか：`answer`（答えの欄）、`all`（時計の毎秒まで）、`off` |
| `MYWANT_OTEL_STATE` | answer | 受け手に送る state：`answer`、`all` |
| `MYWANT_OTEL_TEXT` | off | `on` で、言われた言葉（`text.*`）も受け手に送る。既定では外に出さない |

受け手の設定は、OpenTelemetry の標準の変数で行う。

| 変数 | 例 |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT`（または config の `otel_endpoint`） | `http://localhost:4317`（`host:port` だけでもよい） |
| `OTEL_EXPORTER_OTLP_HEADERS` | `Authorization=Bearer …`（バックアップでは空になる） |
| `OTEL_EXPORTER_OTLP_INSECURE` / `_CERTIFICATE` / `_TIMEOUT` / `_COMPRESSION` | |
| `OTEL_SERVICE_NAME` / `OTEL_RESOURCE_ATTRIBUTES` | 既定の名前は `mywant` |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `grpc`（今はこれだけ。`http/protobuf` はまだ入っていない） |

## 受け手を立てる例（Jaeger）

```sh
docker run -d --name jaeger -p 16686:16686 -p 4317:4317 jaegertracing/jaeger:latest
mywant config env set OTEL_EXPORTER_OTLP_ENDPOINT http://localhost:4317
mywant config env set OTEL_EXPORTER_OTLP_INSECURE true
# サーバーを再起動 → http://localhost:16686 で service "mywant"
```

送った位置は、ファイルごとに `marks`（`otlp.spans` / `otlp.logs`）に残る。受け手をあとから設定すると、前の分から送られる。

## 量（2026-12-28、この Mac、want 99 個）

起動直後は、want の状態の変化がまとめて残る（2 分で約 1,100 件）。落ち着いたあとの 2 分間は 0 件で、残るのは何か起きたときだけになる。
絞る前は、時計の毎秒、`action_by_agent`、`last_poll_at`、監視の毎回のログ、GUI の状態とカーソルの PUT で、2 分に 540 件を書いていた。

## きっかけの行（R1 の `event`）

want の答えに項目が増えたら（ゴルフの空きなど、`Change` の `added`）、項目ごとに R1 に行を 1 つ作る（Kind `event`、id は want と項目の鍵から決まる。`server/told_items.go`）。通知の枠にも一覧にも出ない。

- 伝える行（want の通知、ロボットの質問、キャディの知らせ、want の勧め）は、どの項目の話かを labels の `items`（と、ほかの want の項目なら `items_of`）に持つ
- その行が本人に届いたら（近くで聞いた・答えた・払い除けた・開いた。画面に出ただけ・置き換わった・離れて終わったは数えない）、きっかけの行を `told` で既読にし、`told_by` でその行につなぐ。本人が want を開いたら、その want のきっかけはすべて `seen`。キャディの訪問が届いたら（shown / yes / later / dismissed）も `told`
- 項目の時刻（labels の `time`）が過ぎたきっかけは、終わったものとして扱う
- 項目でない出来事もきっかけの行にする：時刻が過ぎたこと（勧めの `after:` が成り立った時刻、鍵 `passed:<時刻>`）、項目を持たない want の新しい答え（鍵 `answer:<答えの id>`）
- 勧める側（want の勧め、ロボットの質問と「見に行きますか？」、キャディ）は、未読のきっかけがあるときだけ、それについて勧める。判定はこの 1 つだけで、勧めの種類ごとの分岐はない
