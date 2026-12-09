# lint と機械の検査の詳細

層・lint のルールを変える、lint の報告の理由を知りたい、`//nolint` や例外を考えるときに読む。要点は [AGENTS.md](../../AGENTS.md#層のルール)。

## 層のルール（depguard）

依存方向は `handler → service → repository → gen`。`domain` はどこからでも参照してよい。以下は `.golangci.yml` に実際に設定してある内容（「全面禁止」で書いてある）。

| 対象 | 禁止 / 許可 | 理由 |
|---|---|---|
| `internal/handler/**` | `internal/repository`、`internal/gen/pg`、`internal/gen/dynamo`、`pgx`、`aws-sdk-go-v2` を禁止 | ハンドラは service だけを呼ぶ。保存方式を HTTP 層に漏らさない |
| `internal/handler/job/**`、`internal/handler/cron/**` | 上に加えて `net/http`、`internal/gen/api` を禁止 | ジョブ・cron は HTTP ではない |
| `internal/handler/**`・`internal/service/**`（テスト含む） | `internal/platform`（全部）を禁止。許可リストは空（`handler-service-platform`。本当に要るパッケージが出たら `.golangci.yml` の `allow` に足し、selftest にケースを足す） | 接続プール・AWS クライアント・キュー・Lambda アダプタは `internal/app` が組み立てて渡す。service は必要なものを interface で定義する。これが無いと service が `pgpool` で接続を作って SQL を連結する、handler が `awsclient`＋`ddb` で直接読む、が depguard を素通りする |
| `internal/service/**` | `net/http`、`aws-lambda-go`、`internal/gen`（全部）、`internal/repository`、`internal/handler`、`pgx`、`aws-sdk-go-v2` を禁止。例外：**テストファイル（`_test.go`）とテストダブルの `internal/service/servicetest`** だけ `internal/repository/memory` を許可（`internal/repository` の他のパッケージは禁止のまま） | 業務ロジックは入出力と保存方式から独立させる。repository interface は service 側で定義する。テストは参照実装 `memory` をテストダブルに使う（`servicetest` のダブルも `memory.Repo` の上に作れる） |
| すべての `_test.go` 以外 | `internal/service/servicetest`、`internal/platform/pgtest` を禁止（`test-helpers`） | テスト用の部品が本番のコードに入らないようにする（`servicetest` は `memory` を使ってよいので、これが無いと本番が `memory` に繋がりうる。`pgtest` は契約テスト用の DB を作って空にする） |
| `internal/repository/**` | `internal/service`、`internal/handler`、`internal/app`、`net/http` を禁止 | Go は構造的型付けなので、service を import せずに interface を満たせる。充足は `internal/app` の代入でコンパイラが確認する。だから service を本物の repository で動かすテストは `internal/app` に置く |
| `internal/platform/**` | `internal/handler`、`internal/service`、`internal/repository`、`internal/app`、`internal/apperr` を禁止 | platform は最下層の汎用基盤。エラー応答が必要なら関数を受け取る（`httpmw.Recover` 参照） |
| `internal/apperr/**` | `internal/repository`、`internal/service`、`internal/handler`、`internal/gen/pg`、`internal/gen/dynamo` を禁止 | apperr はドメインエラーだけを変換する |
| `internal/domain/**` | 標準ライブラリと `github.com/google/uuid` だけ許可 | 全層から参照されるので、何にも依存しない |
| `cmd/**` | 標準ライブラリ、`internal/app`、`internal/platform` だけ許可 | エントリポイントは配線だけ。Lambda から別ランタイムへ移るとき `cmd/` の差し替えで済むようにする |
| `internal/app/**`（`_test.go` を除く） | `reflect`、DI コンテナ（`go.uber.org/dig`・`fx`、`google/wire`、`samber/do`）を禁止 | 依存は `newCore`／`newServices` で手で組み立てる。配線がコードを読めば分かり、間違いがコンパイルエラーになるようにする |
| `internal/platform/lambdahttp/**`・`internal/platform/lambdaevent/**` 以外のすべて | `github.com/aws/aws-lambda-go` を禁止（例外：`httpmw` のテストは API Gateway のイベントを組み立ててよい） | Lambda 固有のコードを 2 つのアダプタに閉じ込める（`lambdahttp.Start`、`lambdaevent.StartSQS` / `StartScheduler` / `StartCommand`、`lambdaevent.InLambda` を使う）。ジョブ・cron ハンドラは `func(ctx, payload) error` のまま |

- depguard の `files` は絶対パスの glob で、何にも一致しない glob は黙って無視される。そのため **`make lint-selftest`（`tools/lint/selftest`）が、ルールごとに違反ファイルを使い捨てのコピーに置いて lint が落ちることを確認する。** ルールを足したり変えたりしたら、そこにケースを足すこと。
- `domain`・`apperr` などの中で共有したい型（`Page[T]`、カーソル）は `domain` に置く。
- depguard・forbidigo で表現できないルールは `tools/lint/` の go/analysis analyzer で検査する（下の「カスタム analyzer」）。

## その他の lint ルール

- `os.Getenv` / `os.LookupEnv` は `internal/platform/config` 以外で禁止（forbidigo）。
- `log.Print*` / `fmt.Print*` は禁止（`tools/`・`cmd/` の `fmt.Print*` を除く）。ログは渡された `*slog.Logger` で書く。
- slog のグローバル関数（`slog.Info` など）は禁止、`InfoContext` など `*Context` 版を使う（sloglint）。context を渡さないとログに `request_id` が付かない。
- `//nolint` には linter 名と理由が必須（nolintlint）。さらに `make lint` の `nolintguard`（`tools/lint/nolintguard`）が、linter 名の無い `//nolint`、`all`、`depguard`・`forbidigo`・`nolintlint`・カスタム analyzer の名前を挙げた `//nolint` を、生成物と `infra/` も含めてすべて拒否する。これらの正当な例外は `.golangci.yml` の `exclusions.rules` に理由つきで書き、`make lint-selftest` にケースを足す。
- `gosec` は G201／G202（文字列の整形・連結で組んだ SQL）だけ有効。gosec が見るのは `database/sql` のメソッドだけで pgx の呼び出しは見ないので、pgx の SQL を守っているのは構造（SQL は `db/queries` の sqlc と `internal/repository/pg` にだけあり、handler・service は接続を持てない）。
- ドメインエラーを `==` で比べない（`errors.Is` を使う）：errorlint が検査。

### forbidigo で場所を限って禁止しているもの

適用範囲は `.golangci.yml` の `exclusions.rules`、`make lint-selftest` が範囲の内外で検査する。

| 禁止するもの | 範囲 | 代わり・理由 |
|---|---|---|
| `time.Now`／`Since`／`Until` と `uuid.New*` | `internal/service`（テスト含む）と `internal/handler`（`job`・`cron` 含む） | service は注入された `Clock`／`IDGenerator` を使う（例外は本番実装を定義する `internal/service/service.go` だけ）。禁止するのは新しい ID を作る関数（`New`・`NewV7`・`NewString`・`NewRandom` など）で、同じ入力から同じ UUID を返す `uuid.NewSHA1`／`NewMD5` は使える（生成されるテストが uuid 型フィールドの値に使う）。cron の時刻は `ev.ScheduledTime` |
| `time.Sleep`／`After`／`AfterFunc`／`Tick`／`NewTimer`／`NewTicker` | `internal/service`（テスト含む） | service は実時間で待たない（注入した `Clock` が嘘になり、テストが遅く不安定になる）。待つ必要があるなら返して呼び出し側に再試行させる（ジョブは SQS が再配信する）。締め切りは `ctx` から |
| `context.Background`／`context.TODO` | `internal/` のテスト以外 | 受け取った `ctx` を渡す（トランザクション・`request_id`・キャンセルが載っている）。根の context を作るのは `cmd/*` だけ |
| 生成された API のエラー応答型（`api.<Op>4xx…Response`／`5xx`） | `internal/handler` | 失敗は `return nil, err`（[api.md](api.md#エラー)） |
| `domain.DecodeCursor` | `internal/domain` 以外 | `ListParams.After` を使う（[testing.md](testing.md#repository-の契約)） |
| aws-sdk-go-v2 の `config.LoadDefaultConfig` | `internal/platform/awsclient` 以外 | `awsclient.LoadConfig`（[dynamo.md](dynamo.md#ローカルか-aws-か)） |
| `openapi3.DefineStringFormat*` | 全面 | プロセス全体のグローバル（[api.md](api.md#検証の細部)） |

### 整形

- golangci-lint の formatters（`.golangci.yml`）の 2 つ：`gofmt`（**`-s` 付き**＝`simplify: true`。`[]T{T{…}}` を `[]T{{…}}` にするなどの簡略化も要求する）と `goimports`（標準・外部・`github.com/bankai-tensei/go-keyway` の 3 グループ）。
- 報告は `File is not properly formatted (gofmt)`（または `(goimports)`）で、位置は差分の始まりの行（直す箇所そのものとは限らない）。素の `gofmt -l` は `-s` を付けないので通ってしまう。
- 差分を見るのは `golangci-lint fmt --diff ./...`（または `gofmt -s -d <file>`）、直すのは `make fmt`。`infra/` は golangci-lint の対象外なので `make fmt` が `gofmt -w` する。

## カスタム analyzer

`make lint` が `GOFLAGS=-tags=contract go run ./tools/lint/keywaylint ./...` で全パッケージ（テストと `contract` タグのテストを含む）を検査する。各 analyzer は `tools/lint/<名前>/` にあり、doc コメントに規則・理由・直し方、`testdata/` に違反例と正しい例がある（`go test ./tools/lint/...`）。診断は analyzer 名で始まり、根拠の文書を示す。抑止コメントは無い。正しいコードが報告されたら analyzer の方を直す。

| analyzer | 検出するもの | 理由 | 直し方 |
|---|---|---|---|
| `txenqueue` | `TxRunner.Run` に渡した関数の中（入れ子のクロージャ・`defer`・`go` を含む）での `JobEnqueuer.Enqueue` 呼び出し。中で呼んだ関数が（推移的に、パッケージをまたいでも）`Enqueue` する場合と、`Enqueue` する名前付き関数・メソッド値を `Run` に渡した場合も | `Run` は `40001` で関数を最初からやり直すので、試行ごと（ロールバックされた試行も）にジョブが送られる | 結果を変数に取り、`Run` が `nil` を返した後で `Enqueue` する |
| `txenqueue`（同じ analyzer） | `_ = x.Enqueue(...)`（どこでも）。素の `x.Enqueue(...)` 文は errcheck が報告するが、明示的な `_ =` は報告しない | 投入の失敗が誰にも気づかれず、ジョブが走らない | エラーを返すか、要求を失敗させたくない場所では ERROR でログに出す（`NoteService.enqueueIndex`：`docs/examples/internal/service/note_index.go.txt`、`docs/decisions/0003`） |
| `txctx` | `TxRunner.Run` に渡したクロージャの中で、外側のスコープの `context.Context`（変数・フィールド）を使うこと | トランザクションはクロージャの引数の `ctx` に載っている。外側の `ctx` で呼んだ repository はトランザクションの外で動き、ロールバックも再試行の対象にもならない | 引数を `func(ctx context.Context) error` と名付けて外側を隠し、それを使う |
| `pgaccess` | `internal/repository/pg` の `tx.go`（`DB` を宣言するファイル）以外のテスト以外のファイルでの `*pgxpool.Pool`・`pgxpool.Conn`・`pgx.Tx`・`pgx.Conn`（型の記述、その型の変数・フィールド、`r.db.pool`、`txFrom` の結果） | `r.db.do`／`doAffecting` だけが context のトランザクションへの合流、`40001` の再試行、`mapError` によるエラー変換を行う | `r.db.do(ctx, "<resources>.<op>", func(q Querier) error { ... })` の形で書く |
| `allfields` | 層の境目の変換で抜けたフィールド。(1) キー付きの複合リテラルが設定しないフィールド：handler（`job`・`cron` を含む）の `api.*`・`service.*`・`domain.*`、service の `domain.*`、pg repository の `pggen.*`・`domain.*`、dynamo repository の `gen.*`（`*Query` の検索オプションを除く）・`domain.*`、`internal/app` の `handler.*`（`handler.Deps`）。空のリテラル `T{}` とテストファイルは対象外。(2) handler・pg・dynamo の関数の引数のうち、生成された API・ストアの構造体（`api.*`・`pggen.*`・`gen.*`、そのポインタ）で、読まれないフィールド（入れ子も：`req.Params.Status`）。値ごと別の関数に渡すのは全部読んだことになる（渡した先が検査される） | スキーマ・クエリ・宣言ファイルにフィールドを足して `make generate` しても、それを書き忘れた変換はコンパイルが通り、API が値を黙って捨てる（または常に `null` を返す）。dynamo の item ⇄ domain の型変換はコンパイラが検査するが、キー付きリテラルと読み忘れは検査されない | フィールドを設定する・読んで次の層に渡す（[AGENTS.md](../../AGENTS.md#フィールドを足す変える)）。意図して空にするなら `Shelf: nil` のようにゼロ値を明示する。受け取らないなら `api/openapi.yaml` から消す |
| `conflictreason` | `domain.NewConflict(code, detail)` の引数が定数（文字列リテラル・定数）でないこと | 理由はそのまま 409 応答に書かれる。実行時の文字列（`err.Error()`、ID、`fmt.Sprintf`）はクライアントに内部の情報を漏らす | 理由はパッケージ変数として文字列リテラルで 1 回宣言し、実行時の文脈は包むエラーに書く：`fmt.Errorf("lend book %s: %w", id, ErrNoCopyAvailable)`（[api.md](api.md#409-の理由)） |
| `jobpayload` | `internal/domain` の外（テストファイル以外）で `domain.JobPayload` を実装する型（構造的に。`domain` を import していなくても）。`internal/domain` で実装する型のうち、`uuid.UUID` 以外のフィールド・非公開フィールド・埋め込み・snake_case の JSON タグが無いフィールドを持つもの、構造体でないもの、`JobName` がポインタレシーバのもの | ペイロードは ID だけ。ジョブは遅れて・重複して届くので、ハンドラが最新の状態を読み直す。タグが送信形式を固定する。形の検査は `internal/domain` でだけ行うので、外に置いたペイロードは検査をすり抜ける | ペイロードは `internal/domain/job_<name>.go` に置く（`gen job`）。渡したいデータの持ち主の ID（`NoteID uuid.UUID`、タグ `json:"note_id"`）にし、`func (XJob) JobName() string` は値レシーバ |

- 型は名前ではなく型で判定する。`TxRunner`・`JobEnqueuer` はメソッドが 1 つの interface なので、呼ばれたメソッドのシグネチャ（`Run(context.Context, func(context.Context) error) error`、`Enqueue(context.Context, domain.JobPayload) error`）で判定し、interface 経由でも実装（`pg.DB`、`service.NoTx`、`jobqueue.SQS`）の直接呼び出しでも検出する。パッケージはパスの末尾（`internal/domain`、`internal/repository/pg`）で見るので、モジュール名を変えてもそのまま動く。
- 検出しないもの（偽陰性）は各 analyzer の doc コメントに書いてある（例：関数値・interface 経由の呼び出しの先は追わない）。
  - `txenqueue`：関数値・`Enqueue` 以外の interface 経由の呼び出しの先、変数に入れた `Enqueue` のメソッド値、ヘルパーの中の関数リテラルにある `Enqueue`、変数に受けてから捨てた `Enqueue` のエラーは追わない。`Run` の中で間接的に投入しない。
  - `allfields`：service・domain の型を引数に取る関数の読み忘れ（`<R>Input.validate()` は一部しか読まないので検査できない）、テストファイル、`allfields` の対象外のパッケージ。

## analyzer 以外の検査

`make lint` が走らせるもの：

- `go run ./tools/gen check`：
  - マーカー（[gen.md](gen.md#ジェネレータの差し込みマーカー)）
  - 残った雛形の TODO（[jobs-cron.md](jobs-cron.md#ジョブを生成したら)）
  - 読み取り専用フィールドの初期値を決めていない `TODO(gen resource)`（[gen.md](gen.md#サーバーが設定するフィールド)）
  - 名前が別のリソースを指す拡張ファイル（[extending.md](extending.md#名前の衝突)）
  - どの契約テストからも呼ばれない repository のメソッド（[postgres.md](postgres.md#クエリを足す)）
  - API の規約（[extending.md](extending.md#手で足すエンドポイント)）とどのオペレーションからも参照されないスキーマ（[extending.md](extending.md#生成した操作を外す)）
- `go run ./tools/lint/migrationlint db/migrations`：マイグレーションの許可リスト（[postgres.md](postgres.md#マイグレーション)）。
- `go run ./tools/lint/deadservice ./...`：テスト以外から使われない service のメソッド・関数・型・構造体フィールド（[extending.md](extending.md#deadservice-が数えるもの)）。
- `go run ./tools/lint/nolintguard .`、`go mod tidy -diff`（3 モジュール）、`cd infra && go vet ./...`。

`make generate` は sqlc の後に `go run ./tools/lint/sqlcorder`（列順の罠、[postgres.md](postgres.md#クエリを足す)）を走らせる。sqlc か `sqlcorder` が失敗したら `internal/gen/pg` を実行前の状態に戻し（壊れた `<Query>Row` 型を残さない）、クエリを直して `make generate` をやり直すよう表示する。

`make test` の中の `go test ./tools/gen/internal/docrefs` が、文書への参照（`AGENTS.md`・`docs/agents/*.md` と見出し）が実在することを検査する（[AGENTS.md](../../AGENTS.md#文書への参照の書き方)）。
