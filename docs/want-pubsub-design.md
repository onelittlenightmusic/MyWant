# want 間の知らせを 1 本の pub/sub にする（設計）

2026-12-14。want から want へ何かを伝える仕組みが 9 つあり、知らせの道も 6 本に分かれている。
これを「話題で引く 1 本の pub/sub」と「購読ごとの設定」にまとめる設計。

## 進み具合

2026-12-14：**P0〜P3 を実装した**（P2 と P3 の一部をまとめて入れた）。

- **計測**：`GET /api/v1/system/bus` で、イベントの種類ごとの数が見られる（イベントの数・呼んだ回数・立ち上げた goroutine の数・いまの購読者の数）。
- **話題の索引**（`core/bus_topics.go`）
  - 購読が `TopicSubscription` で話題を名乗ると、その話題のイベントだけで呼ばれる。
  - 名乗らない古い購読は、`*/*` として今までどおり呼ばれる。
- **受け口**：state の変化と共有の state の変化は、受け取り手ごとの受け口に入る。
  - 受け口は、同じ話題なら最新だけを残す。
  - 中身があるあいだだけ、goroutine 1 本が順に処理する。
- **登録した want ごとに外す**：`OwnedSubscription` と `UnsubscribeOwner`。
  - `RegisterWant` は、最初に自分の購読を外す。2 回登録されても二重にならない。
  - `UnregisterWant` は、AutoExpose と `asGlobalParam` の購読も外す。前は外されずに残っていた。
- **`finalResultField` の受け取り手をやめた**：呼ばれてもすぐ戻るだけで、want 44 個ぶん、state を 1 回書くたびに呼ばれていた。
- **共有の state → imports**
  - `ChainBuilder.StoreGlobalState` / `MergeGlobalState` は、値が変わったときに `global_state_change` を出す。
  - 盤面に直接置いた want は、`imports` の名前ごとに購読し、見回りを起こす（`importWakeHandler`）。
- **見回りの合図**：自分の want の合図だけを購読する（話題 `want名/*`）。

測った結果（盤面の want は 79 個、どちらも 60〜100 秒の平均）：

| | 前 | 後 |
|---|---|---|
| 何もしていない盤面：state の変化で呼ぶ受け取り手 | 毎秒 223 回 | 毎秒 0.1 回 |
| 何もしていない盤面：立ち上げる goroutine | 毎秒 223 本 | 毎秒 0.1 本 |
| bio-body を流しているあいだ：呼ぶ受け取り手 | 毎秒 264 回 | 毎秒 0.1 回 |
| 「state の変化」の購読者 | 54 | 10 |
| bio-body の各段が前の出力に気づくまで | 0.3 秒以内 | 0.3 秒以内（変わらず） |

ついでに直したもの：`dispatch_thinker_test.go` が考える処理を止め忘れ、後のテストとデータ競合になっていた。

2026-12-15：**P4〜P7 を実装した**（P6 は見送り、P7 は一部）。

- **P4 親子**
  - 子は、`RegisterWant` で親の話題を購読する。
    - `state/親/import名`：その名前の値が変わったら、再起動する（`parentStateHandler`）。
    - `param/親/*`：param が変わったら、`shouldRestartOnParamChange` で判断して再起動する（`parentParamHandler`）。
  - state や param が書かれるたびに全 want から子どもを探していた `gatherChildWants` は消した。
- **P5 共有 param**
  - `fromGlobalParam` を持つ want は、`globalParam/__global__/名前` を購読し、変わったら組み直しを頼む（`paramRefHandler`）。
  - 共有 param が書かれるたびに設定中の全 want を調べていた `hasParamRef` は消した。
- **P5 Hear**
  - 聞く want は、聞く型ごとに `want_output` の `type:型/*` を購読する（`subscribeHearing`）。
  - サーバーは、つぶやきを `PublishWantOutput` で出すだけにした。
  - タイミングと「一番近いか」は、サーバーの `hearOne` が最後の条件として確かめる（`mywant.OnHearing`）。
  - つぶやくたびに全 want の `spec.hear` を調べていた処理は消した。
