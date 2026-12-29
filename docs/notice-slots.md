# 通知の枠（notice slots）と Slack

端末に出す通知は「話し手ごとに 1 つ」。同じ話し手が新しく言うと、その通知が書き換わる（積み上がらない）。
実装: `engine/server/notice_slots.go`（枠）、`engine/server/notice_slack.go`（Slack）、`engine/server/notification_store.go`（記録）。

## 流れ

1. 発信元（want の答え `handlers_want_output.go`、キャラクターのタイミング `character_timings.go`、テーマ `character_theme.go`、want に立った人への勧め `want_suggest.go`、ロボットの質問 `asks.go`）は、記録（`state.db` の `notifications` 表）に行を **Put するだけ**。SSE には直接送らない。
2. 記録は書いた行を `OnChange` で 1 か所（`noticeChanged`）に知らせる。
3. そこで、その行が入る枠を組み立て直す。中身が前に送ったものと**変わったときだけ**、出口に渡す。
   - SSE `notice`（`slot`・`for`・`lines`・`ask`・`choices`・`quiet` 付き）→ GUI のページ → iPhone / Mac アプリ、ブラウザ、Chrome 拡張
   - 枠が空になった（既読）とき: SSE `notice_read` `{slots: [...]}`
   - Slack（設定されていれば）
4. Web Push は want の知らせのときだけ、聞いた人がいれば、枠の名前を tag にして送る。

## 枠

| 枠 | 中身 |
|---|---|
| `from:<キャラクターID>` | そのキャラクターが最後に言ったこと（未読のあいだ） |
| `from:robot` | ロボットの今の質問と選択肢。答えたあと 10 分は、何をしたかを音なしで |
| `heard:<キャラクターID>` | そのキャラクターが上にいた want、またはカバン（`mywant.io/bag`）に入っている want の知らせ。新しい順に 4 行 |

- 誰も上にいない、誰のカバンにもない want の知らせは、端末に出さない（記録にも知らせとしては残さない）。
- `heard:` の枠は、その枠の 1 つを開く・払うと、枠ごと既読になる。
- 各端末は、話し手の枠と、自分のキャラクター（`mywant_my_character_id`）の `heard:` 枠だけを出す。
- 質問の選択肢は通知のボタンになる（iPhone / Mac は 4 つまで、Chrome は 2 つまで）。押すと `POST /api/v1/asks/answer {"id", "choice"}`。
- 端末が `GET /api/v1/notices?ids=<枠の名前>` で聞くと、枠が空なら既読として答える（眠っていたあいだの既読を取り下げるため）。

## Slack の設定（あとでやる）

まだ本物の Slack では試していない（テストは偽の Slack 相手のみ: `TestSlackSlotPostedThenUpdated`）。

1. Slack アプリを作る: https://api.slack.com/apps → Create New App → From scratch。
2. **OAuth & Permissions** → Bot Token Scopes に `chat:write` を足す。
3. **Install to Workspace** し、表示される Bot User OAuth Token（`xoxb-…`）を控える。
4. 通知を出したいチャンネルで、アプリを招待する（`/invite @アプリ名`）。
5. チャンネル ID を調べる（チャンネル名を右クリック → 詳細 → 一番下の `C…`）。
6. サーバーの環境変数に入れる（トークンは貼り付けで、履歴に残さない）:
   ```sh
   pbpaste | ./bin/mywant config env set MYWANT_SLACK_BOT_TOKEN --stdin
   ./bin/mywant config env set MYWANT_SLACK_CHANNEL C0123456789
   ```
7. サーバーを再起動する（launchd: `launchctl bootout gui/$(id -u)/com.onelittlenightmusic.mywant` → `launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.onelittlenightmusic.mywant.plist`）。
8. 確かめる: 何か通知が出たら、チャンネルにメッセージが 1 つ出て、同じ話し手の次の言葉で書き換わる。失敗は `~/.mywant/server.log` の `[slack]` 行に出る（`not_in_channel` ならアプリをチャンネルに招待していない、`invalid_auth` ならトークンが違う）。

動き:
- 枠 1 つにつきメッセージ 1 つ。最初は `chat.postMessage`、その後は `chat.update` で書き換える。
- 3 秒以内の変化はまとめて 1 回送る。
- 枠が空になる（既読）と「✓ 既読」に書き換え、次の言葉は新しいメッセージ（通知が鳴る）。
- どのメッセージがどの枠か（`ts`）は `state.db` の `slack_slots` 表に残る。
- 2 つのどちらかが空なら、何もしない。
- トークンは `TOKEN` を含む名前なので、バックアップ（`mywant backup create`）では空にされる。
- Teams は同じ出口の形で足せる（まだ無い）。
