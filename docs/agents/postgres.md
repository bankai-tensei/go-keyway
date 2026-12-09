# Postgres（Aurora DSQL のルール・マイグレーション・クエリ）

pg のリソースのマイグレーション・クエリ・repository を書くときに読む。トランザクションは [transactions.md](transactions.md)、migrate ドライバの内部（dirty の復旧・ロック・履歴・非同期インデックス）と AWS で確かめたことは [pgmigrate.md](pgmigrate.md)。

## Aurora DSQL のルール

ローカルと Neon は素の Postgres だが、本番の Aurora DSQL で動くように書く。詳細と出典は `docs/decisions/0001-verified-facts.md`。

- **マイグレーションは 1 ファイル 1 文。** DSQL は 1 トランザクションに DDL 1 文で、DDL と DML を混ぜられない（`make lint` の `tools/lint/migrationlint` が検査）。
- **DDL は冪等に書く**（`CREATE TABLE IF NOT EXISTS`、`DROP INDEX IF EXISTS` など）。途中で失敗しても再実行で復旧できるようにするため。
- **マイグレーションに DML（INSERT/UPDATE/DELETE）を書かない。** データ移行が必要なら別の仕組みで行う。
- 使える文と使えないものは下の「マイグレーション」の許可リスト。
- 主キーは UUIDv7 をアプリ側で生成する（`uuid.NewV7()`、`github.com/google/uuid`）。DSQL にサーバ側の UUIDv7 は無い。
- 同時実行は楽観的（競合時 SQLSTATE `40001`）。repository 層が再試行するので、再試行される処理は冪等に書く（[transactions.md](transactions.md#txrunnerrun)）。
- **ジョブの投入（`Enqueue`）はトランザクション（`TxRunner`）から戻った後に行う。** 内側で呼ぶと再試行のたびに重複送信される（`txenqueue` が検査）。
- 1 トランザクション 3,000 行 / 10 MiB / 5 分が上限。大量削除はバッチに分ける（実行時のデータ量の問題なので機械は検査しない）。
- 外部キーは無い（`REFERENCES` は使わない）。`ON DELETE CASCADE` も使えない。

## マイグレーション

- 置き場所は `db/migrations/NNNNNN_<name>.up.sql` と `.down.sql`（golang-migrate 形式。`db/embed.go` がバイナリに埋め込む）。**バージョンは 000001 からの連番**で、欠番・重複は禁止。並行ブランチで番号がぶつかったら、rebase 後に自分の番号を次の空き番号へ振り直す。up と down は同じ名前で必ず対にする。
- **1 ファイル 1 文**。使える文は次だけ（許可リスト。これ以外は `make lint` が落ち、エラーメッセージに代わりの書き方が出る）。

  | やりたいこと | up に書く文 | down に書く文 |
  |---|---|---|
  | テーブル作成 | `CREATE TABLE IF NOT EXISTS t (...)` | `DROP TABLE IF EXISTS t` |
  | インデックス作成 | `CREATE [UNIQUE] INDEX IF NOT EXISTS t_col_idx ON t (col)` | `DROP INDEX IF EXISTS t_col_idx` |
  | カラム追加 | `ALTER TABLE t ADD COLUMN IF NOT EXISTS c type`（`NOT NULL`・`DEFAULT` は付けない） | `ALTER TABLE t DROP COLUMN IF EXISTS c` |
  | カラム削除 | `ALTER TABLE t DROP COLUMN IF EXISTS c` | `ALTER TABLE t ADD COLUMN IF NOT EXISTS c type` |
  | テーブル削除 | `DROP TABLE IF EXISTS t` | （戻せない。空の down にするか、作り直す `CREATE TABLE IF NOT EXISTS`） |
  | インデックス削除 | `DROP INDEX IF EXISTS t_col_idx` | `CREATE [UNIQUE] INDEX IF NOT EXISTS t_col_idx ON t (col)` |

- `IF NOT EXISTS` / `IF EXISTS` は必須。
- インデックスは通常の構文で書く。`ASYNC` はドライバが DSQL のときだけ自動で付ける（自分で書かない）。
- 不可：`CONCURRENTLY`・`ASYNC`・一時テーブル・配列型・`serial` 系・DML・`TRUNCATE`・トリガー・関数・拡張・`CREATE TYPE`・`ALTER COLUMN`（`ALTER COLUMN TYPE` を含む）・`ADD CONSTRAINT`・`ADD COLUMN` への制約（`PRIMARY KEY`・`UNIQUE`・`REFERENCES`・`CHECK`・`GENERATED`。一意にしたいなら別のマイグレーションで `CREATE UNIQUE INDEX`）・`USING gin` など btree 以外のインデックス・`PARTITION BY`・`BEGIN`/`COMMIT`・advisory lock。
- 型の対応（ジェネレータもこれを使う）：`string`→`varchar(255)`、`text`→`text`、`int`→`bigint`、`bool`→`boolean`、`time`→`timestamptz`、`uuid`→`uuid`。nullable なら `NOT NULL` を付けない。主キーは `id uuid PRIMARY KEY`（値はアプリが `uuid.NewV7()` で作る）。
- **expand-only（足すだけ）**：`DROP COLUMN`・`DROP TABLE` は lint を通るが、そのカラム・テーブルを使うコードを消したデプロイの**次の**デプロイで行う。ロールバックや古いコミットの再デプロイで古いコードが新しいスキーマで動くため（[runtime.md](runtime.md#ロールバックと古いコミットの再デプロイ)）。順序は機械が検査しない。
- **適用済みのマイグレーションの文を書き換えない。** 書き換えは既存の DB に届かず、次の `up` が履歴の違いで止まる（[pgmigrate.md](pgmigrate.md#マイグレーションの履歴)）。変えたいことは新しいマイグレーションで足す。
- 適用：`make migrate`（ローカル）／`go run ./cmd/migrate up | version | force <n> | unlock`。ローカル・Neon・DSQL のすべてで自作ドライバ `internal/platform/pgmigrate` を通る（golang-migrate 標準のドライバは DSQL で動かない）。
  - 途中で失敗して `version N (dirty)` が残っても、ファイルを直して `up` し直すだけでよい（自動復旧する）。`force` は手で直したときだけ、`unlock` は保持者が死んでいて待てないときだけ使う（[pgmigrate.md](pgmigrate.md)）。

### カラムを足す

1. `ALTER TABLE … ADD COLUMN IF NOT EXISTS` の新しいマイグレーションを足す。
2. `db/queries/<resources>.sql` の**すべての** `SELECT` の列の並びで、**テーブルの列順（足した列は最後）**に置く（下の「クエリを足す」の 1）。
3. `INSERT` の列・値と `UPDATE` の `SET` にも足す。`INSERT` の書き忘れは `allfields` でなく契約テスト（保存した値が `Get` で戻らない）が捕まえる。

## 契約テストの DB

`make test-contract` は埋め込んだマイグレーションを同じドライバで適用してから契約テストを走らせる。**接続先は `make dev` の DB ではない**（`config.LoadPostgresTest`）。

- `DB_DIALECT=postgres`：同じサーバの `<dbname>_contracttest_<project>` を無ければ作って使い、元の DB には `CREATE DATABASE` のための接続しかしない。
  - `<dbname>` は `DATABASE_MIGRATE_URL` の DB 名、`<project>` は `COMPOSE_PROJECT_NAME`（無ければ compose と同じくチェックアウトのディレクトリ名）で、`[a-z0-9_]` 以外は `_`。例 `app_contracttest_go_keyway`。
  - プロジェクト名を入れるので、2 つのチェックアウトが同じサーバに繋いでも契約テストの DB は共有されない。
  - 接続先と設定の出どころ（`.env` のパス）は失敗のメッセージに出る。
  - pgmigrate のテストはさらにテストごとの使い捨て DB（`pgmigrate_test_<乱数>`）で走る。
- `DB_DIALECT=dsql`：`CREATE DATABASE` が無い（DB は `postgres` の 1 つだけ）ので、設定したクラスタでそのまま走り全テーブルの全行を消す。そのため `PG_TEST_ALLOW_DSQL=true` が無いとエラーで止まる。

## クエリを足す

1. `db/queries/<resource>.sql` に `-- name: <Verb><Resource> :one|:many|:exec|:execrows` で足す（1 リソース 1 ファイル。手書きの拡張は `db/queries/<r>_<話題>.sql`）。列は `SELECT *` でなく明示的に並べる。更新・削除で「無ければ NotFound」にしたいものは `:execrows`。
   - **テーブルの全列を返すクエリは、列をテーブルの列順に並べる（後のマイグレーションで足した列は最後）。** sqlc はその場合だけモデル型（`pggen.Book`）を返し、順序が違うと同じフィールドの `GetBookRow` を作るので、`bookFromRow(row pggen.Book)` が `cannot use … GetBookRow as … Book value` でコンパイルできなくなる。`make generate` の `sqlcorder` がこれを検出し、`db/queries/books.sql: query GetBook selects every column of the table of model pggen.Book, but not in the table's column order …` と正しい `SELECT` の並びを表示して失敗する。sqlc か `sqlcorder` が失敗すると `make generate` は `internal/gen/pg` を実行前の状態に戻す（壊れた `<Query>Row` 型を残さない）ので、クエリを直してやり直す。
   - **同じテーブルを引くサブクエリには別名を付け、内側の列を別名で修飾する。** 別名が無いと sqlc が外側と内側の列を区別できず、Postgres なら通る SQL でも `make generate` が `db/queries/<file>.sql:37:11: column reference "created_at" is ambiguous` で落ちる。バッチ削除（[jobs-cron.md](jobs-cron.md#大量削除更新の型)）の形：
     ```sql
     -- name: DeleteNotesCreatedBefore :execrows
     DELETE FROM notes
     WHERE id IN (
         SELECT expired.id FROM notes AS expired
         WHERE expired.created_at < @cutoff
         ORDER BY expired.created_at, expired.id
         LIMIT @batch_size
     );
     ```
2. `make generate` → `internal/gen/pg` が更新される（手で編集しない）。
3. `internal/repository/pg/<resource>.go`（拡張は `<r>_<話題>.go`）にメソッドを足す。中身は `r.db.do(ctx, "<resources>.<op>", func(q Querier) error { ... pggen.New(q).<Query>(ctx, ...) ... })` の形にし、行 → ドメイン型の変換は既存の `<resource>FromRow` を使う。
4. service の repository interface にメソッドを足し、`internal/repository/pg/` の `_contract_test.go`（build tag `contract`、`testDB` と `resetTable` を使う）にテストを足す。
   - **足し忘れると `make lint` が落ちる**：`go run ./tools/gen check`（`tools/gen/internal/repocheck`）が、`internal/repository/{pg,dynamo}` のテスト以外のファイルで宣言した公開型の公開メソッドのうち、同じパッケージのどの `_contract_test.go` からも呼ばれないもの（その名前のセレクタ `x.CountOverlapping` が無いもの）を `internal/repository/pg/booking.go:42: BookingRepository.CountOverlapping is not called by any _contract_test.go in internal/repository/pg …` の形で報告する。
   - 生成された CRUD の 5 メソッドは、契約テストが `contracttest.<R>Harness` を参照していれば呼ばれたことになる（`RunCRUD` が harness 経由で呼ぶ）。
   - 判定は名前だけなので、同じ名前の別の型のメソッドを呼んでいても通る。テストが何を確かめるか（並行の場合を含むか）は見ない。
   - `memory.Repo` は CRUD の 5 メソッドだけなので、service のテストで新しいメソッドが要るならテストダブルを `internal/service/servicetest/<r>_<話題>.go` に用意する（[extending.md](extending.md#service-の依存を増やす)。絞った一覧は `memory.Repo.ListWhere` で答える）。

- 一覧は keyset ページング：`WHERE id < @after ORDER BY id DESC LIMIT @page_size`（先頭ページは `WHERE` なし）。`Limit+1` 件取って `domain.NewPage` に渡す。`OFFSET` は使わない。
- `SELECT … FOR UPDATE` の排他に頼らない、`SELECT *`・`OFFSET` を使わない。sqlc のクエリに対する lint は無いので、機械は検査しない。
- pgx の実行モードは全方言で `QueryExecModeDescribeExec`（ステートメントキャッシュなし。DSQL のスキーマ変更・Neon の pooler 対策）。`internal/platform/pgpool` が設定するので変えない。
- SQL は `db/queries` の sqlc と `internal/repository/pg` にだけある（handler・service は接続を持てない）。gosec（G201／G202）は `database/sql` しか見ないので、pgx の SQL を守っているのはこの構造。
