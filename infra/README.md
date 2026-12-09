# infra

go-keyway の AWS CDK（Go）アプリ。アプリ本体とは別の Go モジュール（`github.com/bankai-tensei/go-keyway/infra`）で、ルートの `./...` には含まれない。

## 使い方

ルートの Makefile から使う（`STAGE`・`EPHEMERAL`・`POSTGRES`・`NEON_SECRET` を CDK の context に渡す）。

```sh
make synth                                   # go-keyway-dev（毎回 make build で dist/ を作り直してから）
make synth STAGE=prod EPHEMERAL=true
make synth POSTGRES=neon NEON_SECRET=go-keyway/neon
make deploy STAGE=dev                        # make build → cdk deploy --require-approval never
                                             # 出力は infra/cdk-outputs-dev.json
make destroy STAGE=dev                       # 確認あり。保持（RETAIN）のリソースは残る
make test-infra                              # = cd infra && go test ./...（CLI なしでスタックを合成して検証）
```

- `npm ci`（`make infra-deps`）を先に実行する。`node_modules` が無いまま `npx cdk` を叩くと、固定していない最新版の CLI が取得される。
- `npm ci` の postinstall が `node_modules/go.mod` を置く。CLI 同梱の Go テンプレートが `go build ./...` に拾われるのを防ぐためなので、`--ignore-scripts` を付けないこと。
- アカウントとリージョンは CLI が AWS の認証情報から解決する `CDK_DEFAULT_ACCOUNT` / `CDK_DEFAULT_REGION` を使う。
- テストは Node（jsii）を使うが `node_modules` は要らない。関数の zip はテストが一時ディレクトリにダミーを置くので `make build` も要らない。`make test` は `infra/node_modules` があるときだけ infra のテストも流す（`make ci` は先に `make infra-deps` するので常に流れる。1 回だけ）。

## context

| context | Makefile の変数 | 既定 | 意味 |
|---|---|---|---|
| `stage` | `STAGE` | `dev` | `^[a-z][a-z0-9-]{0,15}$`。スタック名 `go-keyway-<stage>`、物理名の接頭辞 `go-keyway-<stage>-` |
| `ephemeral` | `EPHEMERAL` | `false` | `true` で使い捨て：テーブル・キュー・ロググループ・DSQL クラスタはスタック削除で消え（`DESTROY`）、PITR と DSQL の削除保護はオフ。既定は `RETAIN`・PITR あり・削除保護あり |
| `postgres` | `POSTGRES` | `dsql` | `dsql`：DSQL クラスタを作る。`neon`：作らず、`neonSecret` の Secrets Manager シークレット（JSON の `DATABASE_URL` と `DATABASE_MIGRATE_URL`）を使う |
| `neonSecret` | `NEON_SECRET` | — | `postgres=neon` のとき必須。CloudFormation の動的参照で関数の環境変数に入る（ローテーションには再デプロイが要る）。**Neon は AWS 上で未検証** |

## 検証のためのデプロイと後始末

既定（`EPHEMERAL=false`）では、DSQL クラスタ・DynamoDB テーブル・SQS キュー・ロググループは `RETAIN` で、`make destroy` の後も**固定の物理名のまま残る**。そのため同じ `STAGE` をもう一度デプロイすると、名前がぶつかって失敗する（DSQL は削除保護もオン）。

- **確かめるためだけのデプロイは `EPHEMERAL=true` で行う**（`make deploy STAGE=verify EPHEMERAL=true`、`make destroy STAGE=verify EPHEMERAL=true`）。全部スタックと一緒に消える。
- `EPHEMERAL=false` で作った stage を消して作り直すなら、`make destroy` の後に残ったものを手で消す（中のデータも消える）：DSQL クラスタ（削除保護を外してから）、`go-keyway-<stage>-*` の DynamoDB テーブル、`go-keyway-<stage>-job-*`・`go-keyway-<stage>-cron-dlq` の SQS キュー、`/aws/lambda/go-keyway-<stage>-*` のロググループ。
- **どちらの場合も残るもの**：Trigger の provider 関数（CDK のシングルトン `AWSCDK.TriggerCustomResourceProvider`）のロググループ `/aws/lambda/go-keyway-<stage>-AWSCDKTriggerCustomResourceProvi…`。Lambda が初回の実行時に自分で作る（保持期間は無期限）のでスタックの管理外。CDK の `Trigger` にはこの関数のロググループを指定する公開の設定が無く、内部のコンストラクト ID を書き換えるのは CDK の更新で壊れるので、スタックでは扱わない。消すとき：

  ```sh
  aws logs describe-log-groups --log-group-name-prefix "/aws/lambda/go-keyway-<stage>-AWSCDKTrigger" \
    --query 'logGroups[].logGroupName' --output text \
    | xargs -n1 aws logs delete-log-group --log-group-name
  ```