- **P5 using は今のまま**
  - パケットの知らせ（`RetriggerReceiverWant`）は、どこからも呼ばれていなかったので消した。
  - 受け手が実際に起きるのは、送り手が終わったときの `checkAndRetriggerCompletedWants` から。これは組み直しの待ち行列の中で、使う側を索引（`labelToUsers`）で引いて再起動している。もとから索引で引いていて、組み直しの錠の都合で待ち行列の中にある。載せ替えても得るものがないので、残した。
- **P6 は見送った**
  - `OnWantOutput` などのフック変数は、どれも 1〜3 か所から呼び、受け取るのはサーバーの関数 1 つ。全員に配ることも、全体を調べることもない。
  - 道に載せると、引数の型がなくなり、呼び出しもすぐには動かなくなるだけなので、フックのまま残す。
  - E（画面への知らせ）と F（保存の予約）も、サーバーの中だけの道で、まとめ方もできているので残す。
- **P7 で消したもの**
  - 使われていないイベントの種類：PreExecution・ChannelEnd・ChannelSync。
  - 出しているのに誰も購読していない種類：StatusChange（状態が変わるたび）・ProcessEnd（終わるたびに state を丸ごと写していた）・OwnerChildState（子の state が書かれるたび）。
  - 残る種類は 6 つ：state_change・parameter_change・monitor_agent・owner_completion・global_state_change・want_output。
- **ついでに直したもの**：want の履歴の入れ物（`getHistoryManager`）は、初めて使うときに作る。これを 2 つの goroutine が同時に初めて使っても大丈夫にした（`atomic.Pointer`）。受け口の goroutine から再起動が来るようになったため。

P4〜P7 のあとに測った結果：何もしていない盤面で、state の変化は毎秒 3.5 回あり、呼ぶ受け取り手は毎秒 0.0 回だった。bio-body の各段が前の出力に気づくまでは 0.2 秒以内。

**まだ決めていないこと**：§5 の 1〜4。とくに 3（`stateSubscriptions` / `notificationFilters`）は want-spec の欄なので、消すか使い直すかを決めてから触る。

**分かっていること（今回の範囲の外）**：want の `Status` は、ほかの goroutine から直接書き換えられる（`cb.RestartWant` → `RestartWant` → `SetStatus`）。画面からの再起動などでも同じで、前からある作り。

## 1. いまの姿

### 伝える仕組み（9 つ）

| # | 仕組み | 書き方 | 受け取り手の選び方 | 起こし方 |
|---|---|---|---|---|
| 1 | using（チャネル） | `spec.using` | ラベル → 使う want の索引（`labelToUsers`） | 入力として再起動（`RequestByInput`） |
| 2 | 親 → 子の param | レシピの `exposes: param` | 親の子どもを全部見る | 子の param を書き換え／再起動 |
| 3 | 子 → 親の state | `exposes: currentState` + `as` / `asGoal` / `asPlan` | 種類だけで購読、全員が自分宛てか確かめる | 親の state / goal / plan に書く |
| 4 | 親の state → 子の imports | 子の `imports` | 送り元の子どもを全部見る | 再起動 |
| 5 | 共有の state → imports | `exposes … as: want:X/key` と `imports` | 種類だけで購読（書く側）／全 want を見る（読む側、2026-12-14 追加） | 見回りを走らせる |
| 6 | 共有の param → params | `asGlobalParam` と `fromGlobalParam` | 全 want の params を見る（`hasParamRef`） | 組み直しで再起動 |
| 7 | Hear | 型の `murmur: true` と `spec.hear` | つぶやくたびに全 want の `spec.hear` を見る | hear スクリプト／再起動 |
| 8 | キャプチャ | 取り込み先の指定 | （want 間ではない） | want は起こさない |
| 9 | `stateSubscriptions` / `notificationFilters` | spec の欄 | 何もしない（一覧に出るだけ） | — |

### 知らせの道（6 本）

