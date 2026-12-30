# MRS (Machine-Readable Skill) 開発ガイド

このドキュメントは、MyWant のスキルプラグイン（MRS: Machine-Readable Skill）を開発し、それを実行するための Want Type を自動生成するための完全なガイドです。

---

## 1. MRS とは

MRS (Machine-Readable Skill) は、Python や Shell などの外部スクリプトを MyWant のエコシステムに統合するための仕組みです。`SKILL.md` という標準化された Markdown ファイルに仕様を記述することで、MyWant が解釈可能な **Want Type YAML を完全に機械的に生成**できます。

### 全体フロー

```
[ スキル開発 ]
SKILL.md + main.py (スクリプト本体)
        ↓
[ Want Type 生成 ] (mywant types generate --from-skill)
want_type_YAML (GPCルール適用済み)
        ↓
[ Want 実行 ]
DoMRS / MonitorMRS エージェントがスクリプトを実行
```

---

## 2. SKILL.md 記述ルール

`SKILL.md` は、スキルの入力、出力、実行特性を定義します。

### セクション構造

```markdown
## 実行特性       (必須) -> ロールとエージェントの決定
## パラメータ     (必須) -> 入力仕様テーブル
## 出力フィールド (必須) -> 出力仕様テーブル (JSONパス付き)
## 使用例         (推奨) -> テストおよび examples 生成
## エラー         (任意)
```

### 2.1 実行特性

スキルの実行モデル（フォアグラウンド/バックグラウンド）を定義します。

| 実行モデル | 意味 | child-role | 使用エージェント |
|:---|:---|:---|:---|
| `foreground` | 1回実行して完了する (同期) | `doer` | `do_mrs_agent` |
| `background` | 定期的に監視を続ける (非同期) | `monitor` | `monitor_mrs_agent` |

### 2.2 パラメータ

入力パラメータの仕様をテーブル形式で記述します。

| フィールド | 型 | 必須 | デフォルト | 説明 |
|:---|:---|:---:|:---|:---|
| `room` | string | ✓ | — | 部屋名 |
| `date` | string | ✓ | — | 日付（YYYY-MM-DD） |
| `time` | string | — | (グローバルパラメータ: selected_slot) | 時刻 |

**型マッピング**: `string`, `int`, `float`, `bool`, `object`, `array`

**グローバルパラメータ連携**:
- `(グローバルパラメータ: key)` : 直接指定
- `(グローバルパラメータ from: key_param)` : パラメータ経由の間接指定

### 2.3 出力フィールド

スクリプトが出力する JSON の各フィールドを定義します。

| フィールド名 | 型 | JSONパス | 永続化 | 説明 |
|:---|:---|:---|:---:|:---|
| `reservation_id` | string | `confirmation.id` | true | 予約ID |
| `status` | string | `status` | true | 内部ステータス |

- **JSONパス**: 出力 JSON 内のドット区切りパス。
- **永続化**: `true` に設定すると、取得した値が Want の State に保持されます。

---

## 3. 自動生成と変換ルール

自動生成ツールを実行すると、`SKILL.md` に基づいた Want Type YAML が `yaml/want_types/` に生成されます。

### 生成コマンド

```bash
./bin/mywant types generate --from-skill <plugin-dir>/SKILL.md
```

### 生成される State の 4層構造

生成された YAML には、GPC ルールに基づいた以下の State が定義されます。

1. **MRS 実行スキャフォールド (固定)**: `skill_path`, `skill_json_arg`, `mrs_raw_output` など。
2. **パラメータミラー**: 入力パラメータと同期する State。
3. **実行ステータス (固定)**: `status`, `error`, `summary`。
4. **出力フィールド**: `SKILL.md` の「出力フィールド」表から派生。

---

## 4. GPC ルールとガバナンス

MRS から生成された Want Type は、MyWant の **GPC (Goal -> Plan -> Current)** 統治モデルに自動的に適合します。

### ラベルの割り当て

- **Goal**: `skill_timeout_seconds` などの設定値。
- **Current**: 実行結果、パラメータミラー、ステータス、生出力など（エージェントが書き込む事実）。
- **Plan**: スケジュールや計画（Thinker が書き込む指示）。

### 子ロール (child-role) と親への書き込み

MRS Want が Coordinator (親) の子として動作する場合、親の State への書き込み権限は `child-role` によって制御されます。

| child-role | 書込可能な親のラベル | 生成条件 |
|:---|:---:|:---|
| `doer` | `current` | 実行モデル: `foreground` |
| `monitor` | `current` | 実行モデル: `background` |

---

## 5. スクリプトの I/O コントラクト

実行スクリプト（`main.py` 等）は、以下の規約に従う必要があります。

### 入力
引数として単一の JSON 文字列を受け取ります。
```bash
python3 main.py '{"room": "Room01", "date": "2026-04-12"}'
```

