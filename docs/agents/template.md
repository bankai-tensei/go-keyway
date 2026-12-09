# テンプレートの保守（モジュールパス・サンプル・見本・往復検査・make test-gen）

テンプレートから自分のアプリを始める（モジュールパスを変える、サンプルを消す）、サンプルの写し（`docs/examples`）を見る、`tools/gen` のテンプレート・サンプルを触るときに読む。

## モジュールパスを変える

```sh
go run ./tools/gen rename-module example.com/you/yourapp --dry-run   # 書き換えるファイルと実行するコマンドを表示し、何も書かない
go run ./tools/gen rename-module example.com/you/yourapp
```

テンプレートから自分のアプリを始めるときに 1 回だけ実行する（`git grep | sed` で置き換えない：整形・`samples.sum`・GitHub の URL が壊れる）。`go.mod` のモジュールパスを新しいパスに置き換える。実装は `tools/gen/internal/modrename`。

- **書き換えるもの**：git が見るファイル（追跡しているものと、無視されていない未追跡のもの）の中で、モジュールパスが 1 つのパスとして現れる所すべて。`go.mod`・`infra/go.mod`・`tools/tools.mod` の `module` 行（と `require`・`replace` にあれば）、import、`tools/gen` のテンプレート、`.golangci.yml`（depguard・goimports の local-prefixes）、Go の文字列定数（`gofile.LocalPrefix`、lint-selftest の `module` など）、文書。パスに含むファイルは移す。前後がパスの文字に続くもの（`…/go-keyway2` など）は別物として残す。Go のファイルは書き換えた後に gofmt する（長さの変わったパスで揃えが変わるため）。
- **サンプルの検査値**：`samples.sum` のうちテンプレートのままのサンプルの SHA-256 と、`docs/examples` の写しを、書き換えた後の中身に合わせて作り直す（手を加えたサンプルの値はそのまま。`gen remove-samples` は引き続きそれを断る）。だから `gen remove-samples` と `gen rename-module` はどちらの順でも動く。
- **GitHub の URL**（`://` の直後のモジュールパス：README のバッジ、`SECURITY.md`、`.github/ISSUE_TEMPLATE/config.yml`）：新しいパスが `github.com/<owner>/<repo>` のちょうど 3 要素のときだけ書き換える（そのときだけ、テンプレートから作ったリポジトリの URL がそのパスと一致する）。それ以外（独自ドメイン、`/v2` 付き、GitHub 以外）は URL の行き先を決められないので、テンプレートのリポジトリを指したまま残し、ファイルと行の一覧を表示する。自分のリポジトリに合わせて直すか消す。
- **変えないもの**：アプリの名前としての `go-keyway`（`infra/stack.go` の `AppName`＝スタック名と AWS の物理名の接頭辞、`config.DefaultTablePrefix`、`.env.example` の `COMPOSE_PROJECT_NAME`）はモジュールパスではないので残る。変えるなら手で（[runtime.md「設定（環境変数）」](runtime.md#設定環境変数)。デプロイ済みの stage では物理名が変わる）。
- その後 `make generate`・`go build ./...`・`go vet -tags contract ./internal/...`・`go -C infra vet ./...` を実行し、失敗したら全部を元に戻す（`gen resource` と同じ）。最後に次にやること（コミット、`.env`、`make ci`）を表示する。
- **断る場合**（何も書かず終了コード 1、理由を全部表示）：新しいパスが `golang.org/x/mod/module.CheckPath` を通らない（最初の要素に `.` を含む小文字のドメインが要る。`myapp` のようなパスは goimports が標準ライブラリと同じグループに入れる）、依存モジュールの前方一致になる（`github.com/aws` は `github.com/aws/aws-sdk-go-v2` を自分のパッケージとして扱わせる）か依存モジュールの下にある、移す先のファイルがもうある、書き換える前のツリーが `go build ./...` を通らない。すでにそのパスなら「nothing to do」と表示して終了コード 0。
- **コミットしてから実行する**：失敗すれば元に戻るが、成功した書き換えを取り消すのは `git checkout` になる。

### rename-module の検査

- `make test-rename-module`（`make ci` に含まれる。`tools/gen/testgen/renamemodule.go`）が一時コピーで確かめる：不正なパスを断ること、`--dry-run` が何も書かないこと、`example.com/acme/myapp` への書き換えの後に古いパスが URL 以外（ファイルの中身とパス）に残らず 3 つの `go.mod` が新しいパスになっていること、2 回目が何もしないこと。コミットして `make generate`（差分なし）・`make lint`・`make lint-selftest`（depguard のルールが新しいパスでも効くこと）・`make test`。続けて `gen remove-samples`（書き換えたサンプルをテンプレートのままと認めること）、サンプルの無いツリーでもう一度 `gen rename-module`、`make lint`・`make test`。
- `make test-contract` は走らせない（DB を使うコードはモジュールパスに依存しない。契約テストのコンパイルは `gen rename-module` の中の `go vet -tags contract` と `make lint` の keywaylint が確かめる）。
- テンプレートそのものでだけ走る：モジュールパスが変わったツリー、サンプルを消したツリーでは理由を表示して飛ばす。
- 解析器のテストデータ（`tools/lint/*/testdata/src`）はモジュールパスに依存しない `example.com/app` の下に置く（解析器はパッケージをパスの末尾で見るので、名前は何でもよい。[lint.md](lint.md#カスタム-analyzer)）。本物のモジュールパスの名前のディレクトリを作らない。

## サンプルを消す

```sh
go run ./tools/gen remove-samples --dry-run   # 消す・直すファイルと実行するコマンドを表示し、何も書かない
go run ./tools/gen remove-samples
```

テンプレートから自分のアプリを始めるときに 1 回だけ実行する。サンプル（リソース `notes`（pg）・`bookmarks`（dynamo）、ジョブ `index_note`、cron `cleanup`）を消し、リソース・ジョブ・cron が 1 つも無いアプリにする。何を消し・直すかは `tools/gen/internal/samples/manifest.go` の一覧だけで決まる（名前から推測しない）。

- **消すもの**：サンプル自身のファイル（`Files`：マイグレーション `000001`〜`000003`、`db/queries/notes.sql`・`note_index.sql`、`db/dynamo/bookmarks.yaml`、domain・service・handler・repository・契約テスト・HTTP テスト・実 DB の service テスト（`app/note_contract_test.go`）・`servicetest/note.go`・`servicetest/bookmark.go`・`servicetest/note_index.go`・`config/notes_retention.go`・`infra/bookmarks_table_test.go`）と、サンプルがあるときだけ意味を持つテンプレート自身のツール（`TemplateOnly`：`tools/gen/roundtrip`、`resource_test.go`、`jobcron_test.go`）。
- **直すもの**：配線の行（`server.go`・`api.go`・`jobs.go`・`cron.go`・`infra/stack.go`・`config/services.go`）、`api/openapi.yaml` のパス・スキーマと `info.description` の保持期間の段落、`.env.example` の `NOTES_RETENTION`、`tools/lint/selftest/main.go`（サンプルの応答型を `GetHealthz` のものに）、文書（`samples.Docs`：`README.md` と `docs/agents/` のいくつか）の `<!-- sample -->`〜`<!-- /sample -->` の部分。`db/migrations/.gitkeep` を作る（`db/embed.go` が空のディレクトリを埋め込めないため）。
- その後 `make generate`・`go build ./...`・`go vet -tags contract ./...`・`go -C infra vet ./...`・`go run ./tools/gen check` を実行し、失敗したら全部を元に戻す（`gen resource` と同じ）。
- **断る場合**（何も書かず終了コード 1、理由を全部表示）：サンプルのファイルがテンプレートのままでない（`samples.sum` の SHA-256 と違う＝誰かの作業）、一部だけ消えている、配線や文書の行がテンプレートと違う。`git checkout` で戻すか、自分のものとして残すならその部分を手で消す。もう消えているときは「already removed」と表示して終了コード 0。
- **消した後**：`make ci` がそのまま通る。最初の `gen resource` のマイグレーションは `000001` から。`go run ./tools/gen/roundtrip` は無くなる（比べるサンプルが無い）。`make test-remove-samples`・`make test-rename-module` と `go test ./tools/gen/internal/samples` は「サンプルが無い」と表示して飛ばし、`make test-gen` はサンプルの service を使うジョブ・cron だけを飛ばす。リソースが 1 つも無い間、汎用の HTTP テストの一部（`internal/app/api_test.go` のパスを使うもの）は飛ばす。
- この文書群で notes・bookmarks を使った例（命名規約の表など）は、生成器が作るものの例として消さずに残る。サンプルのファイルそのものについての文は `<!-- sample -->` の中に書く（消した後も外の文が正しいままになるように）。
- **`docs/examples` は消さない。** サンプルの主なファイルの写しで、消した後もジョブ・cron・テストダブル・並行性のテストの書き方を読める（下の「サンプルの見本」）。文書と生成器のメッセージがサンプルのファイルを見本として挙げるときは、この写しのパスで書く。

### remove-samples の検査

- `make test-remove-samples`（`make ci` に含まれる。`tools/gen/testgen/removesamples.go`）が一時コピーで確かめる：
  - `--dry-run` が何も書かないこと、変更したサンプルを断ること、実行と 2 回目（何もしない）。
  - OpenAPI のパス・`handler.Deps` の service・ジョブと cron の登録・キューとスケジュール・マイグレーション・クエリ・DynamoDB 宣言が 1 つも残らないこと（一覧に入れ忘れたサンプルはここで落ちる）。
  - リソースが無い状態で `make generate`（差分なし）・`make lint`・`make lint-selftest`・`make test`（infra を含む）・`make test-contract`・`make synth`。
  - 続けて pg と dynamo のリソース（マイグレーションが `000001`。dynamo のものは pg のものを `:ref=` で指す）・ジョブ・cron を生成して `make ci` が通ること。
- `go test ./tools/gen/internal/samples` は、サンプルらしい名前のファイルが一覧に無いこと、消した後にサンプルへの参照が残らないこと、断る場合を検査する（テンプレートそのものでだけ走る：サンプル以外のリソース・ジョブ・cron の配線があるツリーでは理由を表示して飛ばす。そこではサンプルの名前を使うコードはアプリ自身のもの）。
- サンプルを変えたら `go test ./tools/gen/internal/samples -run TestSum -update` で `samples.sum` と `docs/examples` の写しを作り直す。

## サンプルの見本

`docs/examples/<元のパス>.txt` は、サンプルのファイルの写し（先頭に元のパスを書いたコメントを足しただけ）。手で編集しない。

- `.txt` なので go・gofmt・golangci-lint・`nolintguard`・`gen check`・sqlc のどれも読まない（コンパイルされない。import や型は書かれた時点のテンプレートのもの）。
- サンプルがある間は `go test ./tools/gen/internal/samples`（`TestExamples`、`make test` に含まれる）が元のファイルと一致することを確かめ、ずれたら `go test ./tools/gen/internal/samples -run TestSum -update` で作り直すよう表示する。写しの一覧は `tools/gen/internal/samples/examples.go` の `Examples`。
- 文書・`tools/` が挙げる `docs/examples/…` のパスが実在することも同じテスト（`TestExampleReferencesExist`、サンプルを消した後も走る）が確かめる。

| 見本 | 写し（`docs/examples/` の下） |
|---|---|
| ジョブのペイロード・実装したハンドラ | `internal/domain/job_index_note.go.txt`、`internal/handler/job/index_note.go.txt` |
| service の依存を増やす（`JobEnqueuer`・手書きの repository・設定・ロガー）、コミット後の投入 | `internal/service/note.go.txt`、`internal/service/note_index.go.txt` |
| 冪等なジョブと投入のテスト（トランザクションの後で 1 回、再試行されても 1 回） | `internal/service/note_index_test.go.txt`、`internal/app/job_index_note_test.go.txt` |
| 手書きの repository interface のテストダブル（map） | `internal/service/servicetest/note_index.go.txt` |
| 手書きのクエリ・repository・その契約テスト（upsert、バッチ削除） | `db/queries/note_index.sql.txt`、`db/migrations/000002_create_note_index.up.sql.txt`、`internal/repository/pg/note_index.go.txt`、`internal/repository/pg/note_index_contract_test.go.txt` |
| cron の大量削除の型（バッチ・時間の予算・ログ）とそのテスト | `internal/service/note_cleanup.go.txt`、`internal/service/note_cleanup_test.go.txt`、`internal/handler/cron/cleanup.go.txt`、`internal/app/cron_cleanup_test.go.txt`、`db/migrations/000003_create_notes_created_at_idx.up.sql.txt` |
| 実 DB で service を確かめる並行性のテスト（[testing.md](testing.md#実-db-で-service-を確かめる)） | `internal/app/note_contract_test.go.txt` |

写しを使うときは、名前（`note`・`Note`・`notes`）を自分のリソースに置き換えて、[リソースの手書きの拡張](extending.md#リソースの手書きの拡張)の名前のファイルに書く。

<!-- sample -->
## 往復検査

手書きのサンプルとテンプレートの出力が一致することを確かめる。

```sh
go run ./tools/gen/roundtrip                     # notes、bookmarks、index_note、cleanup
go run ./tools/gen/roundtrip bookmarks cleanup   # 一部だけ。-keep で作業コピーを残す
go run ./tools/gen/roundtrip -update notes       # notes の今の差分を「文書化したずれ」として記録する
```

リポジトリ自体は変更しない（`-update` の `testdata/` を除く）。CI では走らせない（テンプレート・サンプル・`NoteService` を触ったら手で走らせる）。

- **リソース（`notes`・`bookmarks`）**：作業ツリーを一時ディレクトリに 2 つコピーし（a はそのまま、b は作り直す側）、両方からサンプルの**ジョブ・cron**（`jobcron.Owned`：ハンドラがその service を受け取るもの。`jobcron.Strip` でファイルと登録・infra の行を消す）と**手書きの拡張**（[置き場所の規則](extending.md#リソースの手書きの拡張)）を取り除く。次に b からサンプル自身を取り除き（ファイル、マイグレーション、OpenAPI のパスとスキーマ、マーカーの行）、両方で `make generate`（`internal/gen/pg` は消してから。sqlc は消えたクエリファイルの出力を消さないため）、b で `gen resource` で作り直して `diff -ruN a b` を取る。残るのは生成されたファイルの中の手書きの部分だけ。取り除いたものは一覧で表示する。サンプルは追加順に追記されるので、`notes` の検査は後ろの `bookmarks` も取り除いて作り直す。
- **ジョブ・cron の雛形（`index_note`・`cleanup`）**：雛形のコミットの木（`git archive`）を 2 つ展開し、b からジョブ／cron を名前で取り除く（＝親コミット＋そのコミットの一度きりの枠組みの変更）。b で実際のコマンド（ビルド・テストを含む）で作り直し、a と比べる。b は a から作るので、比べるのは生成されたファイルと差し込んだ行だけになる。
  - 手書きの雛形がテンプレートと意図して違う行は `tools/gen/roundtrip/main.go` の `fixes` に理由つきで書き、比べる前に a に当てて表示する。今は 6 か所：ペイロードの規則のコメント 1 行（テンプレートが足した）、TODO の例のメソッド名 2 つ（テンプレートはジョブ・cron の名前にする）、雛形のテストの `recover`（実装したハンドラが nil の service を呼んだとき、panic ではなく読めるメッセージで落とす。2 つ）、cron ハンドラのコメントの再試行の説明（雛形のコミットは「Scheduler が再試行」と誤っていた）。
  - 雛形のコミットが履歴に無い（shallow clone など）と終了コード 2。
- **終了コード**：0＝すべて期待どおり（差分が空、またはリソースの差分が `tools/gen/roundtrip/testdata/<sample>.diff` に記録したものと一致）、1＝違う（差分を表示する。サンプルをテンプレートに戻すか、意図したずれなら `-update` で記録して下の表を直す）、2＝検査自体が動かなかった。
- サンプルの `notes` を変えたときは `testdata/notes.diff` を `-update` で記録し直す。

**notes の文書化したずれ**（`testdata/notes.diff`。これ以外の差分はテンプレートとのずれなので直す）：

| ファイル | 手書き側にだけあるもの |
|---|---|
| `internal/service/note.go` | import `log/slog`、`NoteService` の 4 フィールド（`jobs`・`index`・`retention`・`log`）とそのコメント、`NewNoteService` の引数 4 つとコメント、`Create`・`Update`・`Delete` の後の `s.enqueueIndex(ctx, …)`（`Delete` はそのため `if err := …; err != nil` の形） |
| `internal/service/note_test.go`・`internal/app/note_test.go` | `NewNoteService` の追加の引数（`&servicetest.Jobs{}`、`servicetest.NewNoteIndex()`、`0`、破棄するロガー）と import `log/slog` |
| `internal/app/api.go` | `NewNoteService(...)` の行の追加の引数（`jobs`、`pg.NewNoteIndexRepository(pgDB)`、`cfg.NotesRetention`、`log`） |

`bookmarks`・`index_note`・`cleanup` の差分は空。生成される `Create` は `Update` と同じく `s.tx.Run` の中で書く（dynamo では `service.NoTx{}`）ので、コミット後の副作用を足すのは 1 行で済み、`Create` の形は notes でもずれない。
<!-- /sample -->

## `make test-gen`

`tools/gen`（テンプレート・命名）を触ったら通す。作業ツリーの一時コピーを pg 用・dynamo 用に 2 つ作り（並行）、実際の CLI で次を生成する。

- リソース：`widgets`（6 つの型すべてと各 nullable、`url`・`user_id`・`api_key`・`ip`・`owner_id` のような綴りを間違えやすい名前、読み取り専用の `status:string:readonly`・`reviewed_at:time?:readonly`）と、最初の必須フィールドの型が違うリソース、すべて nullable のリソース、参照するフィールドを持つリソース（pg は `bookings`：`widget_id:uuid:ref=widgets` と `counter_id:uuid?:ref=counters`、dynamo は `pins`：`widgets` と `memos` を指す）。生成の後、`gen check` が `widgets` の `TODO(gen resource)` で落ちることを確かめ、初期値を決めて（`Status` を `"pending"` に、TODO を消す）`gen check` が通ること、テストの期待値を直すまで service のテストが落ちることを確かめる（`tools/gen/testgen/readonly.go`）。
- ジョブ・cron：生成したばかりの `widget` と既存のサンプル（pg は `note`、dynamo は `bookmark`）に、`sync_user_ids`、32 文字の `rebuild_search_index_for_all_ids`、`touch_note`／`archive_bookmark`、`purge_notes`／`expire_bookmarks`（`rate(...)`・6 フィールドの `cron(...)` を両方使う）。サンプルを消したツリー（`gen remove-samples` の後）では、サンプルの service を使う 4 つは理由を表示して飛ばす。

そのうえで次を確かめる。

- `make generate` の再実行で差分が出ないこと、`go build`・`make lint`（keywaylint と `infra/` の vet を含む）・`make test`（`TestJobsMatchInfra`・`TestCronsMatchInfra`・各雛形のテストを含む）・`make test-contract` が通ること。作業ツリーに `infra/node_modules` があればコピーにリンクするので、`infra/` のスタックのテスト `TestDeclaredJobsAndCrons` が生成したキューとスケジュールをすべて検査する。
- コピーごとに専用の `.env`（固有の `COMPOSE_PROJECT_NAME` と空きポート）を作り、呼び出し側の設定変数（一覧は `internal/platform/config` の文字列から読む）と compose・make の変数を消して実行するので、`make dev` 中でも開発用の DB と作業ツリーには触れない。終了時（失敗・中断を含む）に `docker compose down -v` してコピーを消す。
- 最後に間違いのシナリオ（`tools/gen/testgen/scenarios.go`）を走らせ、それぞれが機械に止められ、直す場所を名指しするメッセージが出ることを確かめる：
  1. pg：マイグレーション・OpenAPI・クエリにだけ列を足す → 列順を間違えると `make generate` が `sqlcorder` で落ち、正しくても `allfields` が handler と pg repository の抜けを報告する。
  2. dynamo：宣言ファイル・OpenAPI・domain にだけ足す → `allfields` が service と handler を報告し、契約テストが harness の不足で落ちる。
  3. 両方：`POST /widgets` を消す → コンパイラがハンドラを、`deadservice` が `WidgetService.Create` を、コンパイラがそのテストを順に指す（[生成した操作を外す](extending.md#生成した操作を外す)）。

## `go test ./tools/gen/...`

失敗する場合を確かめる：既存の名前（どちらのモジュールのファイル・行でも）、未知の・複数形の `--service`、不正なスケジュール、不正な・長すぎる名前、`--dry-run`、2 つ目のジョブ・cron の追記順、マーカーの欠落、そして `infra/stack.go` を書いた後のコマンドの失敗で全部が元に戻ること。これらのテスト（`tools/gen/internal/resource/resource_test.go`・`tools/gen/internal/jobcron/jobcron_test.go`）はサンプルを固定の入力に使うので、`gen remove-samples` が消す。