## 構成（`stack.go`）

関心ごとに関数を分け、依存の順に呼ぶ：`addDatabase` → `addTables` → `addFunctions` → `addCronFailureHandling` → `addQueues` → `addAPI` → `addSchedules` → `addOutputs`。

| 何 | 中身 |
|---|---|
| DSQL クラスタ | L1 `AWS::DSQL::Cluster`（v2.278.0 に安定版の L2 は無い）。VPC・NAT・RDS Proxy なし。関数は `DSQL_ENDPOINT`（`<id>.dsql.<region>.on.aws`）に IAM トークンで接続 |
| DynamoDB | `tables_gen.go`（`db/dynamo/*.yaml` から `go run ./tools/gen dynamo` が毎回丸ごと再生成、手で編集しない）。api・worker・cron に読み書き権限 |
| Lambda | api・worker・cron・migrate。`../dist/<name>.zip`、`provided.al2023`、arm64、handler `bootstrap`。明示的なロググループ（`/aws/lambda/go-keyway-<stage>-<name>`、1 か月保持、スタックの削除ポリシー） |
| 環境変数 | 規約から導出：`TABLE_PREFIX`、`JOB_MODE=sqs`、`JOB_QUEUE_URL_PREFIX`、`LOG_LEVEL`、`DB_DIALECT`、`DSQL_ENDPOINT`・`DB_USER`（dsql）または `DATABASE_URL`（neon）。テーブルやジョブを足しても増えない |
| HTTP API | API Gateway v2、payload 2.0、`$default` ステージにスロットリング（`APIThrottleRateLimit` / `APIThrottleBurstLimit`）。**認証は無い** |
| ジョブ | `k.addJob("<name>")` 1 行：キュー `go-keyway-<stage>-job-<name>`（可視性タイムアウト＝worker のタイムアウトの 6 倍）、DLQ（5 回で移動、14 日保持）、worker のイベントソース（`ReportBatchItemFailures`、10 件ずつ、同時実行の上限 `jobMaxConcurrency`＝5。1 インスタンスが最大 `DB_MAX_CONNS` の DB 接続を持つので、上限はキューごとに DB 接続 5 × `DB_MAX_CONNS`）、api・worker・cron に送信権限 |
| cron | `k.addCron("<name>", "rate(1 hour)")` 1 行：EventBridge Scheduler のスケジュール（UTC）→ cron 関数（非同期呼び出し）。`Input` は `{"cron":"<name>","scheduled_time":"<aws.scheduler.scheduled-time>"}`。式は `rate(...)` か `cron(...)` だけ（`cronScheduleForms`。`gen cron` と同じ一覧で、`TestScheduleFormsMatchInfra` が一致を検査） |
| cron の失敗 | 再試行は 2 段（`addCronFailureHandling`）：Scheduler の再試行（`cronSchedulerRetryAttempts`＝3 回・1 時間）は**配送**だけ、ハンドラの**失敗**は Lambda の非同期呼び出しの再試行（`EventInvokeConfig`、`cronLambdaRetryAttempts`＝2 回、最大 1 時間）。それでも駄目な回と配送できなかったイベントは cron DLQ `go-keyway-<stage>-cron-dlq`（14 日保持、出力 `CronDLQUrl`）へ。cron のハンドラは冪等に書く |
| マイグレーション | `triggers.Trigger` が migrate 関数を同期起動（ペイロードなし → `up`）。api・worker・cron はこれに依存する |