### 出力
標準出力 (stdout) に JSON を出力します。
```json
{
  "status": "success",
  "confirmation": {
    "id": "RES-123",
    "datetime": "2026-04-12 10:00"
  }
}
```

### タイルの見た目を変える（`label_updates`）
出力に `label_updates` を入れると、want のラベルに書き込まれます。書けるのは `tile-` で始まるラベルだけです（配置や持ち主のラベルは書けません）。値は文字列か、カンマでつながれる配列。空文字か `null` で消えます。
```json
{"routes": [...], "label_updates": {"tile-effect-colors": ["#9ACD32", "#F15A22"]}}
```
例：transit_search は乗る路線の色を `tile-effect-colors` に書き、型のラベル `tile-effect: tie` と合わせて、タイルがその色のネクタイを締めます。

### 盤面のセリフ（`voice.py`）
カーソルマンが want のタイルに乗ると、want が一言しゃべります。何を言うかは want type が決めます（want ごとには変えられません）。

| 置き場所 | ファイル |
|---|---|
| custom の plugin | want type の YAML と同じディレクトリの `voice.py` |
| bundled の型 | `<type>.voice.py`（例：`want_types/system/checklist.voice.py`、`weather.voice.py`） |

入力は `main.py` と同じく JSON 文字列1つ。出力は `say` と `mood` が読まれます。
```python
want = json.loads(sys.argv[1])
# {"name", "type", "experience", "last_answer", "state": {...}, "params": {...}}
print(json.dumps({"say": "あと2個残ってるよ"}, ensure_ascii=False))
```
- `say` は文字列、交代で言う候補の配列、何も言わないときは `null`
- `mood` は任意で、セリフの感情（`joy` / `eager` / `calm` / `waiting` / `sad` / `worried`）。盤面は乗ったときにその音を鳴らす。省くか知らない値なら、セリフの言葉から決まる（`moodOf`）
- `experience` は want が持っている答えの数（最大20）
- 状態を読むだけのスクリプトにする。結果は want が変わるまでキャッシュされ、失敗やタイムアウト（3秒）は沈黙になる
- **5秒で読み終わる長さにする（日本語で30字以内、英語で60文字以内）。** 乗って8秒たつと、want は答えから「次にできること」をすすめる提案に切り替わる（`engine/server/want_suggest.go`）。最初の一言は、それまでに読み終わっていなければならない。エンジンが前に付けるあいさつ（「おかえりなさい。」など、`want_greeting.go`）も同じ5秒に入るので、`say` は短く、1文で言い切る。理由や細かい数字は提案やカードに任せる。型の `voice.lines`（YAML のセリフ）と、つぶやき（last murmur）の文も同じ長さにする
- `voice.py` がない型も必ず何か言う。まず状態（返事待ち・失敗・ひと休み中など）、reaching と終わったあとは経験の回数で決まる（`engine/core/want_voice.go` の `defaultVoiceFor`）
- 取得は `GET /api/v1/wants/{id}/voice` → `{"say": "…", "mood": "joy"}` か `{"say": null}`

### want に何かをする capability（`skill:`）
型の YAML の `capabilities` に `skill:`（型のディレクトリの中のスクリプト）だけを書き、`reads`・`prompt`・`returns` を書かないものは、「want に何かをする」capability になります（`engine/server/tools_capability.go` の `capDoes`）。カードのボタン、ロボットの `use_capability`、立ち寄った人への提案に「はい」と言われたときの、どれから頼まれても同じスクリプトが動きます。読むものを持つ `skill:` は「探す」もので、見つけた結果はほかのデータと一緒に読まれます。

- 入力：`sys.argv[1]` に `{"question": "3"}`（頼んだ人の言葉、なければ空）。`current()` はその want（id・state・params）
- 出力：`{"said": "…を既読にしました", "state": {...}, "look_again": true}` か `{"error": "どのメールか分かりません"}`
  - `said`：何をしたかの一言。そのまま頼んだ人に返る
  - `state`：変えた自分の current の値。型の `state` にある名前だけが残る
  - `look_again`：want をもう一度動かして、変えたものを見せ直す（既読にしたあと未読の数を数え直すなど）
  - `error`：できなかった理由。頼んだ人に伝わる
- 例：mywant-gmail-plugin の `mark_read.py`・`mark_all_read.py`・`memo.py`

### サービスの鍵を借りる（`google-scopes`・`spotify-scopes`）
サーバーは、サインインするサービス（Google、Spotify）ごとに鍵を 1 つだけ持っています。Google の鍵は、Drive へのバックアップやカレンダーと共有です。custom の型のスクリプトは、型が宣言したスコープに限って、短い時間だけ使えるアクセストークンを借りられます。ずっと使える鍵（リフレッシュトークン）とアプリの secret はサーバーから出ません。runner のコンテナにも入りません。スクリプトが自分でサインインしたり、トークンをファイルに持ったりはしません。

