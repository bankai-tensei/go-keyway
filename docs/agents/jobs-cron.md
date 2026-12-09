# ジョブと cron

ジョブ（SQS）・cron（EventBridge Scheduler）を足す・実装するときに読む。生成コマンドとフラグは [gen.md](gen.md#gen-job-と-gen-cron)。見本は `docs/examples/` の写し（[template.md](template.md#サンプルの見本)）。

## ジョブ（SQS）

1 つのジョブは次の 5 つのファイル・行で決まる。`go run ./tools/gen job <name> --service=<resource>` がまとめて作る（手で書かない）。

- 名前は snake_case、32 文字以内（`domain.ValidJobName`。キュー名 `go-keyway-<stage>-job-<name>-dlq` が SQS の 80 文字に収まるように）。
- Go の名前は `names.Go`（`index_note` → `IndexNote`、`sync_user_ids` → `SyncUserIds`。sqlc・oapi-codegen と同じ規則なので `ids` は `IDs` にならない）。

| 何を | どこに | 形 |
|---|---|---|
| ペイロード型 | `internal/domain/job_<name>.go` | `type <Name>Job struct{ NoteID uuid.UUID }`（JSON タグは snake_case、例 `json:"note_id"`）と `func (<Name>Job) JobName() string { return "<name>" }`（値レシーバ）。生成直後のフィールドは空 |
| ハンドラ | `internal/handler/job/<name>.go` | `func <Name>(svc *service.XService) func(context.Context, domain.<Name>Job) error`。受け取るのは呼ぶ service 1 つだけ（`--service`。`handler.Deps` 全体ではない。依存がシグネチャに見えるように）。service のメソッドを 1 つ呼んでエラーを返すだけ |
| テスト | `internal/app/job_<name>_test.go` | `TestJob_<Name>`：registry 経由で worker と同じように呼ぶ。生成直後はスタブのエラーを期待する |
| 登録 | `internal/app/jobs.go` の `registerJobs` | `job.Register(r, job.<Name>(s.XService))`（`// gen:insert:app-jobs` の直前） |
| キュー | `infra/stack.go` の `addQueues` | `k.addJob("<name>")`（`// gen:insert:infra-jobs` の直前） |

### ジョブを生成したら

**生成直後のハンドラはスタブ**で、`job.ErrNotImplemented` を返す（黙って成功しない。SQS では再配信の後 DLQ に入る）。テストの雛形はこのエラーを期待しているので、ハンドラを実装するとそのテストが落ちる。次の手順で実装と一緒にテストを書き換える（`gen job` も最後に同じ手順を表示する）。

1. `internal/domain/job_<name>.go` の `<Name>Job` に必要な ID を足す（`uuid.UUID`、snake_case の JSON タグ。`jobpayload` が検査）。
2. ジョブが呼ぶ service のメソッドを `internal/service/<resource>_<話題>.go` に書く（冪等に：ID から現在の状態を読み直す）。テストは `internal/service/<resource>_<話題>_test.go`。
3. ハンドラのスタブの `return` をそのメソッドの呼び出しに置き換える。
4. service から `TxRunner.Run` が戻った後で `s.jobs.Enqueue(ctx, domain.<Name>Job{...})` を呼ぶ（service に `JobEnqueuer` を注入する。`internal/app/api.go` の `newServices` で `jobs` を渡す。[extending.md](extending.md#service-の依存を増やす)）。
5. `internal/app/job_<name>_test.go` を、ジョブの効果を確かめるテストに書き換える（スタブのエラーを期待したままだと落ちる）。
6. 雛形の `TODO(gen job)` を消す。

- 順序はジョブを先に生成し、それを使う service のコードを後に書く（逆の順の扱いは [gen.md](gen.md#生成前から壊れていたツリー)）。
- **雛形の TODO の消し忘れは `make lint` が落とす**：`go run ./tools/gen check` が、ハンドラ（`internal/handler/<job|cron>/<name>.go`）がもう `ErrNotImplemented` を参照していないジョブ・cron の TODO（ペイロード・ハンドラ・テストのどれに残っていても）と、どの雛形のファイルでもない場所の TODO を、`internal/domain/job_x.go:7: TODO(gen job) left over: the handler … no longer returns job.ErrNotImplemented …` の形で報告する。スタブのままの雛形の TODO は報告しない（生成直後の雛形は `make lint` を通る）。
- 見本（サンプルのジョブ `index_note` の写し）：ペイロード `docs/examples/internal/domain/job_index_note.go.txt`、ハンドラ `docs/examples/internal/handler/job/index_note.go.txt`、service（コミット後の投入と冪等なジョブ）`docs/examples/internal/service/note_index.go.txt` とテスト `docs/examples/internal/service/note_index_test.go.txt`、テストダブル `docs/examples/internal/service/servicetest/note_index.go.txt`、HTTP 経由のテスト `docs/examples/internal/app/job_index_note_test.go.txt`。

### 投入

- service は注入された `service.JobEnqueuer` の `Enqueue(ctx, domain.<Name>Job{...})` を呼ぶ。**`TxRunner.Run` から戻った後に呼ぶ**（`Run` は `40001` でやり直すので、中で呼ぶと試行ごとに送られる。`txenqueue` が検査）。投入側の `request_id` はメッセージ属性で worker に渡り、ジョブのログにも同じ `request_id` が付く。
- 登録されていないジョブの `Enqueue` はエラーになる（どちらのモードでも）。
- **コミット後の投入が失敗したら**（outbox は無い）：エラーを返すか ERROR でログに出して成功にするかをジョブごとに決める（`docs/decisions/0003-enqueue-after-commit.md`。機械は検査しない）。コミット済みの `POST` に 500 を返すと、クライアントの再試行で重複する。`_ = x.Enqueue(...)` でエラーを捨てるのは `txenqueue` が拒否する。
<!-- sample -->
- サンプルの `index_note` では**呼び出し元にエラーを返さず**、`job not enqueued after commit` を ERROR で `job`・`note_id` 付きでログに出す。API クライアントには書き込み成功（201/200/204）が返り、note 本体は正しいが、派生データ（`note_index` の行）が次の書き込みか手動の再実行（`go run ./cmd/worker index_note '{"note_id":"<id>"}'`）まで欠ける・古いままになる。500 を返すと、コミット済みの `POST` をクライアントが再試行して note が重複するため。取り戻せない副作用のジョブでは別の判断が要る（`docs/decisions/0003-enqueue-after-commit.md`）。
<!-- /sample -->

### ペイロードとハンドラの規則

- **ペイロードは ID だけ**（`uuid.UUID` のフィールドに snake_case の JSON タグ。`jobpayload` が検査）。ハンドラが最新の状態を読み直す。
- **ペイロードのフィールドは足すだけにする**（デプロイ前に積まれたメッセージがデプロイ後も読めるように）。形は `jobpayload` が検査するが、フィールドの削除・改名は検査しない。
- **ハンドラは冪等に書く**。配信は少なくとも 1 回。エラーか panic を返すとそのメッセージだけ再配信され（部分バッチ失敗）、5 回失敗すると DLQ（`go-keyway-<stage>-job-<name>-dlq`、14 日保持）に移る。未知のジョブ名（`job.ErrUnknownJob`）・デコードできない本文（`job.ErrBadPayload`）も同じ扱いで、DLQ で中身を確認できる。
- **登録とキューの一致はテストで検査する**：`internal/app` の `TestJobsMatchInfra` が `registerJobs` のジョブと `infra/stack.go` の `k.addJob` の名前を比べる。

### 経路と実行モード

- 経路：service → `JobEnqueuer` → SQS（`jobqueue.SQS`、本文＝JSON、属性 `job`・`request_id`）→ worker Lambda → `lambdaevent.SQSHandler`（レコードごとに `job` 属性で振り分け、失敗したレコードだけ `BatchItemFailures`）→ `(*job.Registry).Dispatch`（型付きデコード）→ ハンドラ。
- **`JOB_MODE=inline`（ローカルの既定）**：`lambdaevent.InlineEnqueuer` が SQS と同じレコードを組み立て、同じ `SQSHandler` と `Dispatch` に**同期的に**通す（`Enqueue` はジョブが終わってから戻る）。compose に SQS は無い。
  - ジョブは `context.WithoutCancel(ctx)` で動くので、リクエストの終了で止まらず `request_id` は引き継ぐ。
  - **ジョブが失敗しても `Enqueue` はエラーを返さない**（投入した HTTP リクエストは成功する。SQS と同じ）。代わりに `job failed` と `inline job failed` を ERROR で出す。再試行はしない。
- 1 つのジョブを手で流すときは `go run ./cmd/worker <job> '<json>'`。
- 組み立ての順序（循環の解き方）：空の `job.Registry` → enqueuer（呼ばれたときに registry を引く）→ service → ジョブハンドラを登録 → 検査（`internal/app/core.go` の `newCore`）。`sqs` モードでは、登録された全ジョブのキュー URL が組み立てられることを起動時に検査する。

### worker の同時実行と締め切り

- **締め切りの予備時間**（`lambdaevent.DeadlineReserve`、10 秒）：各レコードは「呼び出しの締め切り − 予備」を締め切りにした context で動く。残りが予備を切ったら次のレコードを始めず（`job not attempted: invocation is out of time`、失敗として再配信）、ctx を無視して終わらないハンドラは締め切り − 予備/2 で見捨てて失敗にする。こうして Lambda に殺される前に `BatchItemFailures` を返し、成功したレコードまで再配信されるのを防ぐ。cron（`SchedulerHandler`）も同じ予備を取り、時間切れは `cron failed` の ERROR になる。
- worker の同時実行は**キューごとに** `jobMaxConcurrency`（5、`infra/stack.go`）まで。1 インスタンスが最大 `DB_MAX_CONNS`（既定 2）の DB 接続を持つので、ジョブ全体で最大 5 × 2 × キュー数の接続になる。

<!-- sample -->
### サンプルのジョブ `index_note`

手書きの原本。雛形のコミット `4b2888f` が `gen job index_note --service=note` の出力と一致することを `go run ./tools/gen/roundtrip index_note` が確かめる（[template.md](template.md#往復検査)）。

- `NoteService` の `Create`・`Update`・`Delete` がコミット後に `IndexNoteJob{NoteID}` を投入し（`internal/service/note_index.go` の `enqueueIndex`）、ジョブ（`NoteService.Index`）が**現在の** note から派生データ 1 行（`note_index` テーブル：単語数と索引時刻）を計算し直す。note が無ければ行を消す。
- payload を信用せず毎回読み直すので、重複・遅延・順序の入れ替わり・削除済みの note のどれでも同じ結果に収束する（冪等）。新しいジョブも「ID を受け取り、現在の状態から計算し直す」形にする。
- テスト：`internal/service/note_index_test.go`（投入がトランザクションの後で 1 回だけ、再試行されても 1 回、失敗した書き込みは投入しない）、`internal/app/job_index_note_test.go`（`POST /notes` → inline で実行 → 行ができ、ジョブのログに応答の `X-Request-Id` と同じ `request_id` が付く）。
<!-- /sample -->

## cron（EventBridge Scheduler）

1 つの cron は次の 4 つのファイル・行で決まる。`go run ./tools/gen cron <name> --schedule "rate(1 hour)" --service=<resource>` がまとめて作る（手で書かない）。名前の規則はジョブと同じ（snake_case、32 文字以内。スケジュール名 `go-keyway-<stage>-cron-<name>` が 64 文字に収まるように）。

| 何を | どこに | 形 |
|---|---|---|
| ハンドラ | `internal/handler/cron/<name>.go` | `func <Name>(svc *service.XService) cron.Handler`（`func(ctx, cron.Event) error`）。受け取るのは呼ぶ service 1 つだけ（`--service`） |
| テスト | `internal/app/cron_<name>_test.go` | `TestCron_<Name>`：registry 経由で cmd/cron と同じように呼ぶ。生成直後はスタブのエラーを期待する |
| 登録 | `internal/app/cron.go` の `registerCrons` | `r.Register("<name>", cron.<Name>(s.XService))`（`// gen:insert:app-crons` の直前） |
| スケジュール | `infra/stack.go` の `addSchedules` | `k.addCron("<name>", "rate(1 hour)")`（`// gen:insert:infra-crons` の直前。`rate(...)` か `cron(...)`、UTC。`at(...)` は無い。[書式](gen.md#スケジュールの書式)） |

### cron を生成したら

**生成直後のハンドラはスタブ**で、`cron.ErrNotImplemented` を返す（黙って何もしないで成功しない）。テストの雛形はこのエラーを期待しているので、実装と一緒に書き換える。

1. cron が呼ぶ service のメソッドを `internal/service/<resource>_<話題>.go` に書く（`ev.ScheduledTime` を受け取り、冪等に。大量の削除・更新は下の「大量削除・更新の型」）。テストも同じ名前の `_test.go` に。
2. ハンドラのスタブの `return` をその呼び出しに置き換える。
3. `internal/app/cron_<name>_test.go` を cron の効果を確かめるテストに書き換える。
4. 雛形の `TODO(gen cron)` を消す（消し忘れは上の「ジョブを生成したら」と同じく `make lint` が落とす）。

スケジュールを変えるときは `infra/stack.go` の `k.addCron` の行を直す。

### cron の規則

- Lambda に届くのはスケジュールのターゲットの `Input` そのもので、`k.addCron` は常に `{"cron":"<name>","scheduled_time":"<aws.scheduler.scheduled-time>"}` を設定する。`lambdaevent.SchedulerHandler` がこれを `cron.Event{Name, ScheduledTime}` にする（未知のフィールドはエラー、`scheduled_time` を省いた手動起動は現在時刻）。
- **締め切りなどの計算は `ev.ScheduledTime` から行う**（再試行されても同じ範囲を処理するように）。handler の `time.Now` は forbidigo が禁止するが、service のメソッドが注入した `Clock` で「今」を読むことは止められない（機械は検査しない）。
- **cron のハンドラは冪等に書く**（同じ回が 2 回以上動くことがある）。再試行は 2 段：
  - Scheduler は cron 関数を**非同期**で呼ぶ。Scheduler の再試行（3 回・1 時間以内、`cronSchedulerRetryAttempts`）は**配送**（Invoke の呼び出しが絞られた・失敗した）だけを対象にする。配送できなかったイベントは cron DLQ（`go-keyway-<stage>-cron-dlq`、14 日保持、出力 `CronDLQUrl`）へ。
  - ハンドラが**失敗**した（エラー・タイムアウト）回は Lambda の非同期呼び出しの再試行で、さらに最大 2 回（`cronLambdaRetryAttempts`、最大 1 時間）動く。それでも失敗した回も cron DLQ へ。失敗のたびに `cron failed` が ERROR で出る。
  - cron DLQ は誰も読まない。メッセージがあれば 1 回分が失われたということなので、原因を直し、次の回に追いつかせる（`ScheduledTime` から計算する形ならそれで足りる）か `go run ./cmd/cron <name>` 相当を手で 1 回動かす。
- `TestCronsMatchInfra` が `registerCrons` と `k.addCron` の名前の一致を検査する。
- ローカル：`go run ./cmd/cron <name>` がその cron を今すぐ 1 回実行する。

### 大量削除・更新の型

新しい cron はこの形にする（バッチに分けることは実行時のデータ量の問題なので、機械は検査しない）。

- 1 バッチ＝1 トランザクション（`TxRunner.Run`）で、関連する行を含めて DSQL の 3,000 行の上限の内側（例：本体 500 件＋派生の行で最大 1,000 行）。`40001` は `Run` が再試行する。条件に合う行だけを毎回選び直す（`ev.ScheduledTime` から決めた締め切りより前を古い順に）ので、何度・同時に実行しても安全（冪等）。
- 時間の予算（cron Lambda のタイムアウト 5 分の内側。例 2 分）を注入された `Clock` で測り、使い切ったらバッチの間で止めて WARN `work_remains=true` を出し、**成功で返す**（次の回が続ける）。
- 1 回ごとに締め切り・件数・バッチ数・`work_remains` を 1 行のログに出す。途中のバッチが失敗したら進捗を含むエラーを返す（Lambda が再試行する）。
- 条件に使う列にはインデックスを別のマイグレーションで張る（通常の `CREATE INDEX IF NOT EXISTS` で書き、DSQL ではドライバが `ASYNC` に書き換える）。
- バッチ削除の SQL は同じテーブルのサブクエリに別名を付ける（[postgres.md](postgres.md#クエリを足す)）。
- 見本（サンプルの cron `cleanup` の写し）：service `docs/examples/internal/service/note_cleanup.go.txt` とテスト `docs/examples/internal/service/note_cleanup_test.go.txt`（複数バッチ、予算で止まって次回が続ける、締め切りの境界、再試行・失敗）、バッチ削除の SQL `docs/examples/db/queries/note_index.sql.txt`、repository `docs/examples/internal/repository/pg/note_index.go.txt` と契約テスト `docs/examples/internal/repository/pg/note_index_contract_test.go.txt`、インデックス `docs/examples/db/migrations/000003_create_notes_created_at_idx.up.sql.txt`、ハンドラ `docs/examples/internal/handler/cron/cleanup.go.txt`、テスト `docs/examples/internal/app/cron_cleanup_test.go.txt`。

<!-- sample -->
### サンプルの cron `cleanup`

手書きの原本、`rate(1 hour)`。雛形のコミット `d50e216` が `gen cron cleanup --schedule "rate(1 hour)" --service=note` の出力と一致することを `go run ./tools/gen/roundtrip cleanup` が確かめる。

- `NoteService.DeleteExpired(ctx, ev.ScheduledTime)`（`internal/service/note_cleanup.go`）が、`created_at < ScheduledTime − NOTES_RETENTION`（ちょうど締め切りの note は残す）の note を `note_index` の行ごと消す。
- **`NOTES_RETENTION`（`config.Services.NotesRetention`）の既定は `0` で、何も消さない**（API の利用者が持っていると思っているデータを黙って消さないため。OpenAPI の `info.description` に明記）。それ以外は Go の duration で `24h` 以上（例 `720h`＝30 日）。
- 上の「大量削除・更新の型」をこう実装している：
  - 1 バッチ＝1 トランザクションで note 500 件＋その index 行（最大 1,000 行）。締め切りより前の行だけを古い順に選び直す。
  - 時間の予算 `NoteCleanupBudget`（2 分）を注入された `Clock` で測り、使い切ったらバッチの間で止めて WARN `work_remains=true` を出し、成功で返す。
  - 1 回ごとに `notes cleanup done` を `cutoff`・`deleted`・`batches`・`work_remains` 付きで出す。途中のバッチが失敗したら進捗を含むエラーを返す。
  - 条件に使う列のインデックスは `000003_create_notes_created_at_idx`。
- テスト：`internal/service/note_cleanup_test.go`（複数バッチ、予算で止まって次回が続ける、締め切りの境界、`0` で無効、再試行・失敗）、`internal/repository/pg/note_index_contract_test.go`（上限件数・条件・2 回目は 0 件・並行実行）、`internal/app/cron_cleanup_test.go`。

### index_note と cleanup の競合

[書き込みスキュー](transactions.md#書き込みスキュー)の例。ルールは「note の無い `note_index` の行を残さない」。

- `index_note` のトランザクションが note を読んだ直後に、`cleanup` がその note（と、その時点ではまだ無い index 行）を消してコミットし、続いて `index_note` が index 行を upsert してコミットすると、note の無い行が 1 つ残る。2 つが別々の行に書く（片方は `notes` の行を消し、もう片方は `note_index` の行を書く）ので、そのままでは `40001` にならない。
- そこで `NoteService.Index` は index 行を書く前に **note の行を読んだまま `Update` で書き直す**（[親の行にワークフロー用のカラムが無いとき](transactions.md#親の行にワークフロー用のカラムが無いとき)）。両者が note の行に書くので後の方が `40001` になり、`Run` の再試行が相手の結果を読む（`Index` なら note が無いので index 行を消す、`cleanup` なら note と index 行を両方消す）。
- 代償は `index_note` 1 回につき note の行への書き込みが 1 つ増えることと、同じ note への同時の `PUT` と競合する（後の方が再試行されるだけ）こと。
- Postgres では `internal/app/note_contract_test.go` の `TestNoteService_IndexVersusCleanup_Postgres` が確かめる（守りを消すと index 行が残って落ちる）。DSQL の楽観的並行制御で同じく競合になることは未検証。
- 外部キーの `ON DELETE CASCADE` は DSQL に無いので使えない。別の解として `cleanup` の最後に「note の無い index 行」を消すバッチ（`NOT EXISTS` の反結合）を足す方法もある。
<!-- /sample -->
