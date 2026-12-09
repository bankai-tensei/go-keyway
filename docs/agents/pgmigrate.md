# migrate ドライバの内部（pgmigrate）

`cmd/migrate` が失敗した・止まった、`internal/platform/pgmigrate` を触る、デプロイ時のマイグレーションの振る舞いを知りたいときに読む。マイグレーションの書き方は [postgres.md](postgres.md#マイグレーション)。

## コマンド

`go run ./cmd/migrate up | version | force <n> | unlock`（ローカルは `make migrate`。`.env` が無くても `PG_PORT` の既定値で動く）。Lambda では `{"args":["version"]}` のイベントの引数で動き、空のイベントは `up`（[runtime.md](runtime.md#エントリポイント)）。

## dirty の自動復旧

途中で失敗すると `version N (dirty)` が残るが、全ファイルが冪等な 1 文なので、次の `up` が「N-1 に戻して N を再実行」する（ログに `recovering a dirty migration` が出る）。ファイルを直して `up` し直すだけでよく、`force` は手で直したときだけ使う。バージョンは `schema_migrations`（`DELETE`+`INSERT` で更新）。

## ロック

- ロックは `schema_migrations_lock` の 1 行（所有者・取得時刻・ハートビート）。保持中は `MIGRATE_LOCK_STALE_AFTER / 4` ごとにハートビートを更新し、それより古いロックは次の実行者が引き継ぐ。`MIGRATE_LOCK_WAIT` 待っても取れなければ保持者名つきのエラーで終わる。保持者が死んでいて待てないときだけ `unlock`。
- **ロックを失った実行者は次の文の前に止まる。** ハートビートが自分の行を見つけられない（引き継がれた、`unlock` で消された）か、`MIGRATE_LOCK_STALE_AFTER` の間ハートビートが 1 度も成功しないと、作業用の context を取り消す。
  - 各マイグレーションの実行前とバージョンの書き込み（同じトランザクションでロック行を更新し、自分の行でなければ書かない）でも所有を確かめる。
  - エラーは `pgmigrate.ErrLockLost` で、`this runner lost the migration lock (…)` と `Another runner may be migrating: let it finish, then run migrate up again` を含む。

## マイグレーションの履歴

同じトランザクションで、適用した各バージョンの名前（`000001_create_notes`）と文のハッシュ（コメント・空白・キーワードの大小文字を除いて正規化した SQL の sha256）を `schema_migrations_history` に記録する（`internal/platform/pgmigrate/history.go`）。

- `up` は何かを流す前に（ロックの中で）、記録と埋め込んだファイルを比べ、違えば `pgmigrate.ErrHistoryMismatch`（`the database's migration history does not match db/migrations: version 1 was applied as 000001_create_things … but db/migrations has 000001_create_reservations … Nothing was run`）で止まる。
  - 理由：バージョン番号だけでは別のアプリ（別のチェックアウト）の DB を見分けられず、golang-migrate がこちらの 000001〜000003 を飛ばして 000004 を別のスキーマに流し、dirty にしていたため。
- 原因は 2 つ：
  - 別のアプリ・チェックアウトの DB に繋いでいる。`.env`・`COMPOSE_PROJECT_NAME`・ポートを確かめる（[AGENTS.md](../../AGENTS.md#ローカルで安全に動かす)）。
  - **適用済みのマイグレーションの文を書き換えた**（`was applied with a different statement … edited after it was applied`）。書き換えは既存の DB には届かないので、新しいマイグレーションで足す。コメントや改行だけの変更は違いにならない。わざと書き換えてスキーマが一致していると確かめたなら `migrate force <今のバージョン>` で、そこまでのファイルを適用済みとして記録し直す。
- `force <n>` は n までの埋め込んだファイルを記録し、n より上の記録を消す。dirty からの自動復旧は記録を書き換えない（失敗したバージョンは成功したときに記録される）。
- 履歴を持たない既存の DB（この仕組みより前に migrate したもの）は動き続ける：最初の `up` が、適用済みのバージョンの記録を今のファイルから作る（WARN `recorded the identity of the migrations applied before pgmigrate kept a history`）。
  - その前に、それらのファイルが作る（後で消さない）テーブル・インデックスが実在するかを `to_regclass` で確かめ、無ければ別のアプリの DB として `ErrHistoryMismatch`（何も記録も実行もしない）。
  - この確認の SQL が失敗したとき（DSQL で未検証）は WARN を出して記録する。
  - ファイルの欠番のバージョンは記録が無いまま「不明だが受け入れる」。
- 埋め込んだ最新より新しいバージョン（下の「DB の方が新しいとき」）の記録は比べない。
- 記録用のテーブルは他の管理テーブルと同じく `CREATE TABLE IF NOT EXISTS` を単独のトランザクションで作り（同時作成の `23505`/`42P07`/`42710` を吸収）、記録は DML だけでバージョンの書き込みと同じトランザクション（`40001` で丸ごと再試行、ロックの所有を確認）なので、DSQL のルールに従う。
- `.env` の無いチェックアウト（CI）で万一他のアプリの DB に当たっても、この比較で何も流さずに止まる。

## DB の方が新しいとき

clean なバージョンが埋め込んだ最新のマイグレーションより大きいとき（CloudFormation のロールバックや古いコミットの再デプロイで、古い migrate が動いたとき）は、何もせず WARN（`the database is at a version newer than the newest embedded migration; leaving the schema as it is`）を出して成功で終わる。dirty で新しいときは従来どおりエラー。

## 非同期インデックス（DSQL）

- 新しく作ったインデックスはジョブを待つ（上限 30 分、Lambda の締め切りの 30 秒前まで）。待ち切れなければ「まだ作成中。後で `migrate up` をもう一度」というエラーで dirty のまま終わる（次の `up` が再開する）。
- ジョブが失敗したらインデックスを消してエラー。
- dirty からの再実行で `CREATE INDEX ASYNC IF NOT EXISTS` がジョブ ID を返さない（インデックスが既にある）ときは、`pg_index.indisvalid` で実際の状態を読み、有効になるまで待つ。無効のまま・読めない・消えている場合は、運用者が何をすべきか（`DROP INDEX …` して `up`）を書いたエラーにする。この状態確認の SQL は DSQL で未検証。

## AWS 上で確かめたこと・まだ確かめていないこと

**確かめたこと（2026-12-03、ap-northeast-1 の Aurora DSQL へ実デプロイ）**：`admin` としての DSQL の IAM 認証、3 つのマイグレーション（`CREATE INDEX` → `ASYNC` の書き換えと `CALL sys.wait_for_job` を含む）、デプロイ時の Trigger による migrate の起動、変更の無い再デプロイで migrate が再実行されないこと、DSQL 上の `INSERT … ON CONFLICT DO UPDATE` と `DELETE … WHERE id IN (SELECT … ORDER BY … LIMIT)`、DSQL 上の `40001` 再試行（1 つの note への同時 PUT 20 件がすべて 200、クラスタの `OccConflicts` は 50）とそのログ、ロック確認つきのマイグレーション、既存の非同期インデックスの状態確認（`pg_index.indisvalid`）、cron の失敗が再試行のあと DLQ に届くこと、ジョブのイベントソースの同時実行の上限（[jobs-cron.md](jobs-cron.md#worker-の同時実行と締め切り)）。

**まだ確かめていないこと**：pg の契約テストを DSQL に対して直接走らせること（ポート 5432 への外向き通信が許されたネットワークが要る）、Neon（ローカルの Postgres で近似）、`dsql:DbConnect` の専用ロール（api・worker・cron は今も `admin` で接続）、マイグレーションが実際にロックを失ったときの停止と、DB の方が新しいときの WARN（DSQL 上でその状況を作っていない。ローカルの Postgres の契約テストで確かめている）。コード中の該当箇所には `UNVERIFIED` と書いてある。一覧は `docs/decisions/0001-verified-facts.md`。