```yaml
wantType:
  metadata:
    labels:
      google-scopes: "https://www.googleapis.com/auth/gmail.modify"   # 空白かカンマで区切る
      # spotify-scopes: "user-read-playback-state user-modify-playback-state"
```

- `POST /api/v1/wants/{id}/oauth/{provider}/token` `{"scope": "…", "purpose": "Gmail"}` → `{"access_token": "…"}`（`engine/server/handlers_oauth_token.go`）。Google は `/api/v1/wants/{id}/google/token` でも同じ
- 宣言していないスコープは 403。サーバーが知らないサービスは 404
- まだ許可されていないか、サービスが鍵を取り消したと 409 `{"consent_url": "…", "reason": "…"}`。`reason` はサービスの言った理由（`Refresh token revoked` など）。want の `auth_url` に同意の画面が入る。want は失敗ではなく待つ（`waiting_auth` など）
  - Google は、サーバーが盤面で「Gmail の許可」を聞く。Spotify は聞かない（型の capability の tell が知らせる）
- Google が「スコープが足りない」（403 insufficient）と返したら、`{"ask_consent": true}` を付けてもう一度呼ぶと、許可を聞き直す
- サービスが貸したトークンを受け付けなかったら（401）、`{"renew": true}` を付けてもう一度呼ぶと、作り直して貸す。それ以外は、期限の少し前まで同じトークンを貸す（毎回サービスに聞かない）
- 型には `oauth_code`・`oauth_redirect_uri`・`authorized`・`auth_url` を current の state として持たせる（同意の画面から戻ったときに使う。Google は `google_client_id` も）
- 同意の画面から戻る先は、ブラウザから届くサーバーの住所。Google は登録済みの `http://localhost:8080/api/v1/oauth/callback`。Spotify は `public_url`（`mywant config set public_url …`、なければ `http://127.0.0.1:8080`）の `/api/v1/oauth/callback`。サービスのアプリに、この住所を登録しておく
- サービスの定義は `engine/types/oauth_providers.go`、共通の処理は `engine/types/oauth_token.go`
- 例：mywant-gmail-plugin の `gmail_api.google_token`、mywant-spotify-plugin の `main.borrow_token`

### サンドボックス（`mywant runner`）
runner があるとき、スクリプトはエンジンではなく runner のコンテナで、1回ずつ閉じ込めて動きます（`engine/core/mrs_sandbox.go`）。

| | `main.py` など（プロファイル main） | `voice.py`（プロファイル voice） |
|---|---|---|
| 読める | `custom-types/`、`customs/`（と、そのリンク先） | 自分のディレクトリだけ |
| 書ける | `$MYWANT_PLUGIN_DATA`（`~/.mywant/plugin-data/<plugin>/`） | 残るところはない |
| ネットワーク | あり。エンジンの API は `$MYWANT_URL` | なし |
| 環境変数 | `config.yaml` の `environments`、`MYWANT_URL`、`MYWANT_PLUGIN_DATA` | `PATH`・`HOME` など最低限 |

- want type の YAML に書くインラインのスクリプト（`inlineAgents` の `script:`／`scriptFile:`、shell・python・ansible・rego）も同じく runner で、プロファイル main で動きます。`plugin-data` は `plugin-data/<want type>/`。runner のイメージにあるのは `bash`・`jq`・`python3` で、`ansible-playbook`・`opa` はありません。
- `state.yaml`、`config.yaml`、`secrets/` は見えません。plugin が残すファイル（トークンなど）は `$MYWANT_PLUGIN_DATA` に置き、変数がないとき（runner なし）は今まで通りの場所に置きます（例：mywant-spotify-plugin）。
- `~` と `/tmp` は書けますが、呼び出しごとに消えます。
- コンテナのタイムゾーンは Mac と同じ（`TZ`、なければ `/etc/localtime`）。
- 手元：`mywant runner start`（Docker が要る）／`stop`／`status`。ブラウザを使う plugin、Mac のほかのサーバーにつなぐ plugin、独自イメージについては [RUNNER.md](RUNNER.md)。runner の場所は `~/.mywant/runner.json` か `MYWANT_RUNNER`。
- runner がないと、スクリプトは今まで通りエンジンの中で動きます（ログに1回警告）。`MYWANT_SANDBOX=required` なら断ります（fly はこちら）。

---

## 6. チェックリスト

- [ ] `## 実行特性` セクションで `実行モデル` を指定したか
- [ ] パラメータの `型` と `必須` チェックは正しいか
- [ ] `JSONパス` はスクリプトの出力構造と一致しているか
- [ ] `final-result-field` は適切か（省略時は最初の永続化フィールド）
- [ ] `## 使用例` に入出力のサンプルを含めたか
