# plugin をサンドボックスで動かす（`mywant runner`）

`mywant runner start` は Docker のコンテナ（runner）を起動し、plugin の Python スクリプトをその中で1回ずつ閉じ込めて動かします。スクリプトから `config.yaml`・`state.db`・`~/.ssh` などは見えません。何が見えて何が書けるかは [mrs-developer-guide.md](mrs-developer-guide.md) の「サンドボックス」にあります。

## 使い方

Docker Desktop を起動してから：

```bash
mywant runner start
```

サーバーの再起動は要りません。インストール済みの plugin に足りないものがあれば、plugin 名と、それを足すコマンドが表示されます。`mywant runner status` と `mywant custom install` でも同じ案内が出ます。

| plugin が使うもの | コマンド |
|---|---|
| Python の標準ライブラリ、インターネット | `mywant runner start` |
| ブラウザ（`mrs_browser`、MyWant のブラウザ拡張を使う） | `mywant runner start`（ほかに下の準備） |
| ブラウザ（Playwright で Chrome につなぐ、古い方式） | `mywant runner start --browser` |
| Mac で動くほかのサーバー（例：7100 番） | `mywant runner start --host-port 7100` |
| そのほかの Python パッケージ | 独自イメージ（下） |
| 同時に動かす数を変える（既定は 10） | `mywant runner start --max-concurrency 20` |

指定は組み合わせられます。`start` は今の runner を作り直すので、前回の指定は引き継がれません。使うものを毎回すべて指定してください。

同時に動くスクリプトは既定で 10 個までです。超えた分は来た順に待ちます。待ち時間も呼び出しのタイムアウト（`timeout_seconds`）に含まれ、その9割を過ぎても空かなければ、実行せずにエラーになります。1秒を超えて待った呼び出しはログに残ります。

やめるときは `mywant runner stop`。スクリプトはエンジンの中で直接（閉じ込めずに）動くようになります。

runner を使っている間は Docker Desktop が必要です。止まっていると plugin はエラーになり、エンジンの中での実行には切り替わりません。

古い版の plugin だけが要るものもあります。案内が出たら、先に `mywant custom update` を試してください。

## ブラウザ拡張を使う plugin（`mrs_browser`）

smartgolf や Gmail の plugin は、普段の Chrome に入れた MyWant のブラウザ拡張に、mywant サーバーを通して操作を頼みます。`--browser` もポートの中継も要りません。

1. ライブラリを入れる：`mywant custom install onelittlenightmusic/machine-readable-skills-browser`
2. Chrome に MyWant の拡張を入れ、plugin が使うサイトにログインしておく。

## Playwright を使う plugin（`--browser`）

`--browser` は次の2つをします。

1. Playwright の入ったイメージ（`mywant-backend:browser`、約 650MB）を使う。
2. runner の `localhost:9222` を Mac の `localhost:9222` へ中継する。plugin は `connect_over_cdp("http://localhost:9222")` のままで Mac の Chrome につながる。

イメージにブラウザ本体は入っていません。Mac で plugin 用の Chrome を起動しておきます。

```bash
open -na "Google Chrome" --args --remote-debugging-port=9222 --user-data-dir="$HOME/.mywant-chrome"
```

> **注意**：中継したポートには、runner で動く **すべての plugin** が届きます。9222 番なら、その Chrome でログイン中のサイトをどれでも操作できます。上のように普段とは別のプロファイルを使い、plugin に要るサイトだけにログインしてください。

`playwright` の `launch()` で自分のブラウザを起動する plugin は、このイメージでは動きません。

## 独自のイメージを作る

ほかの Python パッケージが要るときは、`browser` イメージに足します。

```dockerfile
FROM ghcr.io/onelittlenightmusic/mywant-backend:browser
RUN pip install --no-cache-dir pandas
```

```bash
docker build -t my-runner .
mywant runner start --image my-runner            # Chrome も使うなら --browser も付ける
```

- イメージに要るのは `mywant`（PATH 上）、`python3`、`bash`、`jq` です。
- 標準の `latest` は Alpine なので、Playwright のように Alpine 用の配布物がないパッケージは入りません。
- `--image` のイメージは、手元にあれば取得し直しません。mywant を更新したら `docker build --pull` で作り直してください。
- `browser` イメージ自体は、リポジトリの `Dockerfile.runner-browser` から CI が作っています。

## うまく動かないとき

| 表示 | すること |
|---|---|
| `docker is not running` | Docker Desktop を起動する |
| `runner at … is not answering` | Docker Desktop を起動し、`mywant runner start` |
| `No module named 'mrs_browser'` | 表示されたコマンド（`mywant custom install …`）を実行する |
| `the runner has no Playwright` | 表示されたコマンド（`--browser` 付き）を実行する |
| `localhost is the runner's own` | 表示されたコマンド（`--host-port` 付き）を実行する |
| `port … is relayed …, but nothing answered` | Mac 側の Chrome やサーバーを起動する |
| `the runner was busy for …` | 時間のかかる plugin を減らすか、`--max-concurrency` を増やす |

ログは `docker logs mywant-runner` で見られます。

中継と `$MYWANT_URL` は `host.docker.internal` を使うので、Docker Desktop が前提です。
