# 0001: 2026-12-03 時点で確認した事実と、そこから決めたこと

テンプレートの設計は、ここに書いた事実に依存している。公式ドキュメント・各リポジトリ・pkg.go.dev を実際に取得して確認した内容で、「未確認」と書いたもの以外は出典を読んでいる。実際の AWS で動かして確かめたことは「AWS 上での検証」の節に分けて書いた。数か月で古くなる領域なので、依存を上げるときはこの文書を見直すこと。

## Aurora DSQL

出典はいずれも `https://docs.aws.amazon.com/aurora-dsql/latest/userguide/` 配下。

- **対応済み**: 外部キー、シーケンス / IDENTITY（`CACHE` 明示必須、bigint のみ）、JSON / JSONB カラム（インデックス不可）、ビュー、部分インデックス、式インデックス、`DROP COLUMN`、`INSERT ... ON CONFLICT`、uuid 型。
- **非対応**: `TRUNCATE`、トリガー、一時テーブル、拡張、配列カラム、`CREATE TYPE`、advisory lock、`ALTER COLUMN TYPE`、主キーの後付け・変更、`SET NOT NULL`。`ADD COLUMN` に `NOT NULL` / `DEFAULT` は付けられない。
- **DDL**: 1トランザクションに DDL は1文。DDL と DML は混在不可。`CREATE INDEX` は `ASYNC` 必須（`CREATE [UNIQUE] INDEX ASYNC ...`）。`job_id` が返り、`CALL sys.wait_for_job($1)` で待つ（トランザクション内では不可）。失敗したインデックスは INVALID のまま残るので `DROP INDEX` する。
- **同時実行**: 楽観的同時実行制御。競合は SQLSTATE `40001`（メッセージに `OC000`）、スキーマ変更直後の他セッションも `40001`（`OC001`）。分離レベルは REPEATABLE READ 固定。`SELECT ... FOR UPDATE` はロックを取らない。
- **上限**: 1トランザクション 3,000 行 / 10 MiB / 5 分。接続寿命 60 分。
- **接続**: ホスト `<cluster-id>.dsql.<region>.on.aws`、ポート 5432、DB 名 `postgres`、TLS 必須。IAM トークンは `github.com/aws/aws-sdk-go-v2/feature/dsql/auth` の `GenerateDbConnectAuthToken`（カスタムロール、`dsql:DbConnect`）と `GenerateDBConnectAdminAuthToken`（`admin` ロール、`dsql:DbConnectAdmin`）。トークンは接続時にだけ検証される。
- **pgx**: ステートメントキャッシュ系の実行モードはスキーマ変更後に失敗する。公式コネクタは `QueryExecModeDescribeExec` を既定にしている。
- **サーバ側の UUIDv7 は無い**（PostgreSQL 16 互換）。`gen_random_uuid()` は動く見込みだが未確認。

決めたこと:

- 主キーは UUIDv7 をアプリ側で生成する。
- マイグレーションは1ファイル1文・冪等（`IF NOT EXISTS` / `IF EXISTS`）。DML は書かない。
- `40001` は repository 層で再試行する。再試行される処理は冪等に書く。
- pgx の実行モードは全方言で `DescribeExec` に統一する。

## AWS 上での検証（2026-12-03、ap-northeast-1 の Aurora DSQL へ実デプロイ）

**確かめたこと**：

- `admin` ロールとしての DSQL の IAM 認証（`GenerateDBConnectAdminAuthToken`、`dsql:DbConnectAdmin`）。
- 3 つのマイグレーションの適用（`CREATE INDEX` → `CREATE INDEX ASYNC` の書き換えと `CALL sys.wait_for_job` を含む）。
- デプロイ時に Trigger が migrate 関数を起動すること、変更の無い再デプロイでは起動しないこと。
- DSQL 上の `INSERT … ON CONFLICT DO UPDATE` と `DELETE … WHERE id IN (SELECT … ORDER BY … LIMIT)`。
- DSQL 上の `40001` の再試行：1 つの note への同時 PUT 20 件がすべて 200、クラスタの `OccConflicts` は 50。
- DynamoDB の契約テストを実テーブルに向けて通したこと。