- `// gen:insert:infra-jobs`（`addQueues` 内）と `// gen:insert:infra-crons`（`addSchedules` 内）はジェネレータの差し込み位置。消さないこと。ジョブ・cron の名前は `internal/app` の登録と一致していなければならない（`TestJobsMatchInfra` / `TestCronsMatchInfra`）。
- `stack_test.go`：`assertions` によるテンプレートの検証（関数の runtime/arch、Trigger の依存、スロットリング、削除ポリシー、IAM アクション、Neon、ヘルパで足したジョブ・cron）。

### マイグレーションとロールバック

- Trigger は migrate 関数の現在のバージョン（コードと設定のハッシュ）に結び付いている。マイグレーションは migrate のバイナリに埋め込まれているので、**マイグレーションかコードが変わったデプロイごとに 1 回**走る。変更の無い再デプロイでは走らない（`make build` は再現可能で、同じソースなら zip のハッシュも同じ）。
- 失敗（関数のエラー）は Trigger の失敗になり、デプロイが失敗してロールバックする。理由は migrate のロググループにある。
- **ロールバックでは古い migrate がもう一度走る。** CloudFormation のロールバックは Trigger を古いプロパティ（古い migrate 関数のバージョン）で更新し直すので、Trigger が古い migrate を起動し、古い migrate が**新しいスキーマに対して** `up` を実行する。古いコミットを再デプロイしたときも同じ。DB のバージョンが古い migrate の知っている最新より新しく clean なら、migrate は何もせず WARN（`the database is at a version newer than the newest embedded migration; leaving the schema as it is`）を出して成功するので、ロールバックは完了する（以前はここで失敗し、スタックが `UPDATE_ROLLBACK_FAILED` になった）。
- **つまりロールバックはスキーマを戻さない。** 適用済みのマイグレーションはそのまま残り、古いコードが新しいスキーマで動く。だからマイグレーションは expand-only にする：列・テーブル・インデックスを**足す**変更だけを、それを使うコードと一緒に出す。消すのは、使うコードを消したデプロイが終わった後の、別のデプロイで行う。
- 失敗したマイグレーションが dirty で残っても、次のデプロイ（か `migrate up`）が自動で復旧する。非同期インデックスの作成を待ち切れなかったときも同じ（[docs/agents/pgmigrate.md](../docs/agents/pgmigrate.md)）。
- migrate のタイムアウトは 14 分（Lambda の上限 15 分ではない）。Trigger の provider 関数自体が 15 分で止まるので、タイムアウトを関数のエラーとして返させるため。

### DB のロール

- api・worker・cron・migrate はすべて `admin`（`dsql:DbConnectAdmin`）で接続する。`stack.go` の `appDBUser` が api・worker・cron の `DB_USER` と IAM アクションを 1 か所で決める。
- 未対応（`TODO(dsql-app-role)`）：api・worker・cron を `dsql:DbConnect` の専用ロールに切り替える（ロールの作成と `AWS IAM GRANT` が先に要る）。専用ロールでの接続は AWS 上で未検証。

## 出力（smoke test と `make test-contract` 用）

`ApiUrl`、`DsqlEndpoint`・`DsqlClusterArn`（dsql）、`PostgresBackend`、`TablePrefix`、`<Table>TableName`、`JobQueueUrlPrefix`、`Job<Name>QueueUrl`・`Job<Name>DLQUrl`、`CronDLQUrl`、`{Api,Worker,Cron,Migrate}FunctionName`、`Stage`、`ResourcePrefix`。

デプロイ先のストアに契約テストを向ける例（全行を消すので検証用スタックでだけ）。2026-12-03 の検証では DynamoDB の契約テストは実テーブルで通った。pg の契約テストを DSQL に直接向けるのは未実施（ポート 5432 への外向き通信が許されたネットワークが要る）：

```sh
DB_DIALECT=dsql DSQL_ENDPOINT=<DsqlEndpoint> PG_TEST_ALLOW_DSQL=true \
DYNAMO_ENDPOINT=aws TABLE_PREFIX=<TablePrefix> make test-contract
```

## Node のバージョン

CDK がサポートを明言しているのは Node 24 / 22。ルートの `.nvmrc` は `24`。
Node 26 でも synth・テストは警告なしで通る（jsii-runtime-go v1.143.0 は Node 26 をテスト済みとして扱う）。