| 道 | 中身 |
|---|---|
| A. `UnifiedSubscriptionSystem` | state / param の変化、見回りの合図、親子の完了。全 want で 1 つ |
| B. 直接呼び出し | `sendStateNotifications` の中の `[IMPORT-CHANGE]`、`sendParameterNotifications` の子の再起動 |
| C. `reconcileTrigger` | 共有 param の変化、パケット到着、終わった want の確認 |
| D. フック変数（core → server） | `OnWantOutput`・`OnWantMoment`・`OnWantChanged`・`OnWantAchieved`・`OnLinesSaid`・`OnBoardEffect` など |
| E. server → 画面 | `boardWantsChanged`・`boardThingsChanged`・`broadcastSSE` |
| F. 保存 | `saveTrigger`・`bumpStateEpoch` |

### 問題（コードで確かめたもの）

1. **種類だけで購読している**：A は `subscriptions[eventType]` に積むだけ。state を 1 つ書くたびに、
   「state の変化」の購読者全員が呼ばれ、各自が送り元と名前を見て捨てる。
   2026-12-14 の盤面（want 79）で、購読者は `finalResultField` 44 ＋ expose 10 ＝ 約 54。
2. **1 通ごとに goroutine を購読者の数だけ立てる**：state の変化は `ProcessAsync`、`emitAsync` は
   購読者ごとに `go`。state 1 回の書き込みで約 54 本。
3. **順番が守られない**：2. のため、同じ値が続けて 2 回変わると、届く順は決まらない。
   共有の state に古い値が後から書かれうる（まだ観測はしていない）。
4. **自分宛てを確かめ忘れると全員に効く**：見回りの合図は送り元を見ておらず、1 つの want を起こすと
   盤面の全ての見回りが走っていた（2026-12-14 修正、`polling_agent.go`）。
5. **受け取り手を毎回探す**：4・5・6・7 は、知らせのたびに want の一覧をなめる。

## 2. 設計の骨格

1 つの購読は、次の 4 つで決まる。

```
誰に届けるか   話題（種類 / 送り元 / 名前）  ＋  最後の条件
どう届けるか   値 / 流れ / 出来事
受けてどうするか 再起動 / 考え直す / 見回り / 何もしない（処理だけ）
```

### 2.1 話題：索引で引く 3 層

```
種類 / 送り元 / 名前
state/血管/output
param/親A/budget
output/type:weather/*        ← 送り元を型で
globalParam/*/smartgolf_next_datetime
wake/血管/*                  ← 見回りの合図
```

- **種類**：`state`・`param`・`status`・`output`（つぶやき）・`packet`・`globalParam`・`thing`・`wake`
- **送り元**：want の名前、`type:<型>`、または `*`
- **名前**：state / param の名前、または `*`

発行は 1 通につき最大 6 か所を引くだけ（送り元 3 通り × 名前 2 通り）。

- 送り元：`名前`・`type:型`・`*`
- 名前：`名前`・`*`

一覧はなめない。

### 2.2 最後の条件（索引にできないもの）

話題で絞った後の少ない相手にだけ、関数で確かめる。

- 例：Hear の「タイミングが合う」「盤面で一番近い」。
- 位置は server 側にしかない。そのため、条件の関数は server 側から購読するときに渡す。

### 2.3 届け方

**中身はいまの置き場所のまま**にする。値は state と共有の state、パケットはチャネル。
知らせの道で運ぶのは「変わった」という知らせだけ。そのため、届け方は次の 3 つで足りる。

| 届け方 | 受け取り手ごとの受け口 | まとめてよいか | あとから購読した人に |
|---|---|---|---|
| **値** | 1 つ分の受け口。新しい知らせで上書き | よい（最新だけ） | いまの値を 1 回渡せる（指定したときだけ） |
| **出来事** | 順番どおりの列 | いけない | 渡さない |
| **その場で** | 受け口なし。発行した流れの中で呼ぶ | — | — |