2 回目のデプロイ（同日、レビュー指摘の修正の後）で確かめたこと：

- pgmigrate のロック確認つきの経路：各マイグレーションの前と `SetVersion` のトランザクション内でロック行を `UPDATE` する形で、3 つのマイグレーションが適用できること。
- 既存の非同期インデックスの状態を読む `SELECT`（`pg_index.indisvalid`）。バージョンを 2 に戻して `up` し直すと、ジョブは始まらず、インデックスが有効と読めて完了する。
- `40001` の再試行がログに出ること（同時 PUT 20 件がすべて 200、INFO の行が 14）。
- cron の失敗時の経路：存在しない cron 名の非同期呼び出しは 3 回実行され（初回と Lambda の再試行 2 回）、`RetriesExhausted` として cron の DLQ に届く。
- ジョブのイベントソースの `MaximumConcurrency`（5）と `ReportBatchItemFailures`、Scheduler の `DeadLetterConfig` と再試行の設定が、デプロイされた実体に入っていること。
- 範囲外の時刻・JSON の後ろの余分なデータが 400 の problem+json になること、`HEAD /healthz` が 200 を返すこと。
- `/notes/%zz` のような不正なパーセントエンコードは API Gateway 自身が 400（HTML）で返し、関数には届かない。アダプタの 400 は API Gateway を通さない呼び出しのためのもの。

**まだ確かめていないこと**（コード中では `UNVERIFIED`）：

- Postgres の契約テストを DSQL に直接向けること。ポート 5432 への外向き通信が許されたネットワークが要る。
- `dsql:DbConnect` の専用ロールでの接続（api・worker・cron は `admin` のまま、`TODO(dsql-app-role)`）。
- Neon 全般（下の節）。
- pgmigrate の、実際にロックを失ったときの停止と、DB の方が新しいときの WARN。どちらも DSQL 上でその状況を作っていない（ローカルの Postgres の契約テストで確かめている）。
- 作成中（ジョブがまだ走っている）の非同期インデックスが `indisvalid = false` と読めるか。有効なインデックスが `true` と読めることだけ確かめた。
- migrationlint に足した DSQL の禁止（B-tree 以外のインデックス方式、`PARTITION BY`、`ADD COLUMN` の列制約）は、DSQL のドキュメントとレビューの指摘に基づく。DSQL に実際に流して拒否されることは確かめていない。

## golang-migrate と DSQL

- 最新は v4.20.1。標準の `postgres` / `pgx/v5` ドライバは DSQL で動かない（`Lock()` が `pg_advisory_lock`、`SetVersion` が `TRUNCATE` を使う）。
- DSQL 用ドライバは上流 PR #1449 が未マージ。
- マイグレーションファイルは単純プロトコルで丸ごと送られ、1つの暗黙トランザクションになる。

決めたこと: `internal/platform/pgmigrate` に `database.Driver` を自作し、ローカル・Neon・DSQL のすべてで同じドライバを使う。

## Neon

- `-pooler` エンドポイントは PgBouncer（transaction mode）。プロトコルレベルのプリペアドステートメントは使える。セッション単位の `SET` や advisory lock は使えない。
- マイグレーションは direct（非 pooler）エンドポイントで行う。
- **未確認**: `DescribeExec` が pooler 経由で問題なく動くか。Neon は実機で検証していない。

## ライブラリ

