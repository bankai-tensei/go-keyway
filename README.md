# go-keyway

[![ci](https://github.com/bankai-tensei/go-keyway/actions/workflows/ci.yml/badge.svg)](https://github.com/bankai-tensei/go-keyway/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

AWS Lambda（`provided.al2023` / arm64）上で動く Go の Web API／イベント処理アプリのテンプレートと、コード生成 CLI（`tools/gen`）。主な利用者はコーディングエージェントで、置き場所・命名・層の分け方を 1 通りに決め、規約違反はコンパイラ・linter・CI で検出する。

A Go template for AWS Lambda web APIs and event processing (API Gateway, SQS, EventBridge Scheduler, Aurora DSQL / Neon, DynamoDB, CDK), with a code generator. Designed so that coding agents have exactly one way to do things, and machine checks catch mistakes. Documentation is in Japanese.

規約と作業手順は [AGENTS.md](AGENTS.md)（入口。作業ごとの詳細は [docs/agents/](docs/agents/)）、設計判断の根拠は [docs/decisions/](docs/decisions/)、まだ直していない改善点は [docs/improvements.md](docs/improvements.md) を参照。

## 特徴

- **迷わせない**：リソース・ジョブ・cron は `gen` で生成し、置き場所・命名・層が 1 通りに決まる。手で足すコードの置き場所にも規則がある。
- **間違いを機械が指摘する**：層のルール（depguard）、独自の analyzer（トランザクション内でのジョブ投入、層の境界で落ちたフィールド、テストからしか使われない service など）、マイグレーションの lint、OpenAPI の規約検査、生成物の差分検査が `make ci` で走る。
- **同じ interface を 2 つのストアで**：Postgres（Aurora DSQL / Neon）と DynamoDB の repository が、同じ契約テスト（`contracttest.RunCRUD`）を通る。
- **DSQL に合わせた作り**：楽観的同時実行制御（`40001`）の再試行、1 ファイル 1 文で冪等なマイグレーション、非同期インデックス、IAM 認証。golang-migrate のドライバは DSQL でも動くよう自前で実装している。
- **ローカルで本番と同じ経路**：ジョブはローカルでも本物の SQS イベントを組み立てて worker と同じ入口を通る。並行性のルールは実 DB に対するテストで確かめる。

## このテンプレートから始める

1. GitHub の **Use this template** で自分のリポジトリを作り、clone する。
2. モジュールパスを自分のものに置き換えてコミットする。`go.mod`・`infra/go.mod`・`tools/tools.mod`、import、`.golangci.yml` の depguard の設定、ジェネレータのテンプレート、サンプルの検査値（`samples.sum`）などに出てくるので、`sed` でなく次のコマンドで変える（書き換えた後に gofmt・`make generate`・build・vet まで確かめ、失敗したら全部元に戻す）。

   ```sh
   go run ./tools/gen rename-module example.com/you/yourapp --dry-run   # 書き換えるファイルの一覧だけ表示
   go run ./tools/gen rename-module example.com/you/yourapp
   git add -A && git commit -m "Rename the module"
   ```

   新しいパスが `github.com/<owner>/<repo>` なら、README のバッジ・`SECURITY.md`・Issue テンプレートの URL もそのリポジトリに向け直す。それ以外のパスでは URL はこのテンプレートを指したまま残り、直すファイルと行が表示される。詳細は [docs/agents/template.md「モジュールパスを変える」](docs/agents/template.md#モジュールパスを変える)。

3. `cp .env.example .env` し、`make ci` が通ることを確かめる。
4. サンプルを消して（下の「サンプル」）、`gen resource` からアプリを作り始める。コーディングエージェントに任せるなら、まず [AGENTS.md](AGENTS.md) を読ませる（`CLAUDE.md` はそこを指している）。

## 構成

- HTTP: API Gateway HTTP API → 自前アダプタ（`internal/platform/lambdahttp`）→ 標準 `net/http`
- API 定義: `api/openapi.yaml`（OpenAPI 3.0.3）→ oapi-codegen（std-http + strict-server）
- DB: Postgres（Aurora DSQL / Neon、pgx/v5 + sqlc）と DynamoDB（aws-sdk-go-v2）をリソースごとに選択
- エラー: RFC 9457 `application/problem+json`、ログ: `log/slog` JSON（全行に `request_id`）
- IaC: AWS CDK（Go、`infra/`）

## 必要なもの

- Go 1.27.4（`go.mod` の `toolchain` で固定）
- Docker（compose）
- golangci-lint v2.15.0
- Node.js 24（`.nvmrc`、CDK CLI 用）
- `zip`

oapi-codegen と sqlc は `tools/tools.mod` で固定しており、インストール不要（`go tool -modfile=tools/tools.mod <name>`）。

## 使い方

```sh
cp .env.example .env   # worktree ごとに COMPOSE_PROJECT_NAME とポートを変える
make dev               # Postgres と DynamoDB Local を起動し、API を http://localhost:8080 で起動
curl -i localhost:8080/healthz
```

## ジェネレータ

新しいリソース・ジョブ・cron は白紙から書かず、`gen` で作る（詳細は [docs/agents/gen.md](docs/agents/gen.md)）。どれも書く前にすべてを検証し、既存ファイルは上書きせず（`--force` は無い）、`--dry-run` で予定だけを表示し、書いた後のビルドが失敗したら全部を元に戻す。

```sh
go run ./tools/gen resource widgets --fields "url:string,owner_id:uuid,count:int?" [--store=pg|dynamo]
go run ./tools/gen job sync_widget --service=widget
go run ./tools/gen cron purge_widgets --schedule "rate(1 hour)" --service=widget
```

ジョブ・cron のハンドラはスタブ（`ErrNotImplemented` を返す）で生成され、生成されたテストはそのエラーを期待する。ハンドラを実装するとそのテストが落ちるので、本物のテストに書き換える。

<!-- sample -->
`go run ./tools/gen/roundtrip` は手書きのサンプルとテンプレートの出力が一致すること（notes は記録した手書きの差分だけ）を確かめる。
<!-- /sample -->

## サンプル

アプリを作り始めるときは、最初に次の 1 コマンドでサンプルを消す（手で消さない）。

```sh
go run ./tools/gen remove-samples --dry-run   # 消すもの・書き換えるものの一覧だけ表示
go run ./tools/gen remove-samples
```

4 つのサンプル（リソース `notes`（pg）・`bookmarks`（dynamo）、ジョブ `index_note`、cron `cleanup`）のファイル、配線（`gen:insert` マーカーに差し込まれた行、`infra/stack.go` のキューとスケジュール）、OpenAPI のパスとスキーマ、マイグレーション、`NOTES_RETENTION`、サンプルにだけ使うツール（`tools/gen/roundtrip` など）と文書の該当部分を消し、`make generate` と build・vet が通ることを確かめる（失敗したら全部元に戻す）。消した後の最初の `gen resource` のマイグレーションは `000001` になる。サンプルが手で変更・一部削除されていたら何も消さずに理由を表示し、消し終わったツリーでは何もしない。詳細は [docs/agents/template.md「サンプルを消す」](docs/agents/template.md#サンプルを消す)。

<!-- sample -->
`gen` のテンプレートの原本として手書きしたもの。

| サンプル | 中身 |
|---|---|
| `notes`（pg）・`bookmarks`（dynamo） | CRUD リソース。`gen resource` の出力そのもの（notes は下の 2 つの分だけ手を加えてある。手で足したロジックは `note_index.go` のような `<単数形>_<話題>` のファイルにある） |
| ジョブ `index_note`（`gen job index_note --service=note` の雛形から） | note を書き込むたび（作成・更新・削除のコミット後）に投入され、現在の note から派生データ（`note_index` テーブルの単語数）を計算し直す。ローカルでは API プロセス内で同期実行され、ログに投入元の `request_id` が付く |
| cron `cleanup`（1 時間ごと。`gen cron` の雛形から） | `created_at` が `NOTES_RETENTION` より古い note を `note_index` の行ごと、1 トランザクション 500 件ずつ削除する（1 回 2 分まで、残りは次回）。**既定は `0`＝削除しない**。例：`NOTES_RETENTION=720h` で 30 日。`go run ./cmd/cron cleanup` で今すぐ 1 回実行 |

詳細は [docs/agents/jobs-cron.md](docs/agents/jobs-cron.md)。
<!-- /sample -->

## 主な make ターゲット

| ターゲット | 内容 |
|---|---|
| `make generate` | `api/openapi.yaml` の整形、oapi-codegen、sqlc、DynamoDB コード生成 |
| `make fmt` / `make tidy` | gofmt・goimports と OpenAPI の正規化 / 3 つのモジュール（`go.mod`・`infra/go.mod`・`tools/tools.mod`）の `go mod tidy` |
| `make lint` | tidy の差分検査、golangci-lint（depguard による層ルール、forbidigo、gosec の SQL 連結）、ジェネレータのマーカー検査と API の規約（tag・operationId・handler の置き場所・スキーマ名）の検査（`gen check`）、migrationlint、カスタム analyzer（`keywaylint`）、抑止コメントの検査（`nolintguard`）、`infra/` の vet |
| `make lint-selftest` | depguard・forbidigo のルールと `nolintguard` が実際に違反を検出することの確認 |
| `make test` / `make test-contract` | ユニットテスト（`infra/node_modules` があれば infra のスタックのテストも。無ければ飛ばして `make test-infra` を案内する） / compose の DB に対する契約テスト |
| `make test-infra` | infra のスタックのテスト（`infra/node_modules` が無ければ先に `npm ci`）。`make ci` も必ず走らせる |
| `make build` | `cmd/*` を arm64 の `bootstrap` にビルドし `dist/<name>.zip` に固める |
| `make synth` / `make deploy` | `cdk synth` / `cdk deploy` |
| `make test-gen` | 使い捨てのコピーにリソース・ジョブ・cron を生成し、lint・テスト・契約テストまで通ることの確認 |
| `make test-remove-samples` | 使い捨てのコピーで `gen remove-samples` を実行し、リソースが 1 つも無い状態と、最初の pg・dynamo リソース＋ジョブ＋cron を生成した状態で `make ci` まで通ることの確認（サンプルを消したツリーでは何もしない） |
| `make test-rename-module` | 使い捨てのコピーで `gen rename-module example.com/acme/myapp` を実行し、古いパスが URL 以外に残らないこと、`make generate`（差分なし）・`make lint`・`make lint-selftest`・`make test` が通ること、続けて `gen remove-samples` と 2 回目の `gen rename-module` が通ることの確認（テンプレートそのものでだけ走る） |
| `make ci` | CI と同じ手順をすべて実行 |
| `make help` | 全ターゲットの一覧 |

## 未検証事項

**AWS 上で確かめたこと（2026-12-03、ap-northeast-1 の Aurora DSQL へ実デプロイ）**：`admin` としての IAM 認証、マイグレーション（`CREATE INDEX ASYNC` と `CALL sys.wait_for_job` を含む）、デプロイ時の Trigger による migrate の起動と、変更の無い再デプロイで再実行されないこと、`INSERT … ON CONFLICT DO UPDATE`、`DELETE … WHERE id IN (SELECT … LIMIT)`、`40001` の再試行とそのログ、DynamoDB の契約テスト（実テーブル）、ロック確認つきのマイグレーション、既存の非同期インデックスの状態確認（`pg_index.indisvalid`）、cron の失敗が再試行のあと DLQ に届くこと、ジョブのイベントソースの同時実行の上限。

**まだ確かめていないこと**（コード中では `UNVERIFIED`）：

- pg の契約テストを DSQL に直接向けること（ポート 5432 への外向き通信が許されたネットワークが要る）。
- Neon 全般。特に `-pooler`（PgBouncer）経由での pgx `QueryExecModeDescribeExec` の動作。
- api・worker・cron を `dsql:DbConnect` の専用ロールで接続すること（今は全部 `admin`、`TODO(dsql-app-role)`）。
- マイグレーションが実際にロックを失ったときの停止、DB の方が新しいときの WARN、作成中の非同期インデックスの状態の読み取り（どれも DSQL 上でその状況を作っていない）。

詳細は [docs/agents/pgmigrate.md「AWS 上で確かめたこと・まだ確かめていないこと」](docs/agents/pgmigrate.md#aws-上で確かめたことまだ確かめていないこと)と [docs/decisions/0001-verified-facts.md](docs/decisions/0001-verified-facts.md)。

## 貢献・セキュリティ・ライセンス

- 貢献の手順は [CONTRIBUTING.md](CONTRIBUTING.md)。
- 脆弱性は [SECURITY.md](SECURITY.md) の手順で非公開で報告してください。**このテンプレートの API には認証が入っていません**（同ファイル「テンプレートとしての前提」）。
- ライセンスは [MIT](LICENSE)。
