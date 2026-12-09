# 設定・ローカル実行・エントリポイント・デプロイ

環境変数を足す、`.env` の読み方の細部を知りたい、`cmd/*` やデプロイを触るときに読む。安全に動かすための要点は [AGENTS.md](../../AGENTS.md#ローカルで安全に動かす)。

## 設定（環境変数）

- 読むのは `internal/platform/config` だけ（`os.Getenv` は forbidigo が他所で禁止）。エントリポイントごとに構造体と `Load<Name>()` を 1 つずつ（`LoadAPI`・`LoadWorker`・`LoadCron`・`LoadMigrate`）。ある cmd が別の cmd 用の変数で起動失敗しないようにするため。
- Lambda の外では、どの `Load*`（契約テストの `LoadPostgresTest`・`LoadDynamoTest` も）もプロセスの環境変数に加えてチェックアウトのルートの `.env` を読む（下の「.env の読み方」）。
- 未設定・空は既定値、それ以外で解釈できない値は起動時エラー（全部まとめて報告）。
- 変数名は `.env.example`・`compose.yaml` と揃える。
- 業務ルールの設定は `config.Services`（cmd/api・worker・cron、service を組み立てる所すべてが読む）にフィールドを足し、`.env.example` に書く。

| 変数 | 使う所 | 既定 |
|---|---|---|
| `API_PORT` | cmd/api（ローカル HTTP サーバー） | `8080` |
| `LOG_LEVEL` | 全 cmd | `info`（`debug`/`info`/`warn`/`error`） |
| `API_MAX_BODY_BYTES` | cmd/api | `1048576` |
| `COMPOSE_PROJECT_NAME`、`PG_PORT`、`DYNAMO_PORT` | docker compose / Makefile（`PG_PORT` は `DATABASE_URL` の既定値、`DYNAMO_PORT` はローカルの DynamoDB 接続先にも使う。`COMPOSE_PROJECT_NAME` は契約テストの DB 名・テーブル名にも入る） | `.env.example` の値は `go-keyway`、`5432`、`8000`。`COMPOSE_PROJECT_NAME` が無ければ compose と同じくチェックアウトのディレクトリ名 |
| `JOB_MODE` | cmd/api、cmd/worker、cmd/cron（service がジョブを投入する所すべて） | Lambda 外は `inline`（同じプロセスで同期実行）、Lambda 内は `sqs`。Lambda で `inline` は起動時エラー |
| `JOB_QUEUE_URL_PREFIX` | 同上（`sqs` のとき必須） | なし。キュー URL ＝ この値＋ジョブ名（`https://sqs.<region>.amazonaws.com/<account>/go-keyway-<stage>-job-`、CDK が設定） |
| `DB_DIALECT` | cmd/api、cmd/worker、cmd/cron、cmd/migrate（以下の DB 変数も同じ） | `postgres`（ローカル・Neon）。Aurora DSQL は `dsql` |
| `DATABASE_URL` | cmd/api・worker・cron（`postgres` のとき） | `postgres://app:app@localhost:$PG_PORT/app?sslmode=disable`。Neon は `-pooler` のエンドポイント |
| `DATABASE_MIGRATE_URL` | cmd/migrate（`postgres` のとき） | `DATABASE_URL`。Neon は pooler でない direct エンドポイント |
| `DSQL_ENDPOINT` | `dsql` のとき必須 | なし（`<cluster-id>.dsql.<region>.on.aws`） |
| `AWS_REGION` | `dsql` のとき | `DSQL_ENDPOINT` から取り出す（Lambda は自動で設定） |
| `DB_USER` | `dsql` のとき | `admin`（admin 用トークン）。それ以外のロール名は `dsql:DbConnect` のトークン |
| `DB_MAX_CONNS` | cmd/api・worker・cron | `2`（Lambda は 1 インスタンス 1 リクエスト） |
| `MIGRATE_LOCK_WAIT`、`MIGRATE_LOCK_STALE_AFTER` | cmd/migrate | `1m`、`2m`（ロック待ちの上限、ハートビートがこれより古いロックは引き継ぐ） |
| `TABLE_PREFIX` | DynamoDB を使う cmd。物理テーブル名は `<TABLE_PREFIX>-<table>` | ローカルは `go-keyway-local`。AWS（Lambda・`DYNAMO_ENDPOINT=aws`）では必須（`go-keyway-<stage>`） |
| `DYNAMO_ENDPOINT` | 同上。接続先の明示（[dynamo.md](dynamo.md#ローカルか-aws-か)） | 未設定：Lambda 外は `http://localhost:${DYNAMO_PORT}`、Lambda 内は AWS。`aws` で AWS |
| `DYNAMO_TEST_LIST_SETTLE` | dynamo の契約テスト（`ListSettle`） | DynamoDB Local は `0`、AWS は `10s` |
| `PG_TEST_ALLOW_DSQL` | pg の契約テスト（`DB_DIALECT=dsql` のとき） | `false`。`true` のときだけ設定したクラスタ上で走る（全テーブルの全行を消す）。未設定ならエラーで止まる |

<!-- sample -->
サンプルの設定 `NOTES_RETENTION`（`config.Services.NotesRetention`）は [jobs-cron.md](jobs-cron.md#サンプルの-cron-cleanup)。
<!-- /sample -->

## .env の読み方

**素の `go test`・`go run ./cmd/...` も `.env` を読む**（Makefile が export するのに加えて）。

- Lambda の外では `internal/platform/config` の `Load*` が、作業ディレクトリから上にたどって最初の「このモジュールの `go.mod` がある」ディレクトリ（チェックアウトのルート）の `.env` を読み、環境変数に無い（空の）変数をそこから補う（`internal/platform/config/dotenv.go`）。
- 理由：以前は `.env` を export せずに `go test -tags contract ./...` を走らせると既定のポート 5432、つまり別のチェックアウトの compose の DB に繋がり、そこでマイグレーションを流して壊した。
- 接続先を決める変数（`COMPOSE_PROJECT_NAME`・`PG_PORT`・`DYNAMO_PORT`・`DB_DIALECT`・`DATABASE_URL`・`DATABASE_MIGRATE_URL`・`DSQL_ENDPOINT`・`DYNAMO_ENDPOINT`・`TABLE_PREFIX`）が環境変数と `.env` の両方にあって値が違うと、`config: PG_PORT is "5432" in the environment but "25436" in <path>/.env …` で起動・テストを止める（シェルに別のチェックアウトの `.env` を export したままのことが多い）。`unset` するか `.env` を直す。それ以外の変数（`LOG_LEVEL` など）は環境変数が勝つ。
- `.env` の書式は make と compose が同じに読む範囲：`KEY=VALUE` の行、`#` のコメント、先頭の `export `、値を囲む引用符。変数の展開はしない。
- `.env` が無いチェックアウト（CI）では何も読まず、既定値を使う。その場合も契約テストの DB はプロジェクト名（無ければディレクトリ名）付きなので他のチェックアウトの DB とは別になり（[postgres.md](postgres.md#契約テストの-db)）、万一他のアプリの DB に当たっても pgmigrate が適用済みのマイグレーションの違いを検出して何も流さずに止まる（[pgmigrate.md](pgmigrate.md#マイグレーションの履歴)）。
- 機械が検査しないのは、`.env` も `COMPOSE_PROJECT_NAME` も無いときの `make dev`・`go run ./cmd/...` の接続先（既定のポートの DB）だけ。

## ローカルの道具

- `make dev`：compose（Postgres 16、DynamoDB Local）を起動し、`cmd/api` を通常の HTTP サーバーとして起動。
- `make migrate`：compose の Postgres にマイグレーションを適用（`go run ./cmd/migrate up`）。`.env` が無くても `PG_PORT` の既定値で動く。
- ジョブはローカルでは `cmd/api` の中で同期的に動く（`JOB_MODE=inline`、[jobs-cron.md](jobs-cron.md#経路と実行モード)）。compose に SQS は無い。1 つのジョブを手で流すときは `go run ./cmd/worker <job> '<json>'`、cron を今すぐ 1 回動かすときは `go run ./cmd/cron <name>`。
- `make build`：`cmd/*` を linux/arm64 の `bootstrap` にビルドし `dist/<name>.zip`（固定 mtime で再現可能）。
- `make help` で全ターゲットを表示。
- Lambda 上では各 cmd が `AWS_LAMBDA_RUNTIME_API` を見て Lambda のハンドラに切り替わる。

## エントリポイント

| cmd | Lambda のとき | Lambda 外 | 設定 |
|---|---|---|---|
| `cmd/api` | `lambdahttp.Start`（HTTP API payload 2.0） | HTTP サーバー（`API_PORT`） | `config.LoadAPI` |
| `cmd/worker` | `lambdaevent.StartSQS`（全ジョブキューのイベントソース、`ReportBatchItemFailures`） | `go run ./cmd/worker <job> '<json>'` で 1 件実行。引数なしは使い方を出して終了 2 | `config.LoadWorker` |
| `cmd/cron` | `lambdaevent.StartScheduler` | `go run ./cmd/cron <name>` で 1 回実行 | `config.LoadCron` |
| `cmd/migrate` | `lambdaevent.StartCommand`：イベント `{"args":["version"]}` の引数で `Migrator.Run`。空のイベントは `up`。失敗は呼び出しのエラーになる | `go run ./cmd/migrate up \| version \| force <n> \| unlock` | `config.LoadMigrate` |

- `cmd/*` は配線だけで、業務ロジックを置かない。
- `internal/app` の `NewAPI`・`NewWorker`・`NewCron` は同じ `newCore`（ストア・enqueuer・service・ジョブ登録）を使い、それぞれ `http.Handler`、`func(ctx, name, body) error`、`func(ctx, name, scheduledTime) error` を返す。Lambda の型は返さない。

## デプロイ

`infra/`。詳細は `infra/README.md`。

- `make deploy STAGE=dev`：`make build` → `cdk deploy --require-approval never`。出力は `infra/cdk-outputs-<stage>.json`。`make synth`・`make destroy` も同じ変数（`STAGE`、`EPHEMERAL=true`、`POSTGRES=dsql|neon`、`NEON_SECRET`）を取る。
- 作られるもの：Aurora DSQL クラスタ（`POSTGRES=neon` なら作らない）、DynamoDB テーブル（`db/dynamo`）、Lambda 4 つ（`provided.al2023`・arm64）とロググループ、HTTP API（`$default` ステージにスロットリング）、ジョブごとの SQS キュー＋DLQ（worker の同時実行はキューごとに `jobMaxConcurrency`）、cron ごとのスケジュールと cron DLQ、マイグレーション用の Trigger。VPC・NAT・RDS Proxy は無い。
- **マイグレーションはデプロイ中に走る**：Trigger が migrate 関数（マイグレーションを埋め込んでいる）が変わったデプロイごとに `up` を同期実行し、api・worker・cron はその後に更新される。失敗するとデプロイが失敗する（api・worker・cron はまだ古いまま）。
- API には認証が無い（範囲外）。スロットリングの値は `infra/stack.go` の `APIThrottleRateLimit` / `APIThrottleBurstLimit`。
- 物理名はすべて `go-keyway-<stage>-...`。アプリはテーブル名を `TABLE_PREFIX`、キュー URL を `JOB_QUEUE_URL_PREFIX` から導出するので、テーブルやジョブを足しても環境変数は増えない。

### ロールバックと古いコミットの再デプロイ

CloudFormation のロールバックは Trigger も古いプロパティで更新し直すので、**古い migrate が新しいスキーマに対して `up` を実行する**。古いコミットを再デプロイしたときも同じ。DB のバージョンが埋め込んだ最新より新しく clean なら、migrate は何もせず WARN を出して成功する（[pgmigrate.md](pgmigrate.md#db-の方が新しいとき)）。つまり**ロールバックしてもスキーマは戻らず**、古いコードが新しいスキーマで動く。だからマイグレーションは expand-only（足すだけ）にする。列やテーブルを消すのは、それを使うコードを消したデプロイの後の別のデプロイで行う（`DROP COLUMN` 自体は lint を通るので、順序は守る責任がある）。

## 既知の制限（直していない振る舞い）

- API Gateway の統合タイムアウト（30 秒）を超えた HTTP リクエストは、API Gateway 自身のエラー（problem+json でも `request_id` 付きでもない）になる。api 関数のタイムアウトは 29 秒で、HTTP アダプタには SQS・cron のような締め切りの予備時間が無い。
- マイグレーションが実際にロックを失ったときの停止と、DB の方が新しいときの WARN は、Aurora DSQL 上でその状況を作って確かめてはいない（[pgmigrate.md](pgmigrate.md#aws-上で確かめたことまだ確かめていないこと)）。
