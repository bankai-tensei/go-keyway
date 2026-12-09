# トランザクションと再試行（pg）

複数の repository 呼び出しをまとめる、業務ルール（件数の上限・「1 つだけ」）を並行実行の下で守る、repository のメソッドを書くときに読む。実装は `internal/repository/pg/tx.go`。DSQL の制約は [postgres.md](postgres.md#aurora-dsql-のルール)、並行性のテストは [testing.md](testing.md#実-db-で-service-を確かめる)。

## TxRunner.Run

- 複数の repository 呼び出しを 1 トランザクションにしたいときは、service が受け取った `TxRunner` の `Run(ctx, func(ctx) error)` を使い、**クロージャに渡された `ctx` で** repository を呼ぶ（外側の `ctx` を使うと `txctx` が報告する）。
- 実装は `pg.DB.Run`（全方言で REPEATABLE READ）。`Run` の中の `Run` は外側のトランザクションに合流する。
- dynamo のリソースには `service.NoTx{}`（原子性なし）が渡る。service のコードは同じ。
- `40001`（DSQL の楽観的競合、ローカル Postgres の REPEATABLE READ 競合）が起きると、`Run` はロールバックして**クロージャを最初からやり直す**（指数バックオフ＋ジッタ、回数上限あり、context のキャンセルで止まる）。
  - だから**再試行される処理（`Run` に渡す関数、repository のメソッド）は冪等に書く**。
  - クロージャの中で外部への副作用（メール、`Enqueue`、外部 API）を起こさない。`Run` から戻った後に行う（`Enqueue` は `txenqueue` が検査）。

### 再試行のログ

`pgretry.DoLogged` が出す（1 回目で成功した操作は何も出さない）。属性は `op`（`transaction` か `notes.get` などの操作名）と `attempts`。

| レベル・メッセージ | 意味 |
|---|---|
| INFO `serialization conflict (SQLSTATE 40001) resolved by retrying` | 再試行の末に成功 |
| INFO `retried after a serialization conflict (SQLSTATE 40001), then refused for a business reason` | 再試行の後、業務上の拒否（`domain.ErrNotFound`・`ErrConflict`（`NewConflict` の理由を含む）・`ErrInvalidArgument`・`ErrInvalidCursor`。満席で 409 など）で終わった（`error` 付き）。競合の負け側が勝った側の書き込みを読んで断るのは正常なので WARN にしない |
| WARN `retried after a serialization conflict (SQLSTATE 40001), then failed` | 再試行の後、それ以外の理由で失敗（`error` 付き） |
| ERROR `serialization conflict (SQLSTATE 40001): retries exhausted` | 上限まで `40001`（`error` 付き。応答は 500） |

## repository のメソッド

- **必ず `r.db.do` / `r.db.doAffecting` を通す**。プール（`*pgxpool.Pool`）を直接触らない（`tx.go` 以外での pool・`pgx.Tx` の使用は `pgaccess` が報告する）。context にトランザクションがあればそれを使い（再試行は外側の `Run` の役目）、無ければプール上で 1 文ずつ `40001` を再試行する。
- エラーの変換は `tx.go` の `mapError` 1 か所だけ：`23505`（一意制約違反）→ `domain.ErrConflict`、行が無い（`pgx.ErrNoRows`、`doAffecting` で影響 0 行）→ `domain.ErrNotFound`。**`40001` は `ErrConflict` ではない**（再試行で吸収し、上限に達したときだけそのまま返る → 500）。
- 1 トランザクション 3,000 行まで（DSQL）。大量の更新・削除は 1,000 行ずつのバッチに分ける（形は [jobs-cron.md](jobs-cron.md#大量削除更新の型)）。
- `SELECT ... FOR UPDATE` は DSQL ではロックを取らないので、排他を前提にしたロジックを書かない（競合は `40001` で検出される）。

## 書き込みスキュー

- `40001` になるのは 2 つのトランザクションが**同じ行に書いた**ときだけ。複数の行を読んで判断し、**別々の行に書く**トランザクションは両方コミットされ、どちらも確かめたはずのルールが破れる。REPEATABLE READ（ローカル・Neon）でも DSQL の楽観的並行制御でも同じ。
- **読んだ行の集合に関するルール（件数の上限、「1 つだけ」、合計）を守るトランザクションは、両者が共有する 1 行（ふつうは親の行）にも書く。**
  - 例：「本 1 冊の貸出は 1 件まで」を、貸出の件数を数えてから `loans` に `INSERT` するだけで守ると、同時の 2 件が両方 0 件を読んで両方入る。同じトランザクションで親の行も更新する（`UPDATE books SET version = version + 1 WHERE id = $1`）と、後から書いた方が `40001` になり、`Run` の再試行が 1 件目を読んで断る。
  - 一意にできるルールなら一意インデックス（`23505` → `domain.ErrConflict`）の方が単純（[extending.md](extending.md#一意性組を-1-つに)）。
- `internal/repository/pg/writeskew_contract_test.go` が、親に書かないと 2 件入り、書くと 1 件になることを示す（異常と対策を示すだけで、アプリのコードは検査しない）。
- どの行の集合にルールがあるかは型から分からないので、機械は検査しない。並行性のテストで確かめる（[testing.md](testing.md#実-db-で-service-を確かめる)）。

### 親の行にワークフロー用のカラムが無いとき

同じトランザクションで親の行を生成された repository の `Get` で読み、**読んだ値のまま `Update` で書き直してよい**（`version` などのカラムを足す必要はない）。

```go
err := s.tx.Run(ctx, func(ctx context.Context) error {
	book, err := s.repo.Get(ctx, bookID) // 親の行
	if err != nil {
		return err
	}
	n, err := s.lending.CountOpenLoans(ctx, bookID) // 判断に使う行の集合
	if err != nil {
		return err
	}
	if n >= book.Copies {
		return fmt.Errorf("lend book %s: %w", bookID, ErrNoCopyAvailable)
	}
	if err := s.repo.Update(ctx, book); err != nil { // 同じ値で書き直す＝親の行に書く
		return err
	}
	return s.lending.CreateLoan(ctx, loan)
})
```

- **効く理由**：Postgres は値が変わらない `UPDATE` も省略せず新しい行バージョンを書くので、REPEATABLE READ で同じ親の行に同時に書いた後の方が `40001` になり、`version` を増やすのと同じに働く（`writeskew_contract_test.go` の `TestWriteSkewFixedByRewritingTheParentUnchanged` が、読んだ値をそのまま書き戻すだけで子が 1 件になることを Postgres で示す）。Aurora DSQL の楽観的並行制御も書いた行で競合を検出し、値が変わったかは見ない（DSQL 上では未検証、`docs/decisions/0001-verified-facts.md`）。
- `UpdatedAt` も読んだ値のまま渡せば、応答の `updated_at` はワークフローで動かない。
- **効かないもの**：親の行を読むだけ（`SELECT`）、条件に合う行の無い `UPDATE`（0 行の更新は何も書かない。生成された `Update` なら `domain.ErrNotFound` になる）、トランザクションの外での書き込み（`Run` に渡された `ctx` を使う、`txctx`）。
- 副作用：親の行への通常の更新（`PUT /books/{id}`）とも競合するが、後の方が `40001` で再試行されるだけで結果は正しい。
<!-- sample -->
- サンプルで書き込みスキューの形をしているのは `index_note` と `cleanup` の競合で、`NoteService.Index` が note の行を読んだまま書き直して防いでいる（[jobs-cron.md](jobs-cron.md#index_note-と-cleanup-の競合)）。`internal/app/note_contract_test.go` の `TestNoteService_IndexVersusCleanup_Postgres` が `pgtest.Barrier` で順序を強制して確かめる。`NoteService.Update` は読んだ行そのものに書くので該当しない。
<!-- /sample -->