- **パケット（流れ）**：中身はチャネルにある。知らせは「起きて読め」だけなので、**値**の届け方でよい。
- **その場で**：いまの `ProcessSync`（param の受け渡し、見回りの合図）のためのもの。
  この中で組み直しの錠（`reconcileMutex`）を取ってはいけない（`RegisterWant` のコメントのとおり）。
- **受け取り手ごとに 1 本の流れ**：値と出来事の受け口は、受け取り手ごとに 1 本の流れ（goroutine）で
  順に処理する。1 通ごとに `go` しないので、問題 2・3 が消える。

### 2.4 受けてどうするか

共通の関数 1 つにまとめる：`wake(w, how)`。

| how | 意味 | いまの実装 |
|---|---|---|
| `restart` | 頼みごとが変わった | `restartWantWithFallback` / 組み直し |
| `replan` | 親の目標・計画が変わった | `SetGoal` / `SetPlan` のあと親を起こす |
| `poll` | 読む値が新しくなった | その want の見回りだけを走らせる（`TriggerMonitorAgents`） |
| `input` | 入力が来た | `RequestByInput` |
| なし | 処理（`Handle`）だけ | 共有の state に書く、画面に知らせる、など |

### 2.5 API（Go、core）

```go
type Kind string // state, param, status, output, packet, globalParam, thing, wake

type Topic struct {
    Kind   Kind
    Source string // want 名 / "type:<型>" / "*"
    Key    string // 名前 / "*"
}

type Message struct {
    Topic
    SourceType string // 発行元の型（type:<型> の購読を引くため）
    Value      any
    Previous   any
    At         time.Time
    Meta       map[string]any // つぶやきのタイミング・ラベルなど
}

type Delivery int // Value, Event, Inline

type Subscription struct {
    Name     string            // ログ・一覧用
    Owner    string            // 購読した want の名前（解除用）。server の購読は ""
    Topic    Topic
    Delivery Delivery
    Retained bool              // 値：購読したときに、いまの値を 1 回渡す
    Accept   func(Message) bool // 最後の条件（なくてよい）
    Handle   func(Message)      // 届いたときの処理
    Wake     WakeHow            // 受けてどうするか（Handle のあと）
}

type Bus interface {
    Publish(m Message)
    Subscribe(s Subscription) (cancel func())
    UnsubscribeOwner(owner string)
}
```

発行する側の決まり：

- 値が前と同じなら発行しない。いまの `StoreState` の `valuesEqual` で済んでいる。
- `imports` で読んでいる名前は、読む側からは発行しない。読む側の書き込みは、いまも捨てている。

## 3. いまの仕組みを購読で書く

| # | 話題 | 届け方 | 条件 | 処理 → 起こし方 | 誰が購読するか |
|---|---|---|---|---|---|
| 1 | `packet/<送り手>/<チャネル>` | 値 | — | → `input` | `using` の配線時、受け手が |
| 2 | `param/<親>/<名前>` | その場で | — | 子の param を書く → `restart`（いまの `shouldRestartOnParamChange` の条件で） | 子が `RegisterWant` で |
| 3 | `state/<子>/<名前>` | 値 | — | 親の state / goal / plan に書く → `replan`（goal / plan のとき） | 子が、親のために |
| 3' | `state/<子>/<finalResultField>` | 値 | — | 親（または共有の state）に書く | 同上 |
| 4 | `state/<親>/<名前>` | 値 | — | → `restart`（いまのまま。§5 で決める） | 子が `imports` から |
| 5 | `state/<出す側>/<名前>` | 値 | — | → `poll` | 読む側が `imports` の `want:X/key` から |
| 5' | `state/<出す側>/<名前>` | 値 | — | 共有の state に書く・保存 | 出す側が `exposes … as` から |
| 6 | `globalParam/*/<名前>` | 値 | — | → `restart`（組み直し） | 読む側が `fromGlobalParam` から |
| 7 | `output/type:<型>/*` | 出来事 | タイミング・一番近い | `DeliverHeard` → hear スクリプト／`restart` | server が `spec.hear` から |
| 合図 | `wake/<want>/<見回り名 or *>` | その場で | — | その見回りを走らせる | 見回りが `Start` で |
| 親子の完了 | `status/<子>/*` | 値 | — | 親に知らせる | 親が |
| D・E | `state/*/*`・`output/*/*`・`status/*/*` | 値 | — | 画面に知らせる・つぶやきの記録・声の言葉 | server（盤面全体を映すので `*` が正しい） |
| F | `state/*/*` | 値 | 静かに保存する名前でない | 保存を予約 | core |

