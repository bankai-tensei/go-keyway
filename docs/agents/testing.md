# テストの書き方

テストを書く・直すときに読む。テストの走らせ方（`make test`・`make test-contract` と `RUN`・`PKG`）は [AGENTS.md](../../AGENTS.md#作業完了の定義)。

## テストの置き場所と道具

| 確かめるもの | 置き場所 | 道具 |
|---|---|---|
| service の業務ルール | `internal/service/<r>_test.go`（拡張は `<r>_<話題>_test.go`） | `memory.Repo`、`servicetest` の時計・ID・入力・テストダブル |
| HTTP の振る舞い（ステータス、problem+json、ページング、検証エラー） | `internal/app/<r>_test.go` | 実際の middleware を通す |
| repository の契約 | `internal/repository/{pg,dynamo}/<r>_contract_test.go`（build tag `contract`） | `contracttest.RunCRUD` |
| 並行性に依存するルール（最後の 1 席など） | `internal/app/<r>_<話題>_contract_test.go`（build tag `contract`） | 本物の repository、`pgtest.Barrier`（下の「実 DB で service を確かめる」） |

- service のテストファイルが `internal/repository` から import してよいのは `memory` だけ（depguard の `service-test-repository` ルール。`//nolint` は不要）。
- `servicetest` と `pgtest` は `_test.go` からだけ import できる（depguard の `test-helpers`）。
- `servicetest.NewClock()`・`servicetest.IDs()`（どちらも goroutine から同時に使える）・`servicetest.ID(n)` を時計と ID に使う。

## テストの入力

置き場所は `internal/service/servicetest/<r>.go`。

service のテストと HTTP のテストは、**同じ 1 つの関数**で正しい入力を作る。`gen resource` がリソースごとに作る（サンプルのものは `gen remove-samples` が消す）。

| 宣言 | 中身 |
|---|---|
| `<R>Input(n int) service.<R>Input` | n = 1, 2, … ごとに違う正しい入力（値は下の「型ごとのテスト値」）。**業務ルールを満たす入力にする場所はここだけ**：`<R>Input.validate` に「終了は開始より後」「メールアドレスの形」などを足したら、ここの値を直す。HTTP のテストの `test<R>Input(n)` はこれを `api.<R>Input` に写すだけ |
| `<R>(id uuid.UUID, n int) domain.<R>` | 保存済みの項目（`<R>Input(n)` から `Create` が作るもの、時刻は `Start`。読み取り専用のフィールドはゼロ値）。repository に直接入れて用意するときに使う（このリソースを参照する別のリソースのテスト、[生成した操作を外す](extending.md#生成した操作を外す)の 4） |
| `Seed<R>Refs(t, <参照先>Repository…)`・`<r><Field>(n)` | 参照するフィールドがあるときだけ：入力が指す参照先の項目（参照先ごとに 2 つ、`<P>(id, n)` で作る）を、テストが service に渡した repository に入れる。テストは service を組み立てる所（`newTest<R>Service(t)`・`new<R>TestAPI(t)`）で 1 回呼ぶ |
| `<R>ServerState(x domain.<R>) domain.<R>` | 読み取り専用のフィールドがあるときだけ：ワークフローが残しうる別の状態（`Test<R>Service_UpdateKeepsServerManagedFields` が repository 経由で入れ、`Update` が保つことを確かめる）。生成された値は「違う」ことしか保証しないので、フィールドに規則ができたら（`status` は `pending` か `confirmed`）、規則を満たし、`Create` の初期状態と全フィールドで違う状態を返すように直す（同じだとそのテストが理由つきで落ちる） |

フィールドを足したら、ここと HTTP テストの `test<R>Input` にも足す（必須フィールドを忘れると HTTP テストが 400 で落ちる。nullable は検出されない）。

### 型ごとのテスト値

テンプレートの唯一の規則（`tools/gen/internal/resource/fields.go`）。

| 型 | `servicetest.<R>Input` の値（n ごと） | 契約テスト `New` | 契約テスト `Mutate` | HTTP の検証ケース（最初の必須フィールド） |
|---|---|---|---|---|
| `string` | `"<名前> n"` | `"<名前> n" + fixtureText` | `+= " (edited)"` | 欠落、256 文字、型違い（`1`） |
| `text` | `"<名前> n"` | `"<名前> n" + fixtureText` | `+= " (edited)"` | 欠落、型違い（`1`） |
| `int` | `int64(n)` | `n*10_000_000_000 + 位置` | 符号反転 | 欠落、`1.5`、型違い（`"x"`） |
| `bool` | `n%2 == 1` | `n%4 < 2` | 否定 | 欠落、型違い（`1`） |
| `time` | `Start + n 時間`（正規化前） | `fixtureTime(n) + 30 分` | `+ fixtureStep` | 欠落、`"not-a-time"`、型違い |
| `uuid` | `"<名前> n"` の SHA-1 UUID | 同左 | それから導いた SHA-1 UUID | 欠落、`"not-a-uuid"`、型違い |
| `T?` | 奇数 n は非 nil、偶数 n は nil | 同左 | nil ⇄ 非 nil（`flipTime` / `flip`） | 必須フィールドが無ければ最初のフィールドで型違いだけ |
| `uuid:ref=…` | `Seed<R>Refs` が入れる参照先 2 つのどちらか（n の偶奇） | `uuid` と同じ（repository は参照を確かめない） | `uuid` と同じ | 上に加えて、参照するフィールドごとに、存在しない ID の `POST` と `PUT` が 400 |

### スキーマ違反の 400 を確かめるとき

スキーマ違反の 400 の `errors` は最初の 1 件だけ（[api.md](api.md#検証の細部)）。テストで複数件や特定の 1 件目を期待しない（不正なフィールドは 1 つずつ確かめる。生成される HTTP の検証ケースもそうしている）。

## repository の契約

repository 実装は、ストアにかかわらず `contracttest.RunCRUD(t, contracttest.<Resource>Harness(repo, reset))` を通すこと。契約の正はスイートのコード（`internal/repository/contracttest/suite.go`）で、失敗メッセージがどの規則に反したかを示す。両ストアの実装は同じ契約テストを通る。

- `Create`：既存 ID なら `domain.ErrConflict`（保存済みの値は変えない）。
- `Get`：保存した値をそのまま返す（時刻は瞬間として比較し、マイクロ秒まで一致させる。`*time.Location` は問わない）。無ければ `domain.ErrNotFound`。`Get` は強整合。
- `Update`：全フィールドの置換（`CreatedAt` も書く。`CreatedAt` を保つのは service の責任）。無い ID は `domain.ErrNotFound`、作成はしない（upsert 禁止）。
- `Delete`：無い ID は `domain.ErrNotFound`。
- `List`：ID（UUIDv7 の 16 バイト）降順で、全フィールドを持つ項目を返す。各ページはちょうど `min(Limit, 残り)` 件。`NextCursor` は続きがあるときだけ非空（満杯の最終ページは空。`Limit+1` 件取って `domain.NewPage` に渡す）。`Items` は nil にしない。
- カーソルは `domain.ListParams.After` で読む（`DecodeCursor` を直接呼ばない。forbidigo が検査。空文字は「先頭から」）。カーソルは位置（keyset）であり、次のページは「カーソルの ID より小さい ID」。カーソルの項目が削除されていても続きから読める。不正なカーソルは `domain.ErrInvalidCursor`。
- 呼び出し側（service）は `1 <= Limit <= domain.MaxLimit` と、すべての時刻が `domain.NormalizeTime`（UTC・マイクロ秒切り捨て）済みであることを保証する。repository はこれを前提にしてよい。
- `Harness.ListSettle`：一覧が結果整合のストア（dynamo の GSI）は > 0 にする。一覧の検査だけがその時間内で再試行される。dynamo の契約テストは `DYNAMO_TEST_LIST_SETTLE` で決め、既定は AWS で 10s、DynamoDB Local で 0（GSI が同期的に更新されるため）。
- 契約テストの harness（`internal/repository/contracttest/<resource>.go` の `New`・`Mutate`）が新しいフィールドを埋めていなければ、`make test-contract` が `the Harness is wrong … Shelf` で落ちる。
- `memory.Repo[T]` は契約どおりに動き、加えて service のバグ（範囲外の `Limit`、正規化されていない時刻）をドメインエラーでないエラーで拒否する。service・handler のテストではこれを使う。`memory.Repo` は CRUD の 5 メソッドだけなので、追加のメソッドにはテストダブルを用意する（[extending.md](extending.md#service-の依存を増やす)）。
- スイート自体の正しさは `contracttest/suite_test.go` が、わざと壊した repository（昇順、満杯の最終ページに `NextCursor`、upsert する `Update` など）で失敗することを確かめて保証している。規則を足したら、そこに壊れた実装も足すこと。
- 契約テストの DB・テーブルは `make dev` のものと別（[postgres.md](postgres.md#契約テストの-db)、[dynamo.md](dynamo.md#repository)）。

## 実 DB で service を確かめる

`memory.Repo` はロックで直列化されているので、並行性で破れるルール（「最後の 1 席」、[書き込みスキュー](transactions.md#書き込みスキュー)、`40001` の再試行と投入の回数）は service の単体テストでは確かめられない。それを **service のメソッドそのもの**で確かめるテストは `internal/app/<r>_<話題>_contract_test.go`（build tag `contract`）に置く。

- `internal/app` は本物の repository を service に配線する層なので、両方を import できるのはここだけ（repository のテストは service を import できない）。repository の契約テストに service の処理を書き写さない（本体とずれる）。
- 今の準備は pg だけ。dynamo のリソースは `service.NoTx{}` で原子性が無いので、並行性のルールがあるなら pg を選ぶ。

**goroutine を一斉に走らせるだけのテストは何も証明しない。** 同時に放した goroutine が、ルールを破る順序（全員が読んでから誰かが書く）に並ぶことはまれで、守り（親の行への書き込み）を消しても通ってしまう。そこで `pgtest.Barrier` で順序を強制する：各トランザクションが判断に使う読み取りの後に 1 回だけ呼ぶ repository のメソッドを包み、最初の n 回の呼び出しを n 回そろうまで止める。

```go
//go:build contract

// heldBooks は Get（親の行の読み取り）の最初の n 回を、n 回そろうまで止める。
type heldBooks struct {
	service.BookRepository
	b *pgtest.Barrier
}

func (r heldBooks) Get(ctx context.Context, id uuid.UUID) (domain.Book, error) {
	book, err := r.BookRepository.Get(ctx, id)
	r.b.Wait(ctx) // エラーでも呼ぶ（呼ばないと他が時間切れまで待つ）
	return book, err
}

func TestBookService_LastCopy_Postgres(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Pool(t) // 契約テスト用の DB（作って migrate 済み、プロセスで共有）
	for _, table := range []string{"loans", "books"} {
		if err := pgtest.ResetTable(ctx, pool, table); err != nil { // id 列のあるテーブル
			t.Fatal(err)
		}
	}
	db := pg.NewDB(pool, slog.New(slog.DiscardHandler))
	books := pg.NewBookRepository(db)
	newSvc := func(books service.BookRepository) *service.BookService { // newServices と同じ組み立て。TxRunner は db
		return service.NewBookService(books, db, servicetest.NewClock().Now, servicetest.IDs(), pg.NewBookLendingRepository(db))
	}
	book, err := newSvc(books).Create(ctx, service.BookInput{Title: "t", Copies: 1}) // 準備は止めない service で
	if err != nil {
		t.Fatal(err)
	}

	const n = 8 // pgtest.MaxConns 以下（止まっているトランザクションは接続を 1 つずつ持つ）
	b := pgtest.NewBarrier(t, n)
	svc := newSvc(heldBooks{books, b})
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { _, errs[i] = svc.Lend(ctx, book.ID) })
	}
	wg.Wait()
	if !b.Met() {
		t.Error("barrier timed out: the transactions did not all read before writing")
	}
	// 結果を確かめる：成功 1・ErrNoCopyAvailable が n-1、貸出の行が 1 つ
}
```

- **`servicetest.IDs()`・`servicetest.NewClock()` は goroutine から同時に使ってよい**（`IDs` は原子的に数え、呼んだ順に `ID(1)`, `ID(2)`, … を返す。どの goroutine がどれを得るかは決まらない）。
- **`pgtest.Barrier`**（`internal/platform/pgtest/barrier.go`）：`NewBarrier(t, n)` の `Wait(ctx)` は、最初の n 回の呼び出しを n 回そろうまで止め、それ以降の呼び出しはすぐ返す。だから `40001` の後に `Run` がやり直した試行は 2 度目を待たない。`ctx` が終わっても返る。
  - 正しい実装でもデッドロックしない：Postgres の読み取りは行ロックを取らないので、読んだだけのトランザクションは他を止めず全員がバリアに着く（競合は解放後の書き込みで `40001` になり、`Run` が再試行する）。
  - 包んだメソッドより**前に**書く実装（先に親の行を更新する）では、ロックを持ったまま待つ 1 つに他が行ロックで止まってバリアに着かないが、最初の到着から `pgtest.BarrierTimeout`（3 秒）でバリアが開く（ロックで直列化された＝それも正しい）。そのとき `Met()` は false。
  - 包むのは、各トランザクションが**判断に使う読み取りの後に 1 回だけ**呼ぶメソッド（親の行の `Get`、`CountOverlapping` など）。別々のメソッドで競う 2 つの操作（ジョブと cron など）は、両方のメソッドを同じバリアで包む。
  - n は同時に持てる接続数（`pgtest.MaxConns`）以下。準備（行の作成）は包んでいない service で行う（準備の呼び出しも到着に数えられるため）。
  - 読んでから書く実装なら `b.Met()` が true であることも確かめる（偽ならバリアが順序を強制していない）。
- **守りを消すとテストが落ちることを 1 回確かめる（必須）。** 守り（親の行への `Update`、一意インデックスなど）を一時的に消してテストを走らせ、結果の検査（件数・最後の状態）で落ちることを見てから戻す。落ちなければ、そのテストはルールを確かめていない（バリアで包むメソッドが違う、検査が成功の有無しか見ていない、など）。
- DB は `pgtest.Pool(t)`（`internal/platform/pgtest`）。pg の契約テストと同じく `make dev` の DB ではなく `<dbname>_contracttest_<compose のプロジェクト名>` を使い（[postgres.md](postgres.md#契約テストの-db)）、無ければ作って migrate する。空にするのは `pgtest.ResetTable`。
- `make test-contract` が `./internal/repository/...` と `./internal/app/...` を `contract` タグで走らせる（データ競合を見つけるため `-race` 付き。パッケージは 1 つずつ（`-p 1`）なので、同じ DB の repository のテストと重ならない。`internal/app` の通常のテストも一緒に走る。1 つだけ走らせるなら `make test-contract RUN=<正規表現> PKG=./internal/app/`）。同じパッケージの中で同じテーブルを空にし合うので `t.Parallel()` は使わない。
- 並行のテストは「全部成功」より結果を確かめる：成功と拒否の数、最後の状態がどれか 1 つの要求のものであること、コミットごとに 1 回だけの副作用（`servicetest.Jobs` の `Enqueued`）。
  - バリアが無いと `40001` が実際に起きたかは環境で変わるので件数を期待しない（ログに出すだけにする）。
  - バリアで全員が読んでから同じ行に書かせたなら、再試行の数（`resolved by retrying` のログ）は決まる（n 件が 1 行に書けば n-1）。
- 見本：`docs/examples/internal/app/note_contract_test.go.txt`（[template.md](template.md#サンプルの見本)）。
<!-- sample -->
- サンプルの `internal/app/note_contract_test.go`：(1) 同じ note への同時の `NoteService.Update`：バリアで 8 件全部が読んでから書き、すべて成功し（7 件が `40001` の再試行で）、最後の note がどれか 1 つの要求のもので、`CreatedAt` が保たれ、ジョブの投入がコミットごとに 1 回。(2) `index_note`（`NoteService.Index`）と `cleanup`（`DeleteExpired`）が同じ note を同時に扱っても「note の無い index 行」が残らない（[jobs-cron.md](jobs-cron.md#index_note-と-cleanup-の競合)）：バリアが `Index` を note を読んだ後で、`cleanup` を note を消した後（コミット前）で止める。`Index` の守り（note の行を読んだまま書き直す）を消すと index 行が残ってこのテストが落ちる。
<!-- /sample -->
