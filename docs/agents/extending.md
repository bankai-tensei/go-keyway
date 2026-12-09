# 生成したリソースを手で拡張する

既存のリソースにエンドポイント・ワークフロー・クエリ・service の依存を足す、生成された操作を外す、一意性・所有者ごとの一覧・参照先の存在確認を足すときに読む。

## 手で足すエンドポイント

オペレーションの所有・命名・置き場所の 1 つの規則。

`gen resource` の出力もこの規則に従っている。

- **所有**：オペレーションは**パスの最初の区切りのリソース**に属する。`POST /books/{id}/loans` は `books`（単数形 `book`）のもの。`loans` が別のリソースとして存在していても変わらない（入れ子のパスは親のリソースの操作。`loans` 自身の操作は `/loans` で始まるパスに置く）。
- **tag**：その複数形 1 つだけ（`tags: [books]`）。
- **operationId**：英小文字の動詞＋所有リソースの単数形（コレクションなら複数形）の Go 形＋任意の語：`createBookLoan`、`listBookLoans`、`archiveBook`、`searchBooks`。strict server のメソッド名はこれの Go 形（`CreateBookLoan`）。
- **スキーマ名**：所有リソースの単数形で始める（`BookLoan`、`BookLoanInput`、`BookLoanList`）。応答が既存のリソースの表現そのものなら、新しいスキーマを作らずにそのスキーマを `$ref` する（`Loan`）。
- **OpenAPI**：パスは `paths` の末尾に足す。エラー応答は共有の `components/responses` を `$ref` し、`{id}` は `#/components/parameters/ID`、一覧は `Cursor`/`Limit` を使う。409 を返しうるなら宣言する（[api.md](api.md#openapi-の書き方)）。
- **置き場所**：生成されたファイル（`book.go` など）には配線だけを書き、中身は `book_<話題>` のファイルに置く（下の「リソースの手書きの拡張」）。
  - handler のメソッドは `<Singular>Handler`（`BookHandler`）に、`internal/handler/book_<話題>.go`（`book_lending.go`）で足す。話題を別のリソースの単数形にしない（`book_loans` というリソースがあれば `book_loan.go` はそちらのファイル）。
  - 業務ロジックは `BookService` のメソッドとして `internal/service/book_<話題>.go`。
  - 追加のクエリと repository は `db/queries/book_<話題>.sql` と `internal/repository/pg/book_<話題>.go`（dynamo は `internal/repository/dynamo/book_<話題>.go`）。
  - テストは `internal/app/book_<話題>_test.go`（HTTP 経由）と `internal/service/book_<話題>_test.go`、`_contract_test.go`。
- **検査**：`go run ./tools/gen check`（`make lint` に含まれる。`tools/gen/internal/apicheck`）が、tag、operationId の形、handler のメソッドのレシーバと置き場所（CRUD の 5 つは `<r>.go`、それ以外は `<r>_<話題>.go`）、`components.schemas` の名前を検査する。例：`api/openapi.yaml: POST /books/{id}/loans: tags must be exactly [books] (the resource named by the first path segment owns the operation), not [loans] (docs/agents/extending.md 「手で足すエンドポイント」)`。`/healthz` と共有スキーマ（`Health`・`Problem`・`FieldError`）は対象外。
  - 検査しないもの：service・repository・クエリ・テストを `<r>_<話題>` のファイルに置くこと、動詞が操作を正しく表すこと、既存のスキーマで足りるなら新しく作らないこと。

**業務ルールのある操作（ワークフロー）を足したら、それを迂回できる生成された操作を外す**（下の「生成した操作を外す」）。業務ルールで拒否するときは 409 に理由を付ける（[api.md](api.md#409-の理由)）。複数の行を読んで判断するならトランザクションと書き込みスキュー（[transactions.md](transactions.md#書き込みスキュー)）、並行性のテスト（[testing.md](testing.md#実-db-で-service-を確かめる)）も読む。

## リソースの手書きの拡張

生成されたリソースに手でロジックを足すときは、**生成されたファイルに書くのは配線だけ**（フィールド、コンストラクタの引数、拡張の呼び出し 1 行）にし、中身は次の名前のファイルに置く。`<r>` はリソースの単数形（または複数形）、`<話題>` は snake_case。

| 何を | どこに | 例（notes） |
|---|---|---|
| HTTP ハンドラのメソッド（手で足すエンドポイント） | `internal/handler/<r>_<話題>.go`（`<R>Handler` のメソッド。生成された `<r>.go` には CRUD の 5 つだけ） | `note_archive.go`（`ArchiveNote`） |
| service のメソッド・追加の repository interface | `internal/service/<r>_<話題>.go`（テストは `_test.go`） | `note_index.go`（`Index`・`enqueueIndex`）、`note_cleanup.go`（`DeleteExpired`） |
| service テスト用のフェイク | `internal/service/servicetest/<r>_<話題>.go` | `note_index.go` |
| 追加のクエリと repository | `db/queries/<r>_<話題>.sql`、`internal/repository/{pg,dynamo}/<r>_<話題>.go`（契約テストは `_contract_test.go`） | `note_index.sql`、`pg/note_index.go` |
| 追加のマイグレーション | `db/migrations/NNNNNN_<動詞>_<r>_<話題>.{up,down}.sql` | `000002_create_note_index`、`000003_create_notes_created_at_idx` |
| ドメイン型・HTTP 経由のテスト | `internal/domain/<r>_<話題>.go`、`internal/app/<r>_<話題>_test.go` | `app/note_archive_test.go` |
| ジョブ・cron | `gen job`／`gen cron --service=<r>` で作る。ハンドラが `*service.<R>Service` を受け取るものがそのリソースに属する | `index_note`、`cleanup` |

名前がもっと長い別のリソースの名前で始まるファイルはそちらに属する（`note_tag_x.go` は `note_tags` のもの）。
<!-- sample -->
この規則は往復検査が「リソースに属するがテンプレートの出力ではないもの」を見分けるのにも使う（`resource.Extensions`、`jobcron.Owned`）。
<!-- /sample -->

### リソースをまたぐワークフローの repository interface

**それを使う service の、操作を所有するリソース（パスの最初の区切り）の拡張ファイル**に置く。相手のリソースのファイルには置かない。interface は使う側が必要なメソッドだけで宣言するもの（Go の慣習。repository interface は service 側で定義する）で、その操作の handler・service・クエリと同じ `<r>_<話題>` に揃えると 1 つの規則で済む。例：`POST /books/{id}/loans`（`books` のもの）が `loans` テーブルを数えて書くなら：

| 何を | どこに |
|---|---|
| interface | `BookLendingRepository`（`CountOpenLoans`・`CreateLoan`）を `internal/service/book_lending.go` に。`BookService` のフィールド・`NewBookService` の引数として受け取る |
| 実装・クエリ | `pg.BookLendingRepository` を `internal/repository/pg/book_lending.go`、クエリを `db/queries/book_lending.sql` に（引くのが `loans` テーブルでも）。契約テストは `book_lending_contract_test.go` |
| テストダブル | `servicetest.BookLending` を `internal/service/servicetest/book_lending.go` に |
| `loans` の生成済みの CRUD で足りる部分 | 新しい interface に書き写さず、生成された `service.LoanRepository` をそのまま受け取る（`NewBookService(…, loans LoanRepository)`。`internal/app` で `loanRepo` を渡す） |

`loans` 側の拡張（`loan_*.go`）に置くのは、`loans` が所有する操作（`/loans` で始まるパス）が使うものだけ。この置き場所は機械が検査しない。

### 名前の衝突

機械が止める（`tools/gen/internal/owners`。リソースの一覧は `internal/repository/contracttest/<単数形>.go` の `<R>Harness`）。例：`loans` と `loan_notices` があるとき、loans の拡張に話題 `notice` を付けると `loan_notice.go`＝`loan_notices` のファイルになる。

| 順序 | 何が起きるか |
|---|---|
| 拡張（`loan_notice.go`・`loan_notice_x.go`、loans のもの）が先、`gen resource loan_notices` が後 | 何も書かずに失敗：`internal/service/loan_notice.go already exists as a hand-written extension of resource loans (topic "notice"), and resource loan_notices needs this name …`、`… loan_notice_x.go is a hand-written extension of resource loans (topic "notice_x") today, but resource loan_notices would take it over …` |
| `loan_notices` が先、loans のメソッドを `loan_notice*.go` に書く | `make lint`（`gen check`）が失敗：`internal/service/loan_notice_x.go: declares methods of LoanService (resource loans), but its name puts it in resource loan_notices … Rename it loan_<topic>.go …`（`<R>Service`・`<R>Repository`・`<R>Handler` のメソッドで判定） |
| ジョブ `posting`（`job_posting*`）が先、`gen resource job_postings` が後／その逆の `gen job` | 何も書かずに失敗（`the job "posting" has files named job_posting …`／`the job's files … would belong to resource job_postings …`）。cron も同じ（`cron_<name>`） |

検出しないもの：メソッドを持たない拡張ファイル（追加の SQL、型だけのファイル、テスト）の名前が意図と違うリソースを指していること。

## service の依存を増やす

手書きの repository・`JobEnqueuer`・設定・ロガーを service に渡す。

生成された `New<R>Service(repo, tx, clock, newID)` に引数を足すのは、拡張（ジョブの投入、追加の repository）が要るときの正しい形（サンプル `notes`：`NewNoteService(repo, tx, clock, newID, jobs, index, retention, log)`、写しは `docs/examples/internal/service/note.go.txt`）。引数を足すと**呼び出し元がコンパイルエラーになる。それで全部であり、手で直す前提**：

| 呼び出し元 | 直し方（notes の例） |
|---|---|
| `internal/app/api.go` の `newServices` | 本物を渡す：`jobs`、`pg.NewNoteIndexRepository(pgDB)`、`cfg.NotesRetention`、`log` |
| `internal/service/<r>_test.go` の `newTest<R>Service`（1 か所） | テストダブルを渡す：`&servicetest.Jobs{}`、`servicetest.NewNoteIndex()`、`0`、`slog.New(slog.DiscardHandler)` |
| `internal/app/<r>_test.go` の `new<R>TestAPI`（1 か所） | 同上 |
| 拡張のテスト（`<r>_<話題>_test.go`、`job_<name>_test.go` など） | 同上。ダブルの中身を確かめるテストは自分でダブルを持つ |

- repository と service の生成は `internal/app/api.go` の `newServices` 1 か所で、API・worker・cron が共有する（`core.go` の `newCore`）。
- 生成したリソースではこの手直しが「テンプレートとのずれ」になるが、往復検査はサンプルにしか走らないので記録は要らない。

### テストダブル

- 手書きの repository interface（`NoteIndexRepository` など、`internal/service/<r>_<話題>.go` に宣言）のテストダブルは `internal/service/servicetest/<r>_<話題>.go` に置き、service のテストと `internal/app` のテストで共有する（`servicetest.NoteIndex` が見本：`docs/examples/internal/service/servicetest/note_index.go.txt`）。
- `servicetest` は `internal/repository/memory` を import してよい（depguard の `service-test-repository`。代わりに `servicetest` を import できるのは `_test.go` だけ：`test-helpers`）。
- interface のメソッドがリソースの行を読み書きするなら、ダブルは `memory.Repo` を持ち、追加のメソッドを `All()`（全件のコピー、ID 降順）から答える。こうすると CRUD で入れた行と追加のメソッドが同じデータを見る：
  ```go
  // internal/service/servicetest/book_lending.go
  // BookLending is an in-memory service.BookLendingRepository on Loans.
  type BookLending struct{ Loans *memory.Repo[domain.Loan] }

  func NewBookLending() *BookLending {
  	return &BookLending{Loans: memory.New(func(l domain.Loan) uuid.UUID { return l.ID })}
  }

  func (x *BookLending) CountOpenLoans(_ context.Context, bookID uuid.UUID) (int64, error) {
  	var n int64
  	for _, l := range x.Loans.All() {
  		if l.BookID == bookID && l.ReturnedAt == nil {
  			n++
  		}
  	}
  	return n, nil
  }

  func (x *BookLending) CreateLoan(ctx context.Context, l domain.Loan) error { return x.Loans.Create(ctx, l) }
  ```
- **絞った一覧（ページング付き）は `memory.Repo.ListWhere(ctx, p, keep)` で答える。** `List` と同じ順序（ID 降順）・件数・`NextCursor`（続きがあるときだけ）・keyset のカーソル（カーソルの項目が消えていても続きから）・`Limit` の範囲外と不正なカーソルの拒否を、`keep` が真を返す項目だけで行う。カーソルの扱いをダブルに書き写さない（書き写すと本物の repository の契約からずれる）：
  ```go
  // internal/service/servicetest/favorite_by_user.go
  type FavoriteByUser struct{ Favorites *memory.Repo[domain.Favorite] }

  func (x FavoriteByUser) ListFavoritesByUser(ctx context.Context, userEmail string, p domain.ListParams) (domain.Page[domain.Favorite], error) {
  	return x.Favorites.ListWhere(ctx, p, func(f domain.Favorite) bool { return f.UserEmail == userEmail })
  }
  ```
  テストでは CRUD の repository と同じ `memory.Repo` を渡す（`repo := memory.New(…)`、`service.NewFavoriteService(repo, …, servicetest.FavoriteByUser{Favorites: repo})`）。`keep` は `Repo` をロックしたまま呼ばれるので、中で `Repo` を呼ばない。
- 派生データのようにリソースの行でないもの（`note_index`）は、`servicetest.NoteIndex` のように map で書く。

## 生成した操作を外す

ワークフローに置き換えるとき。

業務ルールのある操作（例：在庫を確かめて貸す `POST /books/{id}/loans`）を手で足したら、そのルールを迂回できる生成された操作（`POST /loans`・`PUT /loans/{id}`）を外す。残すとクライアントがルールを破った貸出を作れる。`gen resource` は常に 5 つの操作を作るので、外すのは次の手順で、各段で機械が次のファイルを指す（`make test-gen` が widgets でこの連鎖を確かめる）。

1. `api/openapi.yaml` から操作（`paths./loans.post` など）を消し、`make generate`。
2. `go build ./...` が失敗する：`internal/handler/loan.go: undefined: api.CreateLoanRequestObject`。そのハンドラのメソッドを消す（使われなくなった非公開の変換関数は golangci-lint の `unused` が指す）。
3. `make lint` の `deadservice` が失敗する：`internal/service/loan.go:73: LoanService.Create is called only by tests …`。service のメソッドを消す。消すと、それだけが使っていた残骸を次の `deadservice` が指す（`field LoanService.newID is never read, not even by tests …`、`Update` も外したなら `type LoanInput`・`method LoanInput.validate is used only by tests …`）。それも消す。
   - 報告はテストが使っているか（`is called only by tests`・`is used only by tests`・`is read only by tests`：消すとコンパイラがそのテストを指す）、何も使っていないか（`is not called anywhere, not even by tests` など：消すだけ）を区別する。テストがコンパイルできない間は区別できず、`is not called outside tests (the tests do not compile, …)` になる。
4. 消したメソッドを使うテスト（`internal/service/loan_test.go`、`internal/app/loan_test.go` の `POST /loans` など）を**全部まとめて**洗い出す：
   ```sh
   go test -tags contract -exec true -gcflags=-e ./...
   ```
   テストを実行せずにコンパイルだけする（`-exec true`。DB にも繋がない）。`-tags contract` で契約テストも含め、`-gcflags=-e` で 1 パッケージ 10 件の打ち切り（`too many errors`）をやめる。`go vet` はパッケージごとに最初のエラーしか出さないので、直しては走らせるの繰り返しになる。外部テストパッケージ（`package x_test`）は同じディレクトリの内部テストがコンパイルできてから検査されるので、直したらもう一度走らせる。
   指されたテストは消すか、データの用意を変える。生成された service・HTTP のテストは、残す操作（`Get`・`List`・`Delete`）のテストでも**データの用意に `Create`（`POST /loans`）を使っている**ので、次のどれかにする：
   - **repository に直接入れる**（既定）：テストの補助（`newLoanTestAPI`・`newTestLoanService`）が `memory.Repo` も返すようにし、`repo.Create` で入れる。時刻は `domain.NormalizeTime` 済みにする（`memory.Repo` が拒否する）。
     ```go
     func newLoanTestAPI(t *testing.T) (*testAPI, *servicetest.Clock, *memory.Repo[domain.Loan]) {
     	t.Helper()
     	clock := servicetest.NewClock()
     	repo := memory.New(func(x domain.Loan) uuid.UUID { return x.ID })
     	svc := service.NewLoanService(repo, service.NoTx{}, clock.Now, servicetest.IDs())
     	return newTestAPI(t, handler.Deps{LoanService: svc}), clock, repo
     }

     // seedLoan stores what the removed POST /loans would have created.
     func seedLoan(t *testing.T, repo *memory.Repo[domain.Loan], n int) domain.Loan {
     	t.Helper()
     	l := servicetest.Loan(servicetest.ID(n), n) // normalized times, CreatedAt = servicetest.Start
     	if err := repo.Create(t.Context(), l); err != nil {
     		t.Fatal(err)
     	}
     	return l
     }
     ```
     期待値の組み立て（`wantLoan(id, in, …)`）が `api.LoanInput`・`service.LoanInput` を受け取っているなら、`domain.Loan` から作る形に変える（`<R>Input` は操作と一緒に消えることが多い）。`POST` と `PUT` を両方外して `service.LoanInput` を消すと、`servicetest.LoanInput` もコンパイルできなくなる：`servicetest.Loan` が `domain.Loan` を直接組み立てるように書き換え、`LoanInput` を消す（値を決める場所は 1 か所のまま）。
   - **ワークフローの操作で作る**（`POST /books/{id}/loans`）：本物の経路を通るが、その前提（本・在庫）も用意することになる。ワークフロー自身のテスト（`internal/app/book_lending_test.go`）ではこちら。
   - 消した操作だけを確かめていたテスト（CRUD テストの作成・更新の部分、`POST`・`PUT` の入力検証のケース）は消す。
5. repository の `Create`・`Update` は残す（契約テスト `RunCRUD` の対象で、ワークフローの service が使う）。
6. 外した操作だけが使っていたスキーマ（`POST` と `PUT` を両方外したときの `<R>Input` など）は、`make lint` の `gen check` が `api/openapi.yaml: components.schemas.LoanInput is not used by any operation …` と指す（どのオペレーションからも `$ref` で直接・間接に届かないスキーマ。共有の `Health`・`Problem`・`FieldError` は対象外）。`api/openapi.yaml` から消して `make generate`。

- **`DELETE` も外すか**：ワークフローに取消・返却など、記録を消さずに状態で終わらせる操作（`POST /loans/{id}/return` など）があるなら、生成された `DELETE /loans/{id}` も外す（行を消すと、ワークフローの記録と、それに基づく判断（在庫の数え方など）を迂回できる）。ワークフローが読まないデータを消すだけなら残してよい。

### deadservice が数えるもの

`go run ./tools/lint/deadservice ./...`（`make lint` に含まれる）。

- `internal/service`（テスト以外のファイル）の宣言を、テスト以外のファイルからの参照で数える（`servicetest` もテスト扱い。報告は位置の順）。
- 対象は `<R>Service` 型の公開メソッド、それ以外のメソッド・関数・型（自分のメソッドの中からの参照は数えない）、構造体のフィールド（読む参照だけを数え、コンストラクタやリテラルでの設定・代入は数えない）。
- interface 経由の呼び出しは数えないので、handler・ジョブ・cron には具体型（`*service.<R>Service`）を渡す（今の形。interface 経由でしか呼ばないと「テストからしか呼ばれない」と報告される）。
- 報告しないもの：`<R>Service` 以外のメソッドで名前とシグネチャがどれかの interface のメソッドと一致するもの（`NoTx.Run`、`Error` など）、interface のメソッド（repository interface）、埋め込みフィールド、タグ付きのフィールド、全 service の共有部品（`service.go`・`job.go` の宣言。リソースが 1 つも無くても残す）。

## よくある要件の形

一意性・所有者ごとの一覧・参照先の存在確認。

生成したリソースにこれらを足すときは次の形にする（推測で生成物を書き換えない）。置き場所は上の「リソースの手書きの拡張」のとおり、生成されたファイルには配線だけ。例は `gen resource favorites --fields "user_email:string,room_id:uuid"` で、「利用者（`user_email`）ごとに部屋（`room_id`）のお気に入りは 1 つ」「ある利用者のお気に入りの一覧」「`room_id` は実在する部屋」。

### 一意性（組を 1 つに）

**pg（推奨。生成されたコードとテストはそのまま）**

- 一意インデックスを別のマイグレーションで足す（`db/migrations/NNNNNN_create_favorites_user_email_room_id_idx.up.sql`：`CREATE UNIQUE INDEX IF NOT EXISTS favorites_user_email_room_id_idx ON favorites (user_email, room_id)`、down は `DROP INDEX IF EXISTS …`）。重複する `INSERT` は `23505` → `domain.ErrConflict`（`mapError`）→ 409。ID は生成されたまま `newID`（UUIDv7）。
- 理由を付けるなら service で変える（`Create` は新しい ID で書くので、`Create` の `ErrConflict` は一意インデックスのもの）：
  ```go
  // internal/service/favorite_unique.go
  var ErrAlreadyFavorite = domain.NewConflict("already_favorite", "This room is already a favorite of this user.")

  // favoriteConflict turns the unique index's conflict into the reason.
  func favoriteConflict(err error) error {
  	if errors.Is(err, domain.ErrConflict) {
  		return fmt.Errorf("favorite: %w", ErrAlreadyFavorite)
  	}
  	return err
  }
  ```
  生成された `Create`（`internal/service/favorite.go`）には配線 1 行：`return domain.Favorite{}, favoriteConflict(err)`。組を `PUT` で変えられるなら `Update` も同じ。
- 数えてから入れる（`SELECT count(*)` → `INSERT`）形にしない：同時の 2 件が両方 0 件を読んで両方入る（[書き込みスキュー](transactions.md#書き込みスキュー)）。
- テスト：契約テストの harness（`New(id, n)`）は n ごとに違う値を作るので、一意インデックスがあっても `RunCRUD` は通る。重複が `domain.ErrConflict` になることは pg の契約テストの隣（`internal/repository/pg/favorite_unique_contract_test.go`、build tag `contract`）。`memory.Repo` は一意インデックスを知らないので、service の理由のテストには `Create` だけ組を確かめる包装を `servicetest` に置く：
  ```go
  // internal/service/servicetest/favorite_unique.go
  // UniqueFavorites is memory.Repo plus the unique index on (UserEmail, RoomID).
  type UniqueFavorites struct{ *memory.Repo[domain.Favorite] }

  func (r UniqueFavorites) Create(ctx context.Context, f domain.Favorite) error {
  	for _, x := range r.All() {
  		if x.UserEmail == f.UserEmail && x.RoomID == f.RoomID {
  			return fmt.Errorf("favorites_user_email_room_id_idx: %w", domain.ErrConflict)
  		}
  	}
  	return r.Repo.Create(ctx, f)
  }
  ```

**dynamo**

キー以外の一意制約は無く、トランザクションは同じテーブルの中だけ。**組から ID を決める**：`id` を組の SHA-1 UUID にすれば、生成された `Create` の `attribute_not_exists` が重複を `domain.ErrConflict` にする（`uuid.NewSHA1` は同じ入力から同じ UUID を返すので forbidigo が許す）。

```go
// internal/service/favorite_unique.go
// favoriteIDSpace never changes: a new value would change every ID.
var favoriteIDSpace = uuid.MustParse("0b8f7c2e-5d1a-4c9e-9f3b-2a6d4e8c1f70") // 一度だけ作った値

// FavoriteID is the ID of the (user, room) pair: one item per pair.
func FavoriteID(userEmail string, roomID uuid.UUID) uuid.UUID {
	return uuid.NewSHA1(favoriteIDSpace, []byte(userEmail+"\x00"+roomID.String()))
}
```

生成されたコードの直し方（機械が順に指す）：

1. `Create` の `id, err := s.newID()` とその `if err != nil` を `id := FavoriteID(in.UserEmail, in.RoomID)` にし、`Run` のエラーを上の `favoriteConflict` に通す。
2. `make lint` の `deadservice` が `field FavoriteService.newID is never read, not even by tests …` と指す。フィールドと `NewFavoriteService` の引数 `newID` を消し、コンパイラが指す呼び出し元（`internal/app/api.go` の `newServices` の `service.NewID`、`newTestFavoriteService`・`newFavoriteTestAPI` の `servicetest.IDs()`）から渡すのをやめる。
3. 生成されたテストは作成した項目の ID に `servicetest.ID(1)`・`ID(2)` … を期待している。期待値を `service.FavoriteID(<その入力の UserEmail>, <RoomID>)` にする（`internal/app` のテストからも使うので公開する。`Create` が使うので `deadservice` は報告しない）。生成されたテスト値は n ごとに違う組なので ID もぶつからない。一覧のテストは「ID 降順」のまま正しいが、ID が作成順でなくなるので、期待する並びを ID の降順に並べ直す（作成順の一覧が要るなら pg を選ぶ）。
4. 組のフィールドを `PUT` で変えると ID と食い違う：`Update` で保存済みの組と違えば `domain.InvalidArgument` にするか、`PUT` を外す（上の「生成した操作を外す」）。削除して作り直すと同じ ID に戻る。

契約テスト（`RunCRUD`）は harness が ID を作るので変わらない。

### 所有者ごとの一覧（ある利用者のお気に入り）

- **生成された `List` は残す**：repository の `List`（pg の `ListFavorites`、dynamo の定数キーの `list` 索引）は `contracttest.RunCRUD` が確かめる。絞った一覧は**別の repository メソッド**（`ListFavoritesByUser`）として拡張ファイルに足し、生成された `List` を書き換えない。
- **API**：新しいパスを作らず、生成された一覧の操作 `GET /favorites`（`listFavorites`）にクエリパラメータ `user_email`（`in: query`、`schema: {type: string}`）を足して `make generate`。全件の一覧を許さないなら `required: true`、許すなら省略可にする。
- **service**（`internal/service/favorite_by_user.go`）：使う側の interface とメソッド。`byUser FavoriteByUserRepository` は `NewFavoriteService` の引数に足し（上の「service の依存を増やす」）、`internal/app` では同じ repository（`favoriteRepo`）を渡す。
  ```go
  // FavoriteByUserRepository is the query behind ListByUser.
  type FavoriteByUserRepository interface {
  	ListFavoritesByUser(ctx context.Context, userEmail string, p domain.ListParams) (domain.Page[domain.Favorite], error)
  }

  // ListByUser returns one page of the user's favorites, newest first.
  func (s *FavoriteService) ListByUser(ctx context.Context, userEmail string, p domain.ListParams) (domain.Page[domain.Favorite], error) {
  	p, err := listParams(p) // the same Limit rules as List
  	if err != nil {
  		return domain.Page[domain.Favorite]{}, err
  	}
  	return s.byUser.ListFavoritesByUser(ctx, userEmail, p)
  }
  ```
- **handler**：生成された `ListFavorites`（`internal/handler/favorite.go`）で `req.Params.UserEmail` を読んで `ListByUser` を呼ぶ（省略可なら無いとき `List`）。必須にしたときは service の `List` を呼ぶものが無くなり、`deadservice` が `FavoriteService.List is called only by tests` と指すので、service の `List` とそのテストを消す（repository の `List` は interface のメソッドで、契約テストが使うので残す）。
- **pg**：`db/queries/favorite_by_user.sql` に生成された `ListFavorites`／`ListFavoritesAfter` と同じ形（全列をテーブルの列順に）で `WHERE user_email = @user_email`（`After` は `AND id < @after`）`ORDER BY id DESC LIMIT @page_size` の 2 つ、`internal/repository/pg/favorite_by_user.go` に生成された `List` と同じ形のメソッド、索引 `CREATE INDEX IF NOT EXISTS favorites_user_email_id_idx ON favorites (user_email, id)` を別のマイグレーションで。
- **dynamo**：`db/dynamo/favorites.yaml` の `indexes` に足す（`list` はそのまま）：
  ```yaml
  indexes:
    list:        # generated: List and contracttest.RunCRUD
      pk: {const: all}
      sk: id
    by_user:     # ListFavoritesByUser
      pk: user_email
      sk: id
  ```
  `make generate` の後、`internal/repository/dynamo/favorite_by_user.go` に生成された `List` と同じ形で書く（`list` は同じパッケージの `dynamo.go` のもの）：
  ```go
  func (r *FavoriteRepository) ListFavoritesByUser(ctx context.Context, userEmail string, p domain.ListParams) (domain.Page[domain.Favorite], error) {
  	query := func(ctx context.Context, after *uuid.UUID, limit int) ([]gen.FavoritesItem, error) {
  		return r.t.QueryByUser(ctx, gen.FavoritesByUserQuery{UserEmail: userEmail, After: after, Limit: limit})
  	}
  	toDomain := func(it gen.FavoritesItem) domain.Favorite { return domain.Favorite(it) }
  	id := func(x domain.Favorite) uuid.UUID { return x.ID }
  	return list(ctx, "list favorites by user", p, query, toDomain, id)
  }
  ```
  GSI は結果整合（作成直後の項目が出ないことがある。契約テストの `ListSettle` と同じ）。ローカルの既存テーブルは `docker compose down -v` で作り直す。
- **テスト**：repository は `internal/repository/{pg,dynamo}/favorite_by_user_contract_test.go`（他の利用者の項目が出ないこと、ページング）。service のテストダブルは `memory.Repo.ListWhere` で書く（上の「テストダブル」の `servicetest.FavoriteByUser`）。

### 参照先の存在確認（room_id が実在する部屋か）

新しく作るリソースなら `gen resource` の `:ref=` で生成できる（[gen.md](gen.md#参照するフィールド)）。既存のリソースに手で足すときは次の形。

- 参照はふつうの `uuid` のフィールド。DB の外部キーは使わない（Aurora DSQL に無く、DynamoDB はテーブルをまたがない）。
- **存在確認は service で行う**：`Create`・`Update` の `TxRunner.Run` の中で、相手のリソースの生成された repository interface（`RoomRepository`。新しい interface に書き写さない、上の「リソースをまたぐワークフローの repository interface」）の `Get` を呼び、`domain.ErrNotFound` をそのフィールドの 400 にする：`domain.InvalidArgument(domain.FieldError{Field: "/room_id", Message: "must refer to an existing room"})`（404 は URL の対象が無いときだけ）。`rooms RoomRepository` は `NewFavoriteService` の引数に足し、テストでは部屋の `memory.Repo` を渡す。
- 確かめた直後に相手が消されるのは、pg の同じトランザクションの中でも止まらない（読んだだけの行は `40001` にならない、[書き込みスキュー](transactions.md#書き込みスキュー)）。止めたいなら同じトランザクションで相手の行を読んだ値のまま `Update` で書き直す（[親の行にワークフロー用のカラムが無いとき](transactions.md#親の行にワークフロー用のカラムが無いとき)）か、相手の削除の側で参照の有無を確かめる。dynamo のリソース同士には原子性が無い。
