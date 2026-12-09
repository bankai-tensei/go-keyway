# AGENTS.md

このリポジトリは AWS Lambda 上で動く Go の Web API／イベント処理アプリのテンプレートと、コード生成 CLI（`tools/gen`）です。主な利用者はコーディングエージェントです。

- **この文書は作業の前に最後まで読む。** 詳しい手順は `docs/agents/` にあり、下の「作業ごとの入口」で自分の作業に要るものだけを読む。
- 規約はできる限りコンパイラ・linter・テスト・CI で機械的に検査され、エラーメッセージが直し方と根拠の文書を示す。**機械が検査しないルールは最後の「機械が検査しないルール」に全部並べてあり、守る責任はあなたにある。**
- 設計判断の根拠は `docs/decisions/`（特に `0001-verified-facts.md`：ライブラリのバージョンと Aurora DSQL の制約）。

## 作業ごとの入口

| やりたいこと | 読むもの（この文書に加えて） |
|---|---|
| テンプレートから自分のアプリを始める（モジュールパスを変える・サンプルを消す） | [template.md「モジュールパスを変える」](docs/agents/template.md#モジュールパスを変える)（`go run ./tools/gen rename-module <新しいモジュールパス>`。`sed` で置き換えない）、[template.md「サンプルを消す」](docs/agents/template.md#サンプルを消す) |
| リソース（CRUD）を足す | [gen.md](docs/agents/gen.md)、[testing.md「テストの入力」](docs/agents/testing.md#テストの入力)。pg なら [postgres.md](docs/agents/postgres.md)、dynamo なら [dynamo.md](docs/agents/dynamo.md) |
| フィールド（カラム）を足す・変える | 下の「フィールドを足す・変える」、pg は [postgres.md「カラムを足す」](docs/agents/postgres.md#カラムを足す)、dynamo は [dynamo.md「書式」](docs/agents/dynamo.md#書式) |
| 既存リソースにエンドポイントを足す | [extending.md「手で足すエンドポイント」「リソースの手書きの拡張」](docs/agents/extending.md)、[api.md](docs/agents/api.md) |
| ワークフロー（貸出・申込など業務ルールのある操作）を足す | 上の行に加えて [api.md「409 の理由」](docs/agents/api.md#409-の理由)、[transactions.md](docs/agents/transactions.md)（トランザクション、書き込みスキュー、親の行に書く）、[testing.md「実 DB で service を確かめる」](docs/agents/testing.md#実-db-で-service-を確かめる)（並行性のテスト）、[extending.md「生成した操作を外す」](docs/agents/extending.md#生成した操作を外す) |
| 一意性（「利用者と部屋の組は 1 つ」）、所有者ごとの一覧、参照先の存在確認を足す | [extending.md「よくある要件の形」](docs/agents/extending.md#よくある要件の形) |
| クエリ・repository のメソッドを足す | [postgres.md「クエリを足す」](docs/agents/postgres.md#クエリを足す)（pg）、[dynamo.md](docs/agents/dynamo.md)（dynamo）、[extending.md「リソースの手書きの拡張」](docs/agents/extending.md#リソースの手書きの拡張) |
| service に依存（repository・ジョブの投入）を足す、テストダブルを書く | [extending.md「service の依存を増やす」](docs/agents/extending.md#service-の依存を増やす) |
| ジョブ（SQS）・cron を足す | [jobs-cron.md](docs/agents/jobs-cron.md)、[gen.md「gen job と gen cron」](docs/agents/gen.md#gen-job-と-gen-cron) |
| サンプル（ジョブ・cron・テストダブル・並行性のテスト）の書き方を見る（サンプルを消した後も） | [template.md「サンプルの見本」](docs/agents/template.md#サンプルの見本) |
| マイグレーションを書く・migrate が失敗した | [postgres.md「マイグレーション」](docs/agents/postgres.md#マイグレーション)、[pgmigrate.md](docs/agents/pgmigrate.md) |
| テストを書く | [testing.md](docs/agents/testing.md) |
| エラーの返し方・API の検証・middleware | [api.md](docs/agents/api.md) |
| 設定（環境変数）を足す・cmd やデプロイを触る | [runtime.md](docs/agents/runtime.md) |
| 層・lint のルールを変える、lint の報告の理由を知る | [lint.md](docs/agents/lint.md) |
| `tools/gen` のテンプレート・サンプルを触る | [template.md](docs/agents/template.md)、[gen.md](docs/agents/gen.md) |

## 作業の進め方

1. **新しいリソース・ジョブ・cron は `gen` で作る。白紙からファイルを作らない**（[gen.md](docs/agents/gen.md)）。
   - `go run ./tools/gen resource <複数形> --fields "title:string,body:text,published_at:time?" [--store=pg|dynamo] [--singular <name>] [--dry-run]`：CRUD リソース一式。サーバーだけが設定するフィールドは `status:string:readonly`、別のリソースを指すフィールドは `room_id:uuid:ref=rooms`。
   - `go run ./tools/gen job <name> --service=<単数形> [--dry-run]`：SQS ジョブの雛形。
   - `go run ./tools/gen cron <name> --schedule "rate(1 hour)" --service=<単数形> [--dry-run]`：定期処理の雛形。
   - job・cron のハンドラは**スタブで生成される**（`ErrNotImplemented` を返し、生成直後のテストはそのエラーを期待する）。実装と一緒にテストを書き換える（[jobs-cron.md「ジョブを生成したら」](docs/agents/jobs-cron.md#ジョブを生成したら)）。
2. **既存リソースに手でロジックを足すときは、生成されたファイルには配線だけを書き、中身は隣の `<単数形>_<話題>` のファイルに置く**（`internal/service/note_index.go`、`db/queries/note_index.sql` など。[extending.md](docs/agents/extending.md#リソースの手書きの拡張)）。
3. **API を変えるとき**：`api/openapi.yaml` を編集 → `make generate` → コンパイルエラーに従って `internal/handler` を直す（[api.md](docs/agents/api.md#openapi-の書き方)）。
   - エンドポイントを足すときの所有・tag・operationId・スキーマ名・置き場所は 1 つの規則（[extending.md「手で足すエンドポイント」](docs/agents/extending.md#手で足すエンドポイント)。`go run ./tools/gen check` が一部を検査）。
   - **業務ルールのある操作（ワークフロー）を手で足したら、それを迂回できる生成された操作を外す**（例：`POST /books/{id}/loans` を足したら `POST /loans`・`PUT /loans/{id}` を外す。[extending.md「生成した操作を外す」](docs/agents/extending.md#生成した操作を外す)）。
   - 業務ルールで拒否するときは 409 に理由を付け（`domain.NewConflict`、[api.md「409 の理由」](docs/agents/api.md#409-の理由)）、そのオペレーションに `"409"` の応答を宣言する。
4. **クエリを足すとき**：`db/queries/*.sql`（pg、[postgres.md](docs/agents/postgres.md#クエリを足す)）または `db/dynamo/*.yaml`（dynamo、[dynamo.md](docs/agents/dynamo.md)）を編集 → `make generate`。
5. **`internal/gen/` は手で編集しない。** すべて生成物（ヘッダに `DO NOT EDIT`）。CI は `make generate` 後の `git diff --exit-code` で、生成物が最新でないと失敗する。`api/openapi.yaml` も `make generate` が正規形に整形するので、整形差分を残さない。
6. 判断に迷ったら「エージェントが迷わないか」「間違いが機械的に検出されるか」で決め、理由を commit メッセージか `docs/decisions/` に短く残す。

### フィールドを足す・変える

1. 次の順に直す。型の対応は [gen.md「フィールド型の対応」](docs/agents/gen.md#フィールド型の対応)。
   1. `api/openapi.yaml` の `<Resource>`（応答）と `<Resource>Input`（リクエスト）の両スキーマ
   2. `domain.<Resource>`
   3. `service.<Resource>Input` とその `<resource>()` 変換
   4. handler の `<resource>Input` / `<resource>Response`
   5. repository：pg はマイグレーションとクエリ（[postgres.md「カラムを足す」](docs/agents/postgres.md#カラムを足す)）、dynamo は宣言ファイル（[dynamo.md](docs/agents/dynamo.md#書式)）
   6. テストの入力 `servicetest.<R>Input`（`internal/service/servicetest/<r>.go`）と、それを写す HTTP テストの `test<R>Input`（[testing.md](docs/agents/testing.md#テストの入力)）
2. **直し忘れは `make lint` が落とす。** keywaylint の `allfields` が、層の境目の変換で抜けたフィールドをフィールド名と行つきで報告する（例：`internal/handler/book.go:80:9: allfields: this api.Book literal does not set Shelf: …`、`internal/repository/pg/book.go:27:42: allfields: this pggen.CreateBookParams literal does not set Shelf`、`allfields: bookInput never reads b.Shelf (of api.BookInput)`）。1 つ直すと次の層の報告が出るので、出なくなるまで順に直す。
   - 意図して空にするフィールドは `Shelf: nil` のように明示する（抑止コメントは無い）。
   - 契約テストの harness が新しいフィールドを埋めていなければ `make test-contract` が `the Harness is wrong … Shelf` で落ちる。
   - pg の `SELECT` で列の位置を間違えると `make generate` が `sqlcorder` で落ちる。

## 作業完了の定義

次がすべて通り、`git status` に生成物の差分が無いこと。

```sh
make generate && make lint && make test && make test-contract
```

- 層ルール（depguard）や forbidigo の適用範囲を触ったときは `make lint-selftest` も通す。
- `tools/gen`（テンプレート・命名）を触ったときは `make test-gen` も通す。
- `infra/stack.go` を触ったときは `make test-infra` を通す。`make test` は `infra/node_modules` が無いと `infra/` のスタックのテストを飛ばし、`infra stack tests: SKIPPED … Run make test-infra` と表示する。`make test-infra` は `infra/node_modules` を入れて（`npm ci`）から必ず走らせる。
- `make ci` は CI と同じ手順（generate＋差分検査、lint、lint-selftest、infra-deps、test（infra のテストを含む）、test-contract、test-gen、test-remove-samples、test-rename-module、build、synth）をまとめて実行する。
- テストを 1 つだけ（または 1 パッケージだけ）走らせるときも素の `go test` でなく make を使う：
  - `make test-contract RUN=<正規表現> [PKG=<パッケージ>]`（例 `make test-contract RUN=TestBookService_LastCopy PKG=./internal/app/`。compose を起動し、`-race` つきで走らせる）
  - `make test RUN=<正規表現> [PKG=<パッケージ>]`（`PKG` を付けると `infra/` のテストは飛ばす）
- `make lint` が整形（`File is not properly formatted (gofmt)`／`(goimports)`）で落ちたら `make fmt`（素の `gofmt -l` が通っても落ちることがある。[lint.md「整形」](docs/agents/lint.md#整形)）。`go mod tidy -diff`（ルート・`infra/`・`tools/tools.mod` の 3 つ）で落ちたら `make tidy`。

## ローカルで安全に動かす

- **`.env.example` を `.env` にコピーする。** git worktree やテンプレートのコピーを並行して使うときは、チェックアウトごとに `COMPOSE_PROJECT_NAME` とポート（`PG_PORT`・`DYNAMO_PORT`・`API_PORT`）を変える（DB の取り合いを防ぐ）。並行して使うチェックアウトには必ず `.env` を置く。
- コマンドは make で走らせる（Makefile が `.env` を読んで export する）。素の `go test`・`go run ./cmd/...` も、Lambda の外では `internal/platform/config` がチェックアウトのルートの `.env` を読む。
- 環境変数と `.env` で接続先（`PG_PORT` など）が食い違うと `config: PG_PORT is "5432" in the environment but "25436" in <path>/.env …` で止まる。`unset` するか `.env` を直す（詳細は [runtime.md「.env の読み方」](docs/agents/runtime.md#env-の読み方)）。
- 契約テストは `make dev` の DB でなく、プロジェクト名付きの専用の DB・テーブルを使う（[postgres.md「契約テストの DB」](docs/agents/postgres.md#契約テストの-db)）。
- `make dev`：compose（Postgres 16、DynamoDB Local）と `cmd/api` を起動。`make migrate`：compose の Postgres にマイグレーションを適用。`make help` で全ターゲット。
- ジョブはローカルでは `cmd/api` の中で同期的に動く（`JOB_MODE=inline`）。1 つのジョブを手で流すのは `go run ./cmd/worker <job> '<json>'`、cron を今すぐ 1 回動かすのは `go run ./cmd/cron <name>`。
- DynamoDB の宣言を変えたら、ローカルのテーブルは `docker compose down -v` で作り直す。
- 契約テストを DSQL（`PG_TEST_ALLOW_DSQL`）や AWS の DynamoDB（`DYNAMO_ENDPOINT=aws`）に向けると、そのテーブルの行を全部消す。共有の環境には向けない（[postgres.md「契約テストの DB」](docs/agents/postgres.md#契約テストの-db)）。

## 層のルール

依存方向は `handler → service → repository → gen`。`domain` はどこからでも参照してよい。depguard（`.golangci.yml`）が強制する。理由つきの全体は [lint.md「層のルール（depguard）」](docs/agents/lint.md#層のルールdepguard)。

| 対象 | 禁止（または許可だけ） |
|---|---|
| `internal/handler/**` | `internal/repository`、`internal/gen/pg`・`dynamo`、`pgx`、`aws-sdk-go-v2`。`job`・`cron` はさらに `net/http`、`internal/gen/api` |
| `internal/handler/**`・`internal/service/**` | `internal/platform`（全部。テスト含む） |
| `internal/service/**` | `net/http`、`aws-lambda-go`、`internal/gen`、`internal/repository`（`_test.go` と `servicetest` だけ `memory` を許可）、`internal/handler`、`pgx`、`aws-sdk-go-v2` |
| `_test.go` 以外のすべて | `internal/service/servicetest`、`internal/platform/pgtest` |
| `internal/repository/**` | `internal/service`、`internal/handler`、`internal/app`、`net/http` |
| `internal/platform/**` | `internal/handler`、`service`、`repository`、`app`、`apperr` |
| `internal/apperr/**` | `internal/repository`、`service`、`handler`、`internal/gen/pg`・`dynamo` |
| `internal/domain/**` | 標準ライブラリと `github.com/google/uuid` だけ |
| `cmd/**` | 標準ライブラリ、`internal/app`、`internal/platform` だけ |
| `internal/app/**`（`_test.go` を除く） | `reflect`、DI コンテナ |
| `lambdahttp`・`lambdaevent` 以外のすべて | `github.com/aws/aws-lambda-go`（`httpmw` のテストは API Gateway のイベントを組み立ててよい） |

- ルールを足したり変えたりしたら `make lint-selftest` にケースを足す（depguard は一致しない glob を黙って無視するため）。
- ほかに forbidigo が場所を限って禁止するもの：`os.Getenv`・`os.LookupEnv`（config 以外）、`time.Now`・`uuid.New*`（service・handler。注入した `Clock`／`IDGenerator` を使う）、`time.Sleep` など（service）、`context.Background`／`TODO`（`internal/` のテスト以外）、生成された API のエラー応答型（handler）、`log.Print*`・`fmt.Print*`（`tools/`・`cmd/` の `fmt.Print*` を除く）。一覧は [lint.md「その他の lint ルール」](docs/agents/lint.md#その他の-lint-ルール)。
- `//nolint` で depguard・forbidigo・カスタム analyzer を黙らせることはできない（`nolintguard`）。正当な例外は `.golangci.yml` に理由つきで書き、selftest にケースを足す。
- カスタム analyzer（`txenqueue`・`txctx`・`pgaccess`・`allfields`・`conflictreason`・`jobpayload`）に抑止コメントは無い。正しいコードが報告されたら analyzer の方を直す（[lint.md「カスタム analyzer」](docs/agents/lint.md#カスタム-analyzer)）。

## 規約の要点

### service と handler の分担

- **handler**（`internal/handler/<resource>.go`）：生成されたリクエスト型 → service の引数への変換、service の呼び出し、結果 → 生成された応答型への変換だけ。API 型と domain 型の変換関数（`<resource>Input`、`<resource>Response`、`<resource>ListResponse`）もこのファイルに置く。業務ルール・時刻・ID・ステータスコードの判断を書かない。
- **エラーは `return nil, err` するだけ**。ステータスコードを選ばない、エラー応答を自分で書かない。service・repository は `internal/domain` のエラーを返し、`internal/apperr` が HTTP に変換する（[api.md「エラー」](docs/agents/api.md#エラー)）。
- **service**（`internal/service/<resource>.go`）：業務ルールのすべて。
  - ID の生成（注入された `IDGenerator`）、`CreatedAt`/`UpdatedAt` の設定（注入された `Clock`）、すべての時刻の `domain.NormalizeTime`、一覧の `Limit` の正規化（0 → `domain.DefaultLimit`、範囲外は `domain.ErrInvalidArgument`）、更新時の `CreatedAt` の保持（`TxRunner.Run` の中で取得してから置換）、トランザクション境界。
  - スキーマで表せない入力検証もここに書き、`domain.InvalidArgument(domain.FieldError{...})` を返す。生成される `<Resource>Input.validate()` が `Create`・`Update` の最初に呼ばれ、時刻フィールドの範囲を `domain.CheckTime` で検査する。検証を足すならここ。
  - HTTP・生成された API 型・pgx・AWS SDK を知らない。repository interface は service 側で定義する。
- **service のコードは保存先に依存しない。** pg のリソースには pg の `TxRunner` を、dynamo のリソースには `service.NoTx{}`（原子性なし）を `internal/app` で渡す。違いはそれだけ。

### pg と dynamo の選び方

ストレージはリソース単位で選ぶ（既定は `gen.yaml` の `default_store: pg`、`--store` で上書き）。service から見えるのはリソースごとの repository interface だけで、両実装は同じ契約テスト（[testing.md](docs/agents/testing.md#repository-の契約)）を通る。

- **pg（Aurora DSQL / Neon）**：強い整合性が必要、複数リソースにまたがるトランザクション、複雑な検索・集計。
- **dynamo**：キーアクセス中心、高スループット、1 リソース 1 テーブル（シングルテーブル設計はしない）。トランザクションは 1 リポジトリ内の `TransactWriteItems` に限る。一覧は結果整合（取得は強整合）。
- **複数リソースにまたがる強い整合性や、並行性で破れるルールがあるなら pg を選ぶ。**

### pg で書くときの必須事項

本番は Aurora DSQL（[postgres.md「Aurora DSQL のルール」](docs/agents/postgres.md#aurora-dsql-のルール)）。

- マイグレーションは 1 ファイル 1 文・冪等・DML なし・許可リストの文だけ（`migrationlint` が検査）。
- 同時実行は楽観的（`40001`）。`TxRunner.Run` に渡す関数は再試行されるので冪等に書き、**ジョブの投入（`Enqueue`）は `Run` から戻った後**に行う（`txenqueue` が検査）。
- 複数の行を読んで判断し別々の行に書くトランザクションは、共有する親の行にも書く（[transactions.md「書き込みスキュー」](docs/agents/transactions.md#書き込みスキュー)）。

### 設定・ログ

- 環境変数を読むのは `internal/platform/config` だけ。業務ルールの設定は `config.Services` にフィールドを足し、`.env.example` に書く（[runtime.md「設定（環境変数）」](docs/agents/runtime.md#設定環境変数)）。
- ログは `log/slog` の JSON。ロガーは引数で渡し、`InfoContext` など `*Context` 版で書く（`request_id` が付く）。

## ファイルの置き場所

| 置くもの | 場所 |
|---|---|
| API 定義（唯一の正） | `api/openapi.yaml`（OpenAPI 3.0.3。共有部品は [api.md](docs/agents/api.md#openapi-の共有部品)） |
| マイグレーション（Postgres） | `db/migrations/NNNNNN_<name>.up.sql` / `.down.sql` |
| sqlc のクエリ | `db/queries/<resource>.sql`（1 リソース 1 ファイル） |
| DynamoDB 宣言ファイル | `db/dynamo/<resource>.yaml`（1 リソース 1 ファイル 1 テーブル） |
| 生成物（手編集禁止） | `internal/gen/api`（oapi-codegen）、`internal/gen/pg`（sqlc）、`internal/gen/dynamo`（自作） |
| HTTP ハンドラ | `internal/handler/<resource>.go`（`<Resource>Handler`、`handler.Server` に埋め込む）。手で足す操作は `<resource>_<話題>.go` |
| ジョブ・cron ハンドラ | `internal/handler/job/<name>.go`、`internal/handler/cron/<name>.go`。登録は `internal/app/jobs.go`・`cron.go`、キュー・スケジュールは `infra/stack.go` |
| 業務ロジック・repository interface | `internal/service/<resource>.go`（`<Resource>Repository`・`<Resource>Input`・`<Resource>Service`）。共有部品（`TxRunner`・`NoTx`・`Clock`・`IDGenerator`・一覧の `Limit` 正規化）は `internal/service/service.go` |
| テスト用の時計・ID・入力・テストダブル | `internal/service/servicetest/`（`_test.go` からだけ import） |
| repository 実装 | `internal/repository/pg/`（`<resource>.go` と共通の `tx.go`）、`internal/repository/dynamo/`（`<resource>.go` と共通の `dynamo.go`） |
| 契約テスト | `internal/repository/contracttest/`（スイートとリソースごとの harness `<resource>.go`。パッケージ自体に build tag は無く、pg・dynamo 側の `_test.go` が build tag `contract` を付けて呼ぶ） |
| インメモリ repository | `internal/repository/memory/`（契約の参照実装、service・handler のテストダブル） |
| 実 DB で service を確かめるテスト | `internal/app/<r>_<話題>_contract_test.go`（build tag `contract`。DB の準備と `pgtest.Barrier` は `internal/platform/pgtest`） |
| エンティティ・ドメインエラー・ジョブのペイロード | `internal/domain/`（ペイロードは `job_<name>.go`、`domain.JobPayload` は `job.go`） |
| エラー → HTTP 変換 | `internal/apperr/`（ここ以外でエラー応答を書かない） |
| 汎用基盤 | `internal/platform/<name>/`：config、logger、httpmw、lambdahttp（API Gateway）、lambdaevent（SQS・Scheduler・migrate の直接起動、inline のジョブ投入）、jobqueue（SQS への投入）、pgpool、pgmigrate、pgretry（`40001` 再試行）、sqlstmt（SQL 文の分割・分類）、awsclient（AWS SDK の設定とクライアント）、ddb（DynamoDB の共通ランタイム） |
| 依存の組み立て | `internal/app/`（手書き。repository と service の生成は `api.go` の `newServices` 1 か所で、API・worker・cron が `core.go` の `newCore` で共有する） |
| エントリポイント | `cmd/<name>/main.go`（api、worker、cron、migrate。業務ロジックを置かない） |
| IaC | `infra/`（独立した Go モジュール（CDK）。`make synth` / `make deploy`） |
| ジェネレータ・lint ツール | `tools/gen/`、`tools/lint/`（ルートモジュールの一部、`go run ./tools/...`） |
| ツールのバージョン固定 | `tools/tools.mod`（`go tool -modfile=tools/tools.mod <name>`。`tools/go.mod` にしない：入れ子モジュールになり `go run ./tools/gen` が壊れる） |
| ジェネレータ設定 | `gen.yaml`（`default_store: pg`） |
| サンプルの見本（ビルドされない写し） | `docs/examples/<元のパス>.txt`（手で編集しない。[template.md](docs/agents/template.md#サンプルの見本)） |

## 文書への参照の書き方

コード・メッセージ・テンプレート・文書から規約を指すときは、節番号を使わず**ファイルと見出し**で書く。`go test ./tools/gen/internal/docrefs`（`make test` に含まれる）が、どれも実在することを検査する（サンプルを消した後のツリーでも）。

- Markdown の中：相対リンク `[…](docs/agents/gen.md#命名規約)`。アンカーは GitHub と同じ規則で見出しから作る（英字は小文字、記号と全角の括弧・句読点は消す、空白は `-`）。
- それ以外（Go のコメント・エラーメッセージ・YAML・Makefile など）：`docs/agents/extending.md 「生成した操作を外す」` のように、パスの後に `「見出しそのまま」`（バッククォートは除く）。見出しが要らなければパスだけ。
- 見出しを変えたら、参照も直す（検査が落ちて場所を示す）。サンプルを消すと無くなる見出し（`<!-- sample -->` の中）を、その外から指さない。

## 機械が検査しないルール

ここにあるものだけが、コンパイラ・linter・テスト・CI のどれにも検査されない。ほかの文書に書いたルールには、それを検査する仕組みがある。

1. **再試行される処理は冪等に書く**：`TxRunner.Run` に渡す関数と repository のメソッド（`40001` でやり直される）、ジョブのハンドラ（少なくとも 1 回の配信）、cron のハンドラ（Lambda の再試行と Scheduler の再配送）。冪等性は意味の問題で、型からは分からない。`Run` の中の `Enqueue` だけは `txenqueue` が捕まえる。
2. **マイグレーションは expand-only**。`DROP COLUMN`・`DROP TABLE` は lint を通るが、そのカラム・テーブルを使うコードを消したデプロイの**次の**デプロイで行う（[runtime.md](docs/agents/runtime.md#ロールバックと古いコミットの再デプロイ)）。DynamoDB の宣言ファイルでキー構成を変えるのも同じ。
3. **handler に業務ロジックを書かない**。forbidigo が押さえるのは時刻・ID・エラー応答型だけで、何が業務ルールかは型から分からない。
4. **cron の計算は `ev.ScheduledTime` から**。handler の `time.Now` は禁止されているが、service のメソッドが注入した `Clock` で「今」を読むことは止められない。
5. **ジョブのペイロードはフィールドを足すだけ**（積まれたメッセージがデプロイをまたいで読めるように）。形（ID だけ）は `jobpayload` が検査するが、フィールドの削除・改名は検査しない。
6. **大量の更新・削除はバッチに分ける**（1 トランザクション 3,000 行・10 MiB・5 分、DSQL。[jobs-cron.md](docs/agents/jobs-cron.md#大量削除更新の型)）。実行時のデータ量の問題。
7. **SQL（`db/queries/*.sql`）で `SELECT … FOR UPDATE` の排他に頼らない、`SELECT *`・`OFFSET` を使わない**。sqlc のクエリに対する lint は無い。
8. **`txenqueue` の偽陰性**（関数値、`Enqueue` 以外の interface 経由の呼び出しの先、変数に入れた `Enqueue` のメソッド値、ヘルパーの中の関数リテラル、変数に受けてから捨てたエラー）。`Run` の中で間接的に投入しない。
9. **コミット後の投入が失敗したときの扱い**（エラーを返すか ERROR でログに出すか）はジョブごとの判断（`docs/decisions/0003`）。`_ = …Enqueue(...)` だけは `txenqueue` が拒否する。
10. **手で足すエンドポイントの、handler 以外の置き場所と動詞**（[extending.md](docs/agents/extending.md#手で足すエンドポイント)）。service・repository・クエリ・テストを `<r>_<話題>` のファイルに置くこと、リソースをまたぐワークフローの repository interface とそのダブルを所有リソースの拡張ファイルに置くこと、動詞が操作を正しく表すこと、既存のスキーマで足りるなら新しく作らないこと。（tag・operationId の形・handler のメソッドの置き場所・スキーマ名と、repository のメソッドを同じパッケージのどれかの契約テストが呼ぶことは `gen check` が検査する。判定は名前だけで、テストのファイル名や中身は見ない。）
11. **DynamoDB のテーブルは `db/dynamo/*.yaml` からだけ作る**。`infra/stack.go` に手でテーブルを書くことは検査しない（`infra/` は golangci-lint の対象外）。
12. **`.env` を置く**。`.env` も `COMPOSE_PROJECT_NAME` も無いときの `make dev`・`go run ./cmd/...` は既定のポートの DB（他のチェックアウトの compose のこともある）に繋がる。`.env` があれば食い違いは止まり、契約テストの DB はプロジェクトごとに分かれ、他のアプリの DB は pgmigrate の履歴で拒否される（どれも機械が検査する）。
13. **`allfields` が見ないフィールドの抜け**：service・domain の型を引数に取る関数の読み忘れ（`<R>Input.validate()` は一部しか読まないので検査できない）、テストファイル、対象外のパッケージ。pg の `INSERT` に列を書き忘れたことは契約テスト（保存した値が `Get` で戻らない）が捕まえる。
14. **409 の理由の文面がクライアントに見せてよいものであること**。`conflictreason` が保証するのは定数であることだけ。
15. **拡張ファイルの名前が正しいリソースを指すこと**（[extending.md](docs/agents/extending.md#名前の衝突)）。`gen check` が見るのは `<R>Service`・`<R>Repository`・`<R>Handler` のメソッドを宣言したファイルだけ。追加の SQL・型だけのファイル・テストの名前は検査しない。
16. **書き込みスキューを防ぐ**（[transactions.md](docs/agents/transactions.md#書き込みスキュー)）：複数の行を読んで判断し別々の行に書くトランザクションは、両者が共有する行（親の行）にも書く（または一意インデックスで表す）。`40001` は同じ行への書き込みしか検出せず、どの行の集合にルールがあるかは型から分からない。
17. **並行性で破れるルールを実 DB で確かめる**（[testing.md](docs/agents/testing.md#実-db-で-service-を確かめる)）。どのルールが並行性で破れるかは型から分からないので、`internal/app` の contract テストを書いたか、`pgtest.Barrier` で順序を強制したか、守りを消すとそのテストが落ちることを確かめたかは検査しない（repository の手書きのメソッドに契約テストがあることだけは `gen check` が検査するが、中身は見ない）。
18. **参照（`:ref=`）は書いた時点でしか確かめていない**（[gen.md](docs/agents/gen.md#参照するフィールド)）。外部キーは無いので、参照先の削除は参照元を探さず、参照先の削除と参照元の書き込みが同時に起きれば両方コミットされうる。参照されている項目を消させないなら、参照先の service の `Delete` に規則（と競合への対策）を自分で書く。
