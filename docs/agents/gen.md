# ジェネレータ（gen resource・gen job・gen cron）

リソース・ジョブ・cron を足すときに読む。白紙からファイルを作らず、まずこれらのコマンドを使う。テストの入力（`servicetest`）は [testing.md](testing.md#テストの入力)、ジョブ・cron の中身の書き方は [jobs-cron.md](jobs-cron.md)、生成した後の手書きの拡張は [extending.md](extending.md)。

## 名前の単複

- `gen resource <name>` は**複数形**（`notes`、`user_profiles`）。
- `gen job`・`gen cron` の `--service` は**単数形**（`--service=note`）。
- ジョブ・cron の `<name>` はどちらでもない動作の名前（`index_note`、`cleanup`）。
- 取り違えるとエラーになり、直し方（単数形・複数形の候補）を表示する。

## 共通の振る舞い

- **検証してから書く。** 問題を全部まとめて報告し、1 つでもあれば何も書かない。既存ファイルは上書きしない（`--force` は無い）。`--dry-run` は予定（作成・変更するファイル、各マーカーに差し込む行、job・cron は実行するコマンドも）を表示し、何も書かない。
- 書いた後にビルド・検査のコマンドを走らせ、失敗したら作ったファイルを消し、変更したファイルを元に戻してからエラーを返す。半端な生成物は残らない。
- 終了コード：0 成功、1 失敗（何も書いていない、またはすべて巻き戻した。例外は下の「生成前から壊れていたツリー」）、2 使い方の誤り。

### 生成前から壊れていたツリー

**順序：ジョブ（cron）を先に生成し、それを使う service のコードは後に書く**（`gen job` → ペイロードにフィールド → service の `Enqueue`）。逆の順でも動くように、3 つの生成器は書き込む前に、生成後と同じ検査（`go build ./...`・`go vet -tags contract ./internal/...`、job・cron は `go -C infra vet ./...` も）を手を付けていないツリーで走らせ、生成後の失敗を次のように扱う（`tools/gen/internal/plan` の `Apply`）。

| 生成前 | 生成後 | 扱い |
|---|---|---|
| 通る | 落ちる | 生成したものが壊した（名前の衝突か生成器のバグ）。全部巻き戻す |
| 落ちる | 通る | 足りなかったのが生成したものだった（service が先に `domain.<Name>Job{}` を使っていた）。成功し、`the tree did not build before generation; it builds now` と表示する |
| 落ちる | 落ちる（エラーが生成したファイルを指さない） | 残りは前からあったエラー（例：先に書いた `domain.<Name>Job{NoteID: id}` の、空で生成されたペイロードに無いフィールド）。**生成したファイルは残し**、終了コード 1 で `the tree was already broken before generation`、生成前後のエラー、作ったファイル、まだ走らせていない検査のコマンドを表示する。エラーを直して（ペイロードにフィールドを足す）から、そのコマンドを走らせる |
| 落ちる | 落ちる（エラーが生成したファイルを指す） | 先にツリーを直す（全部巻き戻す） |

## gen resource

CRUD リソース一式を作る。

```sh
go run ./tools/gen resource widgets --fields "url:string,owner_id:uuid,count:int?" --store=dynamo --dry-run
```

| 引数・フラグ | 意味 |
|---|---|
| `<name>` | 複数形の snake_case（下の「命名規約」）。フラグの前後どちらに置いてもよい |
| `--fields` | 必須。`名前:型` をカンマ区切り。型は下の「フィールド型の対応」。少なくとも 1 つはクライアントが書けるフィールドが要る。`id`・`created_at`・`updated_at` は全リソースに自動で付くので書かない（書くとエラー） |
| `--store` | `pg` か `dynamo`。省略時は `gen.yaml` の `default_store`。選び方は [AGENTS.md](../../AGENTS.md#pg-と-dynamo-の選び方) |
| `--singular` | 単数形。`notes` → `note` のように安全に導けないとき（`news`、`series` など）だけ必須。導出は sqlc と同じ規則（jinzhu/inflection）なので、pg のモデル名と食い違わない |
| `--dry-run` | 上の「共通の振る舞い」 |

### リソースの生成物

<!-- sample -->
サンプルの `notes`・`bookmarks` がこの出力そのもの（[template.md](template.md#往復検査) の往復検査が確かめる）。
<!-- /sample -->

| | pg | dynamo |
|---|---|---|
| 追記 | `api/openapi.yaml`（`paths` 末尾に `/<name>` と `/<name>/{id}`、`components.schemas` 末尾に `<R>`・`<R>Input`・`<R>List`。yaml.v3 の Node API で、既存の順序・コメントは保たれ、`gen fmt` の正規形のまま） | 同左 |
| 新規 | `db/migrations/NNNNNN_create_<name>.{up,down}.sql`（次の連番）、参照するフィールドごとに `NNNNNN_create_<name>_<field>_idx.{up,down}.sql`、`db/queries/<name>.sql` | `db/dynamo/<name>.yaml`（参照するフィールドごとに索引 `by_<field>`。CDK のテーブルは `make generate` 内の `gen dynamo` が作る） |
| 新規 | `internal/domain/<r>.go`、`internal/service/<r>.go`・`<r>_test.go`、`internal/service/servicetest/<r>.go`（[テストの入力](testing.md#テストの入力)）、`internal/handler/<r>.go`、`internal/app/<r>_test.go`、`internal/repository/contracttest/<r>.go`、`internal/repository/{pg,dynamo}/<r>.go`・`<r>_contract_test.go` | 同左 |
| 差し込み | `handler-fields`・`handler-deps`・`handler-init`（`server.go`）、`app-repositories`・`app-services`・`app-handler-deps`（`api.go`。pg は `pgDB`、dynamo は `dynamoDB` と `service.NoTx{}`。参照先があれば `New<R>Service` の最後に参照先の `<p>Repo`） | 同左 |

- 最後に `make generate`・`go build ./...`・`go vet -tags contract ./internal/...` を実行する。
- 生成直後のリソースは手を加えずに `make lint`・`make test`・`make test-contract` を通る（`make test-gen` が検査）。例外は `:readonly` のフィールドがあるときで、その初期値を決めるまで `make lint` が落ちる（下の「サーバーが設定するフィールド」）。
- 生成後にやること：CRUD の中の業務ルール（スキーマで書けない検証など）は `internal/service/<r>.go` に、追加のクエリ・メソッド・ジョブの投入など新しい機能は `internal/service/<r>_<話題>.go` などの拡張ファイルに書く（[extending.md](extending.md#リソースの手書きの拡張)）。テストの雛形は CRUD と HTTP の検証を一通り含む。業務ルールを足したら、テストの入力を `internal/service/servicetest/<r>.go` の 1 か所で直す。

### 書く前に確かめること

名前・フィールド・型、対象ファイルが無いこと、新しい名前が既存のリソースの拡張ファイル・ジョブ・cron のファイルを奪わないこと（[extending.md](extending.md#名前の衝突)）、マーカーがちょうど 1 つ、配線の行がまだ無いこと、OpenAPI のパス・スキーマ・operationId が未使用、マイグレーション名が未使用、生成する Go の宣言（`NoteInput` など）が同じパッケージの既存の宣言とぶつからないこと。ほかに次の名前を断る。

- 単数形が `job`・`cron` になる名前（`jobs`・`crons`）：`gen job`・`gen cron` のファイル名と重なるので予約。
- スキーマ名が `components.parameters`・`responses`・`requestBodies` のキー（`Cursor`・`ID`・`Limit`・`BadRequest` など）とぶつかる名前：oapi-codegen が同名の Go 型を作るため。だから `gen resource cursors` や `ids` は通らない。

失敗時は作ったファイルを消し、変更したファイルと `internal/gen`・`infra/tables_gen.go` を元に戻す。生成された Go は `go/format` と goimports（`.golangci.yml` と同じ local prefix のグループ分け）を通す。マーカーに差し込んだファイルは全体を整形し直す（揃え直された隣の行も差分に出る）。

## 命名規約

`gen resource` に渡す名前は**複数形の snake_case**（`notes`、`bookmarks`、`user_profiles`）。複数形は外部に見える名前と保存先に、単数形は Go の型とファイルに使う。手書きのコードもこれに合わせる。

| 対象 | 形 | notes の例 | bookmarks の例 |
|---|---|---|---|
| URL パス | 複数形 | `/notes`、`/notes/{id}` | `/bookmarks`、`/bookmarks/{id}` |
| テーブル名・`db/queries/<name>.sql`・`db/dynamo/<name>.yaml`・マイグレーション名 | 複数形 snake_case | `notes` | `bookmarks` |
| OpenAPI の tag | 複数形 | `notes` | `bookmarks` |
| operationId | 動詞＋単数形 PascalCase（一覧だけ複数形） | `listNotes`、`createNote`、`getNote`、`updateNote`、`deleteNote` | `listBookmarks`、`createBookmark`、… |
| OpenAPI スキーマ | 単数形 PascalCase | `Note`（応答）、`NoteInput`（作成・更新の本文）、`NoteList`（一覧） | `Bookmark`、`BookmarkInput`、`BookmarkList` |
| Go のファイル | 単数形 snake_case | `domain/note.go`、`service/note.go`、`handler/note.go`、`app/note_test.go` | `…/bookmark.go` |
| Go の型 | 単数形 PascalCase | `domain.Note`、`service.NoteRepository`、`service.NoteInput`、`service.NoteService`、`handler.NoteHandler` | `domain.Bookmark`、… |
| `internal/app` の変数・`handler.Deps` のフィールド | 単数形 | `noteRepo`、`noteService`、`Deps.NoteService` | `bookmarkRepo`、`bookmarkService`、`Deps.BookmarkService` |

- **頭字語は Go の慣習どおり大文字**（`id` → `ID`、`url` → `URL`、`request_id` → `RequestID`、`api_key` → `APIKey`）。oapi-codegen は `oapi-codegen.yaml` の `name-normalizer: ToCamelCaseWithInitialisms`、sqlc は `sqlc.yaml` の `initialisms` で同じ規則になる（例：`api.Bookmark.URL`、`api.GetNoteRequestObject.ID`、`pggen.Note.PublishedAt`）。
  - 頭字語の一覧は oapi-codegen の組み込みリスト（`ID`、`URL`、`UUID`、`HTTP`、`JSON`、`API`、`IP`、`DB`、`TS` など）。`sqlc.yaml` と `tools/gen/internal/names`（ジェネレータの唯一の命名関数）が同じ一覧を持ち、三者の一致は `tools/gen/internal/names/agreement_test.go` が実際に oapi-codegen と sqlc を走らせて検査する。
- 名前（リソース名・フィールド名）は `^[a-z]+[0-9]*(_[a-z]+[0-9]*)*$`：単語は英小文字の後に数字だけ（`utf8`、`v2` は可、`a1b` は不可。単語の途中の数字は oapi-codegen と sqlc で綴りが割れるため）。
- 必須の readOnly プロパティ（`id`、`created_at`、`updated_at`）は `compatibility.disable-required-readonly-as-pointer` でポインタにならない。
- 手で足すオペレーションの命名は [extending.md](extending.md#手で足すエンドポイント)。

## フィールド型の対応

`--fields "name:type"`。末尾 `?` で nullable、`name:type:readonly`（`name:type?:readonly` も可）でサーバーが設定するフィールド、`name:uuid:ref=<複数形>`（`name:uuid?:ref=<複数形>` も可）で既存の別リソースを指すフィールド。`status:string!` のような `!` や、`ref(rooms)`・`room_id:ref=rooms` は受け付けず、正しい書き方を案内する。

| fields の型 | OpenAPI | Go（domain・service・api） |
|---|---|---|
| `string` | `type: string, minLength: 1, maxLength: 255` | `string` |
| `text` | `type: string` | `string` |
| `int` | `type: integer, format: int64` | `int64` |
| `bool` | `type: boolean` | `bool` |
| `time` | `type: string, format: date-time` | `time.Time` |
| `uuid` | `type: string, format: uuid` | `uuid.UUID` |
| 末尾 `?` | `required` に入れず `nullable: true` | ポインタ（`*time.Time` など）。応答では `null` |
| `:readonly` | `<Resource>` にだけ `readOnly: true` で現れ、`<Resource>Input` には無い（送ると 400） | domain・api の `<Resource>` にはあり、`service.<Resource>Input` には無い。保存は他のフィールドと同じ |
| `uuid:ref=<resources>` | `uuid` と同じに `description: The ID of an existing room (/rooms/{id}).` が付く | `uuid.UUID`（`*uuid.UUID`）。service が存在を確かめる（下の「参照するフィールド」） |

Postgres の列の型は [postgres.md](postgres.md#マイグレーション)、DynamoDB の型は [dynamo.md](dynamo.md#書式)。

- どのリソースにも読み取り専用の `id`（uuid）・`created_at`・`updated_at` があり、`<Resource>` スキーマにだけ現れる。`<Resource>Input` は `additionalProperties: false` なので、クライアントが送ると 400 になる。
- 更新は `PUT` の全置換。nullable フィールドを省略すると `null` になる。

## サーバーが設定するフィールド

`status` のように、クライアントには返すが書かせない（service のワークフローだけが変える）フィールドは `--fields "title:string,status:string:readonly,reviewed_at:time?:readonly"` と書く。全部のフィールドを `:readonly` にはできない（`<R>Input` が空になる）。

- **API**：`<R>` に `readOnly: true` 付きで現れ、`<R>Input` には無い。クライアントが送ると 400（`errors[].field` は `/status`）。
- **保存**：他のフィールドと同じ（pg はマイグレーションの列とクエリ、dynamo は宣言ファイルの属性、`domain.<R>`、契約テストの harness）。宣言ファイルに `readonly` の印は無い。
- **service**（`internal/service/<r>.go`）：`service.<R>Input` には無い。非公開の `<r>State`（読み取り専用のフィールドだけの構造体）を介して、`Create` は `initial<R>State(in, now)` の値で、`Update`（PUT の全置換）は保存済みの値（`<r>StateOf(cur)`）で組み立てるので、PUT で消えない。値を変えるのは自分で書く service のメソッド（`<r>_<話題>.go`。例：`POST /widgets/{id}/approve` が `Status` を変えて `repo.Update`）。
- **初期値は自分で決める（機械が止める）**：生成される `initial<R>State` の値はゼロ値の仮置きで、その上に `TODO(gen resource)` がある。
  - この TODO が残っている間、`make lint`（`go run ./tools/gen check`）が `internal/service/widget.go:42: TODO(gen resource) left over: the generated initial values of the server-managed (read-only) fields are zero-value placeholders. …` で落ちる。初期値を書き（ゼロ値が正しいならそのまま）、コメントを消す。
  - service のテストの `want<R>`（`internal/service/<r>_test.go`）は仮置きの値を期待しているので、値を変えると `make test` が `got … Status:pending` の差分で落ちる。テストの値も合わせる。
- **テスト**：`Test<R>Service_UpdateKeepsServerManagedFields` が、repository 経由で別の状態（`servicetest.<R>ServerState`）にした値を `Update` が保つことを確かめる。HTTP のテストは応答に値が出ること・PUT で保たれること・送ると 400 になることを確かめる。

## 参照するフィールド

予約が会議室を指す `room_id` のように、別のリソースの ID を持つフィールドは `--fields "room_id:uuid:ref=rooms,starts_at:time,ends_at:time"` と書く（null を許すなら `room_id:uuid?:ref=rooms`）。

- **書き方の理由**：`:readonly` と同じ「型の後の修飾子」の位置に置き、型は明示的に `uuid`（参照は ID なので）。`ref(rooms)` は括弧がシェルの記号で引用が要り、`room_id:rooms.id` は型の位置に型でないものが来るので採らない。`=` はシェルでもカンマ区切りでも特別な意味を持たない。参照先は `gen resource` に渡したのと同じ**複数形**で書く（単数形はエラーになり、複数形を案内する）。
- **参照先は先に作る**：参照先のリソースが無い、自分自身を指す、参照先の配線（`internal/app/api.go` の `<p>Repo`）や `servicetest.<P>(id, n)` が無い場合は、何も書かずにエラーになる。
- **service**：`New<R>Service` が参照先の repository（`service.<P>Repository`、参照先の service が使うのと同じもの）を最後の引数で受け取る（同じリソースを指すフィールドが 2 つあっても 1 つ）。`Create`・`Update` は `validate` の後、トランザクションの中で最初に `checkRefs` を呼び、参照先の `Get` が `domain.ErrNotFound` なら `domain.InvalidArgument`（400、`errors[].field` は `/room_id`、`message` は `must be the ID of an existing room`）。null は確かめない。`Update` は更新対象の存在より先に確かめる（他の入力の検証と同じ順）。
- **外部キーは無い**（DSQL に外部キー制約は無く、`REFERENCES` も使わない。[postgres.md](postgres.md#aurora-dsql-のルール)）。保証するのは「書いた時点で参照先があった」ことだけ（機械は検査しない。[AGENTS.md](../../AGENTS.md#機械が検査しないルール)）。
  - 参照先を消しても参照元は残る。必要なら参照先の service の `Delete` に「参照されていれば 409」の規則を足す（参照元を数える repository のメソッドと下のインデックスを使う）。
  - 参照先の削除と参照元の書き込みが同時に起きると、どちらもコミットされうる（[書き込みスキュー](transactions.md#書き込みスキュー)。防ぐなら参照元の書き込みで参照先の行にも書く）。
- **保存**：
  - pg：`create_<name>` の次に、フィールドごとの別のマイグレーション `NNNNNN_create_<name>_<field>_idx`（`CREATE INDEX IF NOT EXISTS <name>_<field>_idx ON <name> (<field>, id)`。1 ファイル 1 文で、DSQL ではドライバが `ASYNC` に書き換える。`id` を含めるのは「ある会議室の予約を新しい順に」の keyset 一覧にそのまま使えるようにするため）。
  - dynamo：宣言ファイルに索引 `by_<field>`（`pk: <field>`、`sk: id`。nullable ならスパース）を足す。
  - どちらも生成されたコードは使わない（参照元を数える・一覧するクエリを自分で足すときのため）。
- **テスト**：`servicetest.Seed<R>Refs` が参照先の repository（`memory.Repo`）に参照先の項目を 2 つ入れ、`servicetest.<R>Input` がそれを指す。`Test<R>Service_UnknownReference` と HTTP の検証ケース（`POST`・`PUT` に存在しない ID → 400）が確かめる。

## gen job と gen cron

ジョブ・cron の雛形を作る。

```sh
go run ./tools/gen job sync_user_ids --service=widget --dry-run
go run ./tools/gen cron purge_drafts --schedule "cron(0 3 * * ? *)" --service=bookmark --dry-run
```

| 引数・フラグ | 意味 |
|---|---|
| `<name>` | snake_case（命名規約と同じ綴り）、32 文字以内（`domain.ValidJobName`）。フラグの前後どちらに置いてもよい |
| `--service` | 必須。ハンドラが呼ぶ service の**単数形**の snake_case（`note`、`bookmark`）。`handler.Deps` の `<X>Service` フィールドから解決し、無ければ存在する service の一覧をエラーに出す（複数形を渡すと単数形を提案する） |
| `--schedule` | cron だけ必須。下の「スケジュールの書式」 |
| `--dry-run` | 上の「共通の振る舞い」 |
| `--root` | リポジトリのルート（既定 `.`） |

### スケジュールの書式

- EventBridge Scheduler の式（UTC）：`rate(1 hour)`・`rate(15 minutes)`・`rate(2 days)`（値が 1 なら単数形、2 以上なら複数形の単位。秒・週は無い）、`cron(分 時 日 月 曜日 年)`（6 フィールド。日と曜日のどちらか一方が `?`）。
- 1 回だけの `at(...)` は受け付けない（cron は繰り返し実行のためのもの。1 回だけの処理はジョブを enqueue するか、cron 関数を手で 1 回呼ぶ）。
- 生成器と `addCron` が受け付ける形は同じ一覧（`infra/stack.go` の `cronScheduleForms`）で、`TestScheduleFormsMatchInfra` が Node なしで一致を確かめる。
- よくある間違い（単位の単複、Unix cron の 5 フィールド、`?` の付け忘れ、範囲外の値、`cron(...)` で包み忘れ）は直し方つきのエラーになる。完全な検査は CloudFormation がデプロイ時に行う。

### ジョブ・cron の生成物

<!-- sample -->
雛形のコミット `4b2888f`（`index_note`）・`d50e216`（`cleanup`）がこの出力そのもの（[template.md](template.md#往復検査) の往復検査が確かめる）。
<!-- /sample -->

| | job | cron |
|---|---|---|
| 新規 | `internal/domain/job_<name>.go`（空の `<Name>Job` と `JobName`）、`internal/handler/job/<name>.go`（スタブ）、`internal/app/job_<name>_test.go`（`TestJob_<Name>`） | `internal/handler/cron/<name>.go`（スタブ）、`internal/app/cron_<name>_test.go`（`TestCron_<Name>`） |
| 差し込み | `app-jobs`：`job.Register(r, job.<Name>(s.<X>Service))`、`infra-jobs`：`k.addJob("<name>")` | `app-crons`：`r.Register("<name>", cron.<Name>(s.<X>Service))`、`infra-crons`：`k.addCron("<name>", "<schedule>")` |

- **書く前に確かめること**：名前の形と長さ、`--service`・`--schedule`、対象ファイルが無いこと、名前がまだ使われていないこと（登録の行・`infra/stack.go` の行を別の綴り（別のスケジュール・別の service）でも探す。ジョブは同じ `JobName` を返すペイロード型も）、生成する Go の宣言（`<Name>Job`、`job.<Name>`、`cron.<Name>`、`TestJob_<Name>` など）が同じパッケージの既存の宣言とぶつからないこと、マーカーがちょうど 1 つ。
- 書いた後に `go build ./...`、`go vet -tags contract ./internal/...`、`go -C infra vet ./...`（`infra/` は別モジュール）、`go test ./internal/app -run '^(TestJobsMatchInfra|TestJob_<Name>)$'`（cron は `TestCronsMatchInfra|TestCron_<Name>`）を実行する。失敗したら作ったファイルを消し、`internal/app/*.go` と `infra/stack.go` を元に戻す。
- 差し込んだファイルは gofmt だけを通す（import は変えない。`infra/stack.go` の import はパスの末尾と名前が違うため）。
- 生成直後のスタブは `make lint`（`jobpayload` を含む。空のペイロードは通る）と `make test` を通る（`make test-gen` が検査）。最後に「次にやること」（[jobs-cron.md](jobs-cron.md#ジョブを生成したら)）を表示する。

## ジェネレータの差し込みマーカー

- 手書きファイルの中で、ジェネレータが追記する位置に `// gen:insert:<name>` という行コメントを置く。ジェネレータはマーカーの**直前**に追記する（マーカーは常に最後に残る）。
- マーカーの一覧は `tools/gen/internal/markers/markers.go` の `All` が唯一の正。`go run ./tools/gen check`（`make lint` に含まれる）が、各マーカーが登録されたファイルにちょうど 1 回あること、未登録のマーカーが無いことを検査する。**マーカーを消さない・動かさない・複製しない。**

| マーカー | ファイル | 追記されるもの |
|---|---|---|
| `handler-fields` | `internal/handler/server.go` | `handler.Server` に埋め込む `<Resource>Handler` |
| `handler-deps` | `internal/handler/server.go` | `handler.Deps` の service フィールド |
| `handler-init` | `internal/handler/server.go` | `handler.NewServer` 内のハンドラ生成 |
| `app-repositories` | `internal/app/api.go` | repository の生成 |
| `app-services` | `internal/app/api.go` | service の生成 |
| `app-handler-deps` | `internal/app/api.go` | `handler.Deps{...}` の値 |
| `app-jobs` | `internal/app/jobs.go` | `registerJobs` 内の `job.Register(r, job.<Name>(s.<Resource>Service))` |
| `app-crons` | `internal/app/cron.go` | `registerCrons` 内の `r.Register("<name>", cron.<Name>(s.<Resource>Service))` |
| `infra-jobs` | `infra/stack.go` | `k.addJob("<name>")`（SQS キュー＋DLQ＋worker のイベントソース＋送信権限） |
| `infra-crons` | `infra/stack.go` | `k.addCron("<name>", "<schedule>")`（EventBridge Scheduler のスケジュール） |