| 対象 | バージョン | 要点 |
|---|---|---|
| Go | 1.27.4 | `go 1.27` / `toolchain go1.27.4`。標準 `uuid` が入ったが、oapi-codegen が `google/uuid` 型を生成するため全層で `google/uuid` に揃える |
| oapi-codegen | v2.9.0 | `generate: {std-http-server, strict-server, models, embedded-spec}`。OpenAPI は 3.0.3 で書く（3.1 対応は初期段階）。`GetSwagger` は非推奨で `GetSpec` を使う |
| nethttp-middleware | v1.3.1 | `OapiRequestValidatorWithOptions(spec, &Options{...})`。エラーは `ErrorHandlerWithOpts` で受ける（`ErrorHandler` は非推奨）。API Gateway 配下では `spec.Servers` を空にする |
| aws-lambda-go | v1.55.1 | SQS の応答型は `events.SQSEventResponse{BatchItemFailures []SQSBatchItemFailure}`。Lambda 判定は環境変数 `AWS_LAMBDA_RUNTIME_API` |
| aws-lambda-go-api-proxy | — | 2025-05-21 にアーカイブ済み。使わない |
| sqlc | v1.31.1 | cgo 不要（`CGO_ENABLED=0` で WASM パーサ）。`sql_package: pgx/v5` |
| golangci-lint | v2.15.0 | 設定は `version: "2"`。depguard の `files` は絶対ファイルパスの glob（gobwas/glob）。`**/internal/x/**/*.go` は `internal/x/a.go` に一致しないので `**/internal/x/{**/,}*.go` と書く |
| aws-cdk-go | v2.278.0 | CLI（npm `aws-cdk`）は 2.1149.0 で、ライブラリと独立にバージョン管理。`awsscheduler` / `awsschedulertargets` / `awsapigatewayv2` は本体モジュールで GA。Node は 24 / 22 がサポート対象 |
| aws-sdk-go-v2 dynamodb | v1.74.4 | ローカルは `o.BaseEndpoint`。DynamoDB Local は GSI と `TransactWriteItems` に対応（競合例外は出ない） |

### oapi-codegen が生成する形

- std-http: `HandlerWithOptions(si ServerInterface, StdHTTPServerOptions{BaseRouter, Middlewares, ErrorHandlerFunc})`。`ErrorHandlerFunc` はパス・クエリ・ヘッダの束縛エラーで呼ばれる。
- strict: `NewStrictHandlerWithOptions(ssi, middlewares, StrictHTTPServerOptions{RequestErrorHandlerFunc, ResponseErrorHandlerFunc})`。前者はボディのデコード失敗、後者はハンドラが `error` を返したときに呼ばれる。
- エラー応答を problem+json にするには、上の3つとバリデータの `ErrorHandlerWithOpts` の計4か所を塞ぐ必要がある。

決めたこと: 4か所すべてを `internal/apperr` の1関数に集約する。ハンドラはエラーをそのまま `return nil, err` する。

### EventBridge Scheduler

Lambda にはターゲットの `Input` がそのまま届く（エンベロープは無い）。`<aws.scheduler.scheduled-time>` などのプレースホルダを `Input` に書ける。`Input` を省略したときの中身は文書化されていないので、必ず設定する。

## ツールの固定

- `tools/go.mod` を置くと `tools/` が入れ子モジュールになり、`go run ./tools/gen` がルートから実行できなくなる。固定用のファイルは `tools/tools.mod` とし、`go tool -modfile=tools/tools.mod <name>` で呼ぶ。
- `infra/` は独立した Go モジュール（jsii 系の依存をアプリ本体から切り離す）。ルートの `./...` は `infra/` を含まない。

## CDK（実際に動かして分かったこと）

- **Node 26 で問題なく動く。** CDK のサポート表は 24 / 22 だが、CDK for Go が実際に使う jsii ランタイム（jsii-runtime-go v1.143.0 に同梱）は Node 26 を検証済みとして扱い、警告も出ない。CI と `.nvmrc` は表に合わせて 24 のままにする。
- **`npx cdk` の前に `npm ci` が必要。** `infra/node_modules` が無いと、`npx` は固定していない最新の CLI をレジストリから取得してしまう。
- **`npm ci` に `--ignore-scripts` を付けない。** `aws-cdk` パッケージは `%name%.template.go` という Go ファイルを同梱しており、そのままでは `infra/` の `go build ./...` が失敗する。`postinstall` で `node_modules/go.mod` を置き、別モジュールとして Go に無視させている。
- **空のスタックは synth に失敗する。** `cdk.json` の `@aws-cdk/core:validateAgainstDefaultRules` が「Resources が空」をエラーにする。実リソースが入るまで `Placeholder`（無料の `WaitConditionHandle`）を置いている。
- `infra/` は main パッケージ1つのモジュールなので、`go build ./...` をそのまま実行すると `infra` という名前のバイナリが残る。確認には `go vet ./...` を使う。