- **`*` の購読**：D・E・F だけが `*` で購読する。どれも盤面全体を映すものなので、それでよい。
  数は数個で、1 通ごとに呼ばれるのもその数個だけ。
- **D のうち、知らせでないもの**：`WantHomeOf`・`LocateCharacter`・`FindAnswerersFunc` などは、
  知らせではなく問い合わせ。フック変数のまま残す。

## 4. 登録と解除

- **`RegisterWant`**：spec から購読を作る。対象は `exposes`・`imports`・`fromGlobalParam`・`hear`・`using`・`finalResultField`。`Owner` はその want の名前。
- **`UnregisterWant`**：`UnsubscribeOwner(名前)` で一度に外す。いまの「購読者の名前を組み立てて 1 つずつ外す」処理は要らなくなる。
- **spec が変わったとき**（組み直しの比較で分かる）：外して作り直す。
- **名前の扱い**：いまの登録簿と同じく名前で引く。レシピの want が付け替える名前は、登録の前に決まるので困らない。ID で引くかは §5。

## 5. 決めること

1. **4（親の state → 子の imports）を `poll` にするか**：整理では「current は見回り」。いまは再起動している。変えると挙動が変わるので、別の段にする。
2. **見回りを持たない want の `poll`**：何をするか。進む処理を 1 回走らせるのか、何もしないのか。
3. **`stateSubscriptions` / `notificationFilters`**：消すか、YAML から購読を書く入口に使い直すか。
4. **名前と ID**：送り元を名前で引くか ID で引くか。名前を変えた want を追えるのは ID。

## 6. 移す順番

どの段も「動きが変わらない」ことをテストで確かめ、前後で測る（`dev-scripts/perf/`、§7）。

| 段 | やること | 消えるもの |
|---|---|---|
| P0 | 測る：state 1 回の書き込みあたりの購読者の呼び出し数・goroutine 数、何もしていない盤面の CPU | — |
| P1 | `Bus` を作る。古い `Subscribe(eventType, sub)` は `Topic{kind, "*", "*"}` に読み替える（中身は同じ） | — |
| P2 | 見回りの合図と 5 の読む側を話題で購読 | `wakeGlobalStateReaders` の全 want 走査、`polling_agent.go` の自分宛て確認 |
| P3 | expose（2・3・5'・6 の書く側）と `finalResultField` を話題で購読。値の受け口へ | 問題 1・2・3（全員呼び・1 通 54 本の goroutine・順番） |
| P4 | 4 と 2 の子の再起動（B）を購読に | `gatherChildWants` の走査 |
| P5 | 6 の `hasParamRef`、7 の Hear、1 のパケット到着の知らせを購読に | 全 want 走査 3 つ |
| P6 | D のうち知らせのもの、E・F を `*` の購読に | フック変数 6 つほど |
| P7 | 古い `UnifiedSubscriptionSystem` と使われない種類を消す。§5.3 を決める | 道 A〜F → 1 本 |

P2 と P3 が効き目の大部分。P4 以降は道を減らす整理。

## 7. 測るもの

- **購読者の呼び出し**：state 1 回の書き込みあたりの呼び出し数。いま約 54 → 目標は「その話題の購読者の数」（ふつう 0〜2）。
- **goroutine**：1 秒あたりに立ち上がる数。`runtime.NumGoroutine` と pprof の goroutine。
- **何もしていない盤面**：mywant プロセスの CPU。
- **bio-body**：口から細胞までの時間。2026-12-14 は 82 秒、各段の受け取りは 0.3 秒以内。悪くならないこと。
