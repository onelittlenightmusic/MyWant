# MyWant Want System Documentation

## Overview

The MyWant Want System provides a **declarative configuration framework** for functional chain programming with channels. Wants are the fundamental processing units that define "what you want to achieve" rather than "how to achieve it", enabling a highly flexible and composable system architecture.

## Table of Contents

- [Want Structure & Declarative Configuration](#want-structure--declarative-configuration)
- [Connection Patterns & State Management](#connection-patterns--state-management)
- [Configuration Examples & Best Practices](#configuration-examples--best-practices)

## Want Structure & Declarative Configuration

### What is a Want?

A **Want** represents a declarative specification of a desired outcome. Instead of imperative "do this, then do that" programming, wants express "I want this result" and let the system determine how to achieve it.

```yaml
# Declarative: "I want a hotel booking"
- metadata:
    name: luxury-hotel-booking
    type: hotel
  spec:
    params:
      hotel_type: luxury
      check_in: "2025-09-20"
```

### Complete Want Structure

```yaml
wants:
  - metadata:                    # Want identification and classification
      name: "unique-want-name"   # Unique identifier within config
      type: "processing-type"    # Determines implementation to use
      labels:                    # Key-value pairs for selection/grouping
        role: "processor"
        category: "data-analysis"

    spec:                        # Desired state configuration
      params:                    # Want-specific parameters
        processing_mode: "batch"
        batch_size: 1000
      using:                     # Input connections from other wants
        - role: "data-source"    # Label selector - connects to any want with role=data-source
      requires:                  # Required capabilities (triggers agent execution)
        - "data_validation"
        - "error_handling"

    status: "running"            # Current execution status (idle/running/completed/failed)
    state:                       # Current runtime state (key-value pairs)
      processed_count: 1500
      last_update: "2025-09-18T10:30:00Z"
```

### Declarative Configuration Philosophy

MyWant embraces **declarative configuration** - you describe the **desired end state** rather than the steps to achieve it:

**❌ Imperative (Traditional)**:
```go
func processData() {
    data := readInput()
    cleaned := cleanData(data)
    validated := validateData(cleaned)
    writeOutput(validated)
}
```

**✅ Declarative (MyWant)**:
```yaml
wants:
  - metadata: {name: "data-cleaner", type: "cleaner"}
    spec: {params: {cleaning_rules: "standard"}}

  - metadata: {name: "data-validator", type: "validator"}
    spec:
      params: {validation_schema: "v2"}
      using: [{type: "cleaner"}]
```

### Recipe System

**Recipes** provide reusable component templates:

```yaml
# yaml/recipes/data-pipeline.yaml
recipe:
  parameters:
    input_format: "csv"
    batch_size: 1000

  wants:
    - type: "data_reader"
      params: {format: input_format, batch_size: batch_size}
    - type: "data_validator"
      using: [{type: "data_reader"}]
```

#### Recipe Storage Locations

レシピファイルは2箇所から読み込まれます:

| 場所 | パス | 用途 |
|------|------|------|
| ビルトイン | `yaml/recipes/` | リポジトリ同梱のサンプル・共有レシピ |
| ユーザー保存 | `~/.mywant/recipes/` | "Save as Recipe" で保存したレシピ |

サーバー起動時に両方のディレクトリを自動的にスキャンし、レシピレジストリに登録します。

#### Save as Recipe

デプロイ済みの Want を再利用可能なレシピとして保存できます。

**ダッシュボード (UI) から保存:**

1. Want の詳細サイドバーを開く（target want のみ有効）
2. "Save Recipe" ボタンをクリック
3. 名前・説明・バージョン・カテゴリを入力して保存

保存先: `~/.mywant/recipes/{recipe-name}.yaml`

**CLI から保存:**

```bash
./bin/mywant recipes from-want <WANT_ID> --name "my-recipe"
# Short: ./bin/mywant r fw <WANT_ID> -n "my-recipe"
```

**保存されるYAML構造:**

```yaml
recipe:
  metadata:
    name: my-recipe
    description: "Optional description"
    version: "1.0.0"
    category: general        # general / approval / travel / mathematics / queue
    custom_type: ""          # オプション: カスタム型名
  wants:
    - metadata:
        name: child-want-name
        type: want-type
        labels: {}
      spec:
        params: {...}
        requires: [...]
  state:
    - name: field_name       # 子 Want の capabilities から自動検出
      description: ""
      type: ""
  parameters: {}
```

**起動時の自動ロード:**

サーバーは起動時に以下の順序でレシピをロードします:

```
1. yaml/recipes/          → ビルトインレシピ (ScanAndRegisterCustomTypes)
2. ~/.mywant/recipes/     → ユーザー保存レシピ (ScanAndRegisterCustomTypes)
```

`~/.mywant/recipes/` が存在しない場合はスキップされます（エラーにはなりません）。

## Connection Patterns & State Management

### Label-Based Connection Patterns

MyWant uses **label selectors** for flexible connectivity:

```yaml
# Sequential Pipeline
wants:
  - metadata: {name: "generator", type: "source", labels: {role: "producer"}}

  - metadata: {name: "processor", type: "transform", labels: {role: "processor"}}
    spec:
      using: [{role: "producer"}]  # Sequential dependency

  - metadata: {name: "sink", type: "destination"}
    spec:
      using: [{role: "processor"}] # Final stage
```

```yaml
# Fan-Out Pattern
wants:
  - metadata: {name: "source", type: "generator", labels: {role: "producer"}}

  - metadata: {name: "analyzer", type: "analyzer"}
    spec:
      using: [{role: "producer"}]  # Both connect to same source

  - metadata: {name: "enricher", type: "enricher"}
    spec:
      using: [{role: "producer"}]  # Fan-out from source
```

### Taking a Value From Another Want

`using` says a want *depends* on others. It does not carry a value. Moving a
value between two wants is a separate thing, and which mechanism you need
depends on **which inlet the value has to land in** — the two are not
interchangeable, and picking the wrong one draws the connection on the board
while changing nothing about how the want behaves.

| The value lands in | Provider declares | Consumer declares | What reads it |
|:---|:---|:---|:---|
| a **state** field | `exposes: [{currentState: X, as: KEY}]` | `imports: {KEY: myStateKey}` | `GetState`, and anything reading that state |
| a **parameter** | `exposes: [{currentState: X, asGlobalParam: KEY}]` | `params: {p: {fromGlobalParam: KEY}}` | `GetStringParam` / `GetParameter` — i.e. the want's own code |

An import is live and read-only: the value is never copied, it resolves on
every read. A `fromGlobalParam` parameter is resolved into the want's effective
parameters (`resolvedParams`), which take priority over the literal in
`spec.params` and over the type's default.

```yaml
# state → state
- metadata: {name: weather-watch, type: weather}
  spec:
    exposes:
      - currentState: weather_condition
        as: weather_condition
- metadata: {name: overlay, type: weather_effect}
  spec:
    imports:
      weather_condition: weather_condition

# state → parameter
- metadata: {name: route, type: transit_search}
  spec:
    params: {from: 中野坂上, to: 国分寺}
    exposes:
      - currentState: departure
        asGlobalParam: leave_at
- metadata: {name: alarm, type: reminder}
  spec:
    params:
      message: "そろそろ出る"
      event_time: {fromGlobalParam: leave_at}
```

#### Declaring the source instead of arranging it

Both halves above have to agree on a key, which means writing the provider's
half by hand — and a want that is already running has to be edited to add it.

A reference of the form **`want:<id or name>/<state>`**, written where the
global key goes, says the same thing declaratively: *this value comes from that
want's state*. Nothing else is needed. On reconcile the engine looks for the
publisher, and if the named want is not publishing that field yet it **adds the
expose itself** — `as` for a state inlet, `asGlobalParam` for a parameter one:

```yaml
# The whole wire, written on the consumer alone.
- metadata: {name: alarm, type: reminder}
  spec:
    params:
      message: "そろそろ出る"
      event_time: {fromGlobalParam: "want:route/departure"}
```

```yaml
# The same for a state inlet.
spec:
  imports:
    "want:route/departure": scheduled_at
```

#### Compatible kinds are converted, not refused

A wire can be right and still not usable. A route's `departure` is a `time` —
`"22:47"`, which is what a departure board says — and a reminder's `event_time`
is a `datetime`, an instant. Both are the moment to leave; only the writing
differs.

Both ends already declare what they deal in (`subType` on the state field and on
the parameter). When they differ by writing rather than by meaning, the wire
registers the conversion and the parameter reads its own kind:

| from | to | reading |
|:---|:---|:---|
| `time` | `datetime` | the NEXT occurrence of that clock time — 00:20 read at 23:50 is twenty minutes away, not sixteen hours ago |
| `date` | `datetime` | midnight, local |
| `datetime` | `time` / `date` | the clock reading / the day |

Anything else is passed through untouched, so a real mismatch stays visible
instead of being papered over with a guess. Conversion happens on every read,
not once when the wire is made: the value behind a live reference changes, and
a conversion done once would be a copy of the first answer.

The reference resolves by id or by name. It is idempotent, so it settles on
every reconcile; it is silent when the named want is not on the board, so a
reference to a want that arrives later resolves when it does; and adding the
expose publishes what the field is already holding rather than waiting for its
next change — which, for a want that has finished, may never come.

### Asking Another Want (Inquiry)

`exposes` / `imports` wire two wants together in advance. An **inquiry** is
asked when needed, of a want found by words: the one asked declares in its
type what it can answer as data — a capability with `returns` — and whoever
asks reads it as the want stands (no model, the want not run again).

```yaml
# smartgolf_check_reserved.yaml — the one asked
capabilities:
  - name: reservations
    description: これからのゴルフの予約の一覧を答えられる
    returns:
      from: reservations            # the state field: a list, or one item
      # key: datetime_rfc3339       # left out: the engine's ItemKey (as Hear's change items)
      labels:                       # a field, or words with {field}
        time: datetime_rfc3339      # set words: time, end (RFC3339), place, title, url
        place: store
        title: "ゴルフ {store} {room}"     # an empty field is left out
        url: url
```

| Who asks | Find who can answer | Ask |
|:---|:---|:---|
| Go (engine/types) | `FindAnswerers("ゴルフの予約", []string{"time"})` | `InquireNamed(want, capability)` / `Inquire(w, capability)` |
| HTTP | `GET /api/v1/answerers?words=ゴルフの予約&labels=time` | `GET /api/v1/wants/{id or name}/capabilities/{name}` (`-`: its only one) |
| Python SDK | `client.wants.answerers("ゴルフの予約", labels=["time"])` | `client.wants.inquire("golf", "reservations")` |

The answer is `{want_name, capability, status, items: [{key, labels, value}]}`
— the same item shape as a murmur's change items, so a want that hears and a
want that asks read alike. Answerers are found by the board's names (a want's
name, what it or its type is called, its constellation — as the robot's look)
or by what the capability says it answers, among those whose items give every
label asked for. One found means that one; several, the asker lists them and
lets the person choose. The robot can use such a capability too
(`use_capability`): it is given the items one a line.

`google_calendar` is the first that asks: asked for in words
(`what: ゴルフの予約`), it finds the SmartGolf want, keeps the calendar to its
reservations (an item's key marks its event), and takes off one cancelled
while still to come. A status of `failed` from the one asked takes nothing off.

### Asking the Person (through the robot)

What a want cannot go on without — which want to ask, leave at Google, what
a hearer proposes — is asked of the person by the robot, their one counter,
in its bubble and its chat (the same card, `AskPicker`). What it can go on
without (a recommendation) is not asked so.

```yaml
# a hear script's output, or w.AskPerson(topic, proposals) from Go
topic: 北新宿店 12/14 9:00 のリマインダー
proposals:
  - id: remind                      # the same each time: answers are learned by it
    ask: いつリマインドしますか？
    multi: true
    choices:                        # each does its own action (none: nothing)
      - {label: 30分前, action: create_want, about: k1, want: {...}}
      - {label: 1時間前, action: create_want, about: k1, want: {...}}
      - {label: いらない}
    recommended: [1時間前]
  - id: remove_reminder             # no choices: はい (its action) / いいえ
    ask: そのリマインダーを消しますか？
    action: delete_wants
    about: k0
    recommended: [はい]
```

A set of several is shown first as a whole — what お任せ would choose — with
[お任せ] [ひとつずつ決める]; one at a time, [あとはお任せ] takes the rest. A
question with no recommendation is always asked. Answered by a button or in
words ("30分前と前日", "お任せで"); "確認することある？" shows what waits.
Questions wait until answered or taken back (`w.WithdrawAsk()`), not on a
timer, and the same one is queued once.

Each answer is kept in `~/.mywant/asks.jsonl` (the want type, the question's
id, what was chosen, and whether it was chosen or left to お任せ). A question
asked again is recommended the person's usual answer — chosen at least twice
and more than half of their latest ten — in place of the type's own; お任せ
answers count for nothing, since they only took the recommendation.

### State Management

MyWant uses **dual-layer state management** and a semantic labeling system known as **GPC** (Goal → Plan → Current).

#### GPC (Goal, Plan, Current) Access Matrix

The system categorizes state fields to define the flow of intent to execution. Different agent types (and Wants acting in specific roles) have defined permissions:

| Entity Role | Goal (Intent) | Plan (Instructions) | Current (Reality) | Primary Responsibility |
|:---|:---:|:---:|:---:|:---|
| **Thinker** | **Write** | **Write** | Read | Initializing goals and generating plans based on Current state. |
| **Monitor** | Read | Read | **Write** | Observing the external world and updating Current state. |
| **Do** | Read | **Read/Clear** | **Write** | Executing plans, clearing them on success, and updating Current. |

#### `child-role` for Cross-Want Coordination

When a Want is part of a hierarchy (e.g., inside a coordinator recipe), it can assume a specific role by setting the `child-role` in its metadata. This determines which labels the child is permitted to write in its parent's state:

- **`thinker`**: Authorized to write to `plan` fields in the parent.
- **`monitor` / `doer`**: Authorized to write to `current` fields in the parent.
- **`admin`**: Full access to all labels (`goal`, `plan`, `current`, `internal`).

#### State Updates in Code

For logic within `Progress()`, always use the semantic labeled methods. These ensure that you are adhering to the GPC governance rules.

```go
// Preferred: Semantic labeled methods (automatically validated)
b.SetGoal("max_retries", 3)
b.SetPlan("next_action", "validate")
b.SetCurrent("status", "processing")

// Batch updates
StoreStateMulti(b, map[string]any{
    "processed_count": 5000,
    "last_update": time.Now(),
})
```

### State History & Subscriptions

```yaml
# State subscriptions between wants
spec:
  stateSubscriptions:
    - wantName: "payment-processor"
      stateKeys: ["status", "transaction_id"]
      conditions: ["status == 'completed'"]
```

## Configuration Examples & Best Practices

### Configuration Examples

```yaml
# Simple Data Processing Pipeline
wants:
  - metadata: {name: "csv-reader", type: "file_reader", labels: {role: "source"}}
    spec:
      params: {file_path: "/data/input.csv", batch_size: 1000}

  - metadata: {name: "data-cleaner", type: "data_cleaner", labels: {role: "processor"}}
    spec:
      params: {cleaning_rules: ["trim_whitespace", "remove_duplicates"]}
      using: [{role: "source"}]

  - metadata: {name: "json-writer", type: "file_writer"}
    spec:
      params: {file_path: "/data/output.json", format: "json"}
      using: [{role: "processor"}]
```

```yaml
# Recipe-Based Configuration
recipe:
  path: "yaml/recipes/etl-pipeline.yaml"
  parameters:
    input_file: "/data/sales-2024.csv"
    output_file: "/data/processed-sales.json"
    validation_level: "strict"
    chunk_size: 5000
```

```yaml
# Agent Integration
wants:
  - metadata: {name: "hotel-booking", type: "hotel"}
    spec:
      params: {hotel_type: "luxury", check_in: "2025-09-20"}
      requires: ["hotel_reservation", "payment_processing"]  # Triggers agent execution
```

### Best Practices

```yaml
# ✅ Good naming and labeling
metadata:
  name: "user-data-processor"     # kebab-case, descriptive
  labels:
    role: "processor"             # Functional role
    layer: "transformation"       # Architecture layer
    domain: "user-management"     # Business domain

# ✅ Well-structured parameters
spec:
  params:
    batch_size: 1000             # Operational parameters
    processing_mode: "strict"    # Business parameters
    database_url: "${DATABASE_URL}"  # Environment variables

# ✅ Flexible connections
spec:
  using:
    - role: "data-source"        # Role-based connection
    - layer: "processing"        # Layer-based connection
      status: "healthy"          # Multi-criteria selection
```

```go
// ✅ Efficient state management (GPC compliant)
b.SetCurrent("processed_count", count)
b.SetCurrent("status", "active")
b.SetCurrent("metrics", map[string]interface{}{
    "throughput": tps,
    "error_rate": errorRate,
})
```

MyWant's declarative want system transforms complex distributed processing into simple, readable configuration that expresses **what you want to achieve** rather than **how to achieve it**.