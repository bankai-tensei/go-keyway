# DynamoDB 宣言ファイル（`db/dynamo/<resource>.yaml`）

dynamo のリソースのフィールド・索引・repository を書くときに読む。dynamo のリソースは、宣言ファイル 1 つから型付きアクセスコードと CDK のテーブル定義を生成する。**テーブルを手で書かない**（`infra/stack.go` にも `CreateTableInput` にも。`infra/` は golangci-lint の対象外なので機械は検査しない）。

## 書式

`db/dynamo/bookmarks.yaml`（サンプル `bookmarks` のもの。`gen resource --store=dynamo` はこの形で出力する）:

```yaml
# DynamoDB table for domain.Bookmark (one resource = one file = one table).
# Format: docs/agents/dynamo.md. After editing: make generate.
table: bookmarks
attributes:
  id: uuid
  url: string
  title: string
  archived: bool
  read_at: time?
  created_at: time
  updated_at: time
key:
  pk: id
indexes:
  # List: every item newest first (fixed partition, sorted by id = UUIDv7).
  # To list per owner instead, replace {const: all} with an attribute, e.g. owner_id.
  list:
    pk: {const: all}
    sk: id
```

| キー | 必須 | 意味 |
|---|---|---|
| `table` | ○ | 論理テーブル名。**ファイル名（拡張子なし）と同じ**にする。snake_case。`dynamo` は予約 |
| `attributes` | ○ | `名前: 型` の並び。**順序に意味がある**：生成される item 構造体のフィールド順になり、`domain` の構造体と同じ順でないと repository の型変換がコンパイルエラーになる |
| `key.pk` / `key.sk` | pk は ○ | テーブルのパーティションキー（とソートキー）。宣言済み・nullable でない・`bool` 以外の属性 |
| `indexes.<名前>.pk` | ○ | GSI のパーティションキー。属性名、または定数 `{const: <値>}`（値は `[A-Za-z0-9_.:#-]`、1〜64 文字） |
| `indexes.<名前>.sk` | | GSI のソートキー（属性名）。GSI のキー属性は nullable でもよい（その属性が無い項目は索引に載らない＝スパース） |

型（`gen resource --fields` と同じ綴り。末尾 `?` で nullable）:

| 型 | DynamoDB | Go | 保存形式 |
|---|---|---|---|
| `string`、`text` | S | `string` | そのまま |
| `int` | N | `int64` | 10 進 |
| `bool` | BOOL | `bool` | キーにはできない |
| `time` | S | `time.Time` | `2006-01-02T15:04:05.000000Z`（UTC・マイクロ秒・固定幅。文字列順＝時刻順） |
| `uuid` | S | `uuid.UUID` | 正規の小文字表記（文字列順＝16 バイトの順） |
| `T?` | — | `*T` | nil なら属性ごと書かない |

- 名前（テーブル・属性・索引）は [命名規約](gen.md#命名規約) と同じ `^[a-z]+[0-9]*(_[a-z]+[0-9]*)*$`。Go 名は `url`→`URL`、`read_at`→`ReadAt`、`owner_id`→`OwnerID`（`tools/gen/internal/names`）。
- `gsi_` で始まる属性名は予約。定数パーティションキーは属性 `gsi_<索引名>_pk` に保存される。
- 検査は厳格：未知のキー、未知の型、宣言していない属性をキーに使う、名前の重複、Go 名の衝突は、`db/dynamo/x.yaml:12: key.pk: ...` のようにファイル・行・キーを示すエラーになり、**何も書き込まれない**。
- YAML のフロー記法（`{id: uuid?}`）では `?` が YAML の記号として解釈される。nullable はブロック記法で書く。
- **所有者ごとの一覧などの索引は `indexes` に足す**（例 `by_user: {pk: user_email, sk: id}` → `make generate` で `QueryByUser` と `<Table>ByUserQuery{UserEmail, After, Limit}`）。生成された `list` は消さない・キーを変えない（repository の `List` と `contracttest.RunCRUD` が使う）。足した索引を引く repository のメソッドは拡張ファイルに書く（[extending.md](extending.md#所有者ごとの一覧ある利用者のお気に入り)）。
- 宣言を変えたらローカルのテーブルは `docker compose down -v` で作り直す（下の「ローカルか AWS か」）。
- 定数パーティションキーの索引（上の `list`）は 1 パーティションに全項目が集まる。書き込みが 1 パーティションの上限（約 1,000 WCU/秒）を超える規模になったら、`pk` を属性（所有者 ID など）に変える。キー構成を変えると CloudFormation は GSI を作り直す。
- キー構成を変えるのはマイグレーションと同じく expand-only の扱い（[postgres.md](postgres.md#マイグレーション)）。

## 生成されるもの

`make generate` が `go run ./tools/gen dynamo` を走らせる。

`db/dynamo/*.yaml` を**すべて**読み、毎回丸ごと書き直す（差し込みではない。時刻などを含まず決定的）。YAML を消すと対応する生成物も消える。

| 生成物 | 中身 |
|---|---|
| `internal/gen/dynamo/<table>.gen.go` | `<Table>Item`（型付き item）、`<Table>Key`、`<Table>Table`（`Get`＝強整合読み、`Create`＝`attribute_not_exists`、`Replace`＝`attribute_exists` の全置換、`Delete`＝`attribute_exists`）、トランザクション用の `CreateWrite`/`ReplaceWrite`/`DeleteWrite` と `Transact`、索引ごとの `Query<Index>`、`<Table>CreateTableInput` |
| `internal/gen/dynamo/dynamo.gen.go` | 全テーブルの一覧、`CreateTableInputs`、`EnsureTables` |
| `infra/tables_gen.go` | CDK `TableV2`（オンデマンド、GSI は projection ALL、物理名 `k.name("<table>")`＝`go-keyway-<stage>-<table>`、削除ポリシーと PITR はスタックの `Ephemeral` で決まる）。`keywayStack.tables` から Lambda に権限を付ける |

- 共通ランタイムは手書きの `internal/platform/ddb`（属性の符号化、条件付き書き込みと番兵エラー `ddb.ErrItemExists` / `ddb.ErrItemNotFound`、`Limit` 件ちょうど返すまで `LastEvaluatedKey` を辿る `IndexQuery`、`Transact`、`EnsureTables`）。リソースごとの違いは生成コードにだけ現れる。コーデック（`ddb.Encoder`）は自分で読み戻せない時刻は書かずにエラーにする。
- 条件失敗は番兵エラーで返り、repository（`internal/repository/dynamo/dynamo.go` の `mapErr`）が `domain.ErrConflict` / `domain.ErrNotFound` に変換する。

## repository

`internal/repository/dynamo`。

- `<resource>.go` はリソース固有の薄い包装だけ：`New<Resource>Repository(db ddb.DB)`、5 メソッド、item ⇄ domain は構造体の型変換（`domain.Bookmark(it)`）。共通処理（エラー変換、一覧のページング）は `dynamo.go` に置く。
- 一覧は `list` 索引（定数パーティション、ソートキー `id`）を降順に読む。`Limit+1` 件を取り（1 回の Query が短く返っても `IndexQuery` が続きを読む）、`domain.NewPage` に渡す。カーソルは `id < カーソル` のキー位置なので、カーソルの項目が消えても続きから読める。GSI は結果整合なので、作成直後の項目が一覧に出ないことがある（`Get` は強整合）。
- トランザクションは**同じテーブル内**の `TransactWriteItems` だけ：`t.Transact(ctx, t.CreateWrite(a), t.DeleteWrite(id))`。型が `<Table>Write` なので別テーブルの書き込みは混ぜられない（コンパイルエラー）。1 回 100 件まで。失敗した条件は `*ddb.TxConditionError`（何番目か）で返り、`errors.Is` で番兵エラーと照合できる。service には `service.NoTx{}` が渡り、リソースをまたぐ原子性は無い。
- 契約テスト：`<resource>_contract_test.go`（build tag `contract`）が `contracttest.RunCRUD` を呼ぶ。テーブルは DynamoDB Local に `<TABLE_PREFIX>-contracttest_<project>-<table>`（`<project>` は [pg の契約テストの DB 名](postgres.md#契約テストの-db) と同じ）として自動作成され、`make dev` のデータにも他のチェックアウトのテーブルにも触れない（`config.LoadDynamoTest`）。

## ローカルか AWS か

`internal/platform/config/dynamo.go`。

接続先は認証情報から推測せず、次の規則だけで決まる。

1. Lambda 内（`AWS_LAMBDA_RUNTIME_API` あり）：常に AWS。`DYNAMO_ENDPOINT` に URL があれば起動時エラー。`TABLE_PREFIX` 必須。
2. Lambda 外：既定は DynamoDB Local（`http://localhost:${DYNAMO_PORT:-8000}`、または `DYNAMO_ENDPOINT` の URL）。**固定のダミー認証情報で署名する**ので、手元の AWS 認証情報が使われることはない。`*.amazonaws.com` の URL はエラー。
3. 手元から AWS に向けるときだけ `DYNAMO_ENDPOINT=aws` と `TABLE_PREFIX=go-keyway-<stage>` を明示する（契約テストをデプロイ先に向けると、そのテーブルの全項目を消す）。

- `EnsureTables` はローカル（`ddb.DB.Local`）でしか動かない。AWS のテーブルは `infra/` だけが作る。宣言を変えて既存のローカルテーブルとキー構成が食い違うとエラーになるので、`docker compose down -v` で作り直す。
- クライアントは `awsclient.LoadConfig` → `awsclient.NewDynamo(awsCfg, cfg.Dynamo)` で 1 プロセス 1 回作り、`ddb.DB` を引数で渡す。
- AWS SDK の設定を読むのは `awsclient.LoadConfig` だけ（`pgpool` の DSQL トークン署名もこれを使う。他所での `config.LoadDefaultConfig` は forbidigo が禁止）。
