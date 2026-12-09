# 0002: AGENTS.md の文章だけのルールを機械検査に移す

方針：「ドキュメントに書いただけのルールは作らない」。AGENTS.md と計画書を通読し、文章でしか守られていなかったルールを 1 つずつ次のどれかに振り分けた。

1. **既存 linter の設定**（depguard・forbidigo など）で書けるならそれを使う。適用範囲（パスの glob・正規表現）は何にも一致しなくても黙って通るので、`tools/lint/selftest` に範囲の内と外のケースを足す。
2. 設定で書けず、エージェントが実際にやりそうな間違いで、現在のコードに誤検出が無く、単純に正しく保てるものだけ **go/analysis の analyzer**（`tools/lint/<名前>`、`tools/lint/keywaylint` がまとめて実行）にする。
3. 機械検査できない、または割に合わないものは理由を書いて残す。

## 振り分け

| ルール（AGENTS.md） | 振り分け | 理由・仕組み |
|---|---|---|
| `Enqueue` は `TxRunner.Run` の外（[jobs-cron.md「投入」](../agents/jobs-cron.md#投入)） | analyzer `txenqueue` | 呼び出しの包含関係と関数間の推移は設定では書けない |
| `Run` のクロージャ内は引数の `ctx` を使う（[transactions.md](../agents/transactions.md#txrunnerrun)） | analyzer `txctx` | 変数の宣言位置と型の判定が要る。コンパイルも単発のテストも通る、静かなバグ |
| repository は `r.db.do`／`doAffecting` を通す（[transactions.md](../agents/transactions.md#repository-のメソッド)） | analyzer `pgaccess` | 「同じパッケージの特定ファイル以外で、特定の型の値を使うな」は depguard（import 単位）でも forbidigo（識別子単位、非公開フィールド不可）でも書けない |
| ジョブのペイロードは ID だけ（[jobs-cron.md](../agents/jobs-cron.md#ペイロードとハンドラの規則)） | analyzer `jobpayload` | interface を実装する型のフィールドの型検査 |
| service は `Clock`／`IDGenerator` を使う、handler は時刻・ID を作らない（[AGENTS.md](../../AGENTS.md#service-と-handler-の分担)） | forbidigo（`time.Now`/`Since`/`Until`、`uuid.New*`）＋範囲指定 | `pkg` 付きのパターンで別名 import も捕まる。本番実装の `service/service.go` だけ除外 |
| cron の締め切りは `ev.ScheduledTime` から（[jobs-cron.md](../agents/jobs-cron.md#cron-の規則)） | 同上（`internal/handler/cron` も範囲内） | |
| 受け取った ctx を渡す（ログの `request_id`、トランザクション） | forbidigo（`context.Background`/`TODO`、`internal/` のテスト以外） | 根の context は `cmd/*` だけが作る。`context.WithoutCancel` は使える |
| handler はエラー応答を書かない・ステータスを選ばない（[api.md](../agents/api.md#エラー)） | forbidigo（`api.<Op>[45]xx…Response`、`internal/handler`） | 生成されたエラー応答型を使えないようにする。業務ロジックの有無そのものは検査できない |
| カーソルは `ListParams.After` で読む（[testing.md](../agents/testing.md#repository-の契約)） | forbidigo（`domain.DecodeCursor`、`internal/domain` 以外） | |
| AWS SDK の設定は `awsclient.LoadConfig` だけ（[dynamo.md](../agents/dynamo.md#ローカルか-aws-か)） | forbidigo（`config.LoadDefaultConfig`、`awsclient` 以外） | |
| `openapi3.DefineStringFormatValidator` を使わない（[api.md](../agents/api.md#検証の細部)） | forbidigo（全面） | |
| `internal/app` は手書き、DI コンテナ・リフレクション禁止（[lint.md](../agents/lint.md#層のルールdepguard)） | depguard の `app` ルール | テストは `reflect.DeepEqual` を使うので除外 |
| ドメインエラーを `==` で比べない | 既存の errorlint | すでに有効（`comparison` は既定で on） |
| handler は repository を呼ばない | depguard（既存）＋ `handler-service-platform` ＋ `nolintguard` | import の禁止だけでは足りなかった：handler・service が `internal/platform`（`pgpool` など）を直接 import すれば repository を迂回できたので、その import も禁止した（`handler-service-platform`、list-mode lax の deny）。また `//nolint:depguard` 1 行で全部外せたので、それを `nolintguard` が拒否する |
| 層・lint のルールを抑止コメントで外さない | `tools/lint/nolintguard`（`make lint`） | nolintlint は「理由と linter 名を書け」までしか言えない。linter 名の無い `//nolint`、`all`、`depguard`・`forbidigo`・`nolintlint`・`keywaylint` と 4 つの analyzer の名前を挙げた `//nolint` を拒否する。selftest が `//nolint:depguard` で失敗することを確かめる |
| service は実時間を待たない（`time.Sleep`・`After`・`Tick`・タイマー） | forbidigo（`internal/service`） | 待つ代わりに返して呼び出し側（SQS の再配送）に再試行させ、締め切りは ctx から取る |
| SQL を文字列連結で組み立てない | gosec G201・G202 | 現在のコードに違反は無い。gosec が見るのは `database/sql` だけで pgx の呼び出しは見ない（試して確認）ので、sqlc のクエリを使う規約の補助にとどまる |
| ジョブのペイロードは `internal/domain/job_<name>.go` に置く（[jobs-cron.md](../agents/jobs-cron.md#ジョブsqs)） | analyzer `jobpayload` | `internal/domain` の外で `domain.JobPayload` を実装するテスト以外の型を報告する。interface を封印（非公開メソッド）する案は、4 つのパッケージのテストの偽物とテンプレートを壊すので採らなかった |
| `Enqueue` のエラーを捨てない（`_ = ….Enqueue(...)`） | analyzer `txenqueue` | 代入文の `_` を検査する。変数に受けてから捨てる形は追わない（[AGENTS.md「機械が検査しないルール」](../../AGENTS.md#機械が検査しないルール)） |
| `internal/gen` を手で編集しない／OpenAPI の正規形／マーカー | 既存（`make generate` 後の差分検査、`gen check`） | |
| マイグレーションの DSQL ルール | migrationlint | 既存のルールに、B-tree 以外のインデックス方式（`USING`）、`PARTITION BY`、`ADD COLUMN` の列制約（`PRIMARY KEY`・`UNIQUE`・`REFERENCES`・`CHECK`・`GENERATED`。`NOT NULL`・`DEFAULT` は既存のルール）を足した。根拠は DSQL のドキュメントとレビューで、DSQL での実際の拒否は未確認（0001） |
| 再試行される処理は冪等に（[transactions.md](../agents/transactions.md#txrunnerrun)） | 検査不可 | 冪等性は意味の問題。`Enqueue` だけは `txenqueue` で捕まえる |
| handler に業務ロジックを書かない | 検査不可 | 何が業務ルールかは型から分からない。時刻・ID・エラー応答型だけ forbidigo で押さえる |
| 1 トランザクション 3,000 行、大量削除はバッチに | 検査不可 | 実行時のデータ量の問題 |
| `SELECT ... FOR UPDATE` に頼らない、`SELECT *` を使わない、`OFFSET` を使わない（[postgres.md](../agents/postgres.md#クエリを足す)） | 未実施（検査は可能） | `db/queries/*.sql` に対する SQL の lint が要り、go/analysis の範囲外。migrationlint の分類器を流用して足すのが次の候補 |
| テーブルを手で書かない（`infra/stack.go` の `CreateTableInput` など、[dynamo.md](../agents/dynamo.md)） | 未実施 | `infra/` は別モジュールで golangci-lint の対象外 |
| operationId・スキーマ名の命名規約（[gen.md](../agents/gen.md#命名規約)） | 未実施 | 生成元の `tools/gen` 側で検査するのが筋（別の担当範囲） |
| service の公開メソッドの第 1 引数は `context.Context` | 採用しない | AGENTS.md に規則として書かれていない。ctx が要るのに無いときは `context.Background` の禁止で捕まり、ctx が要らない純粋な計算メソッドまで縛るのは誤検出になる |
| pgx の実行モードを変えない（[postgres.md](../agents/postgres.md#クエリを足す)） | 採用しない | 設定箇所は `pgpool` 1 か所で、エージェントが触る動機が薄い |

## analyzer の設計

- **型の判定**：`TxRunner` と `JobEnqueuer` はメソッドが 1 つの interface で、Go の interface は構造的なので、「それ自身か、それを実装する何か」は「そのシグネチャのメソッドを持つ」と同じ。analyzer は呼ばれたメソッドを `Run(context.Context, func(context.Context) error) error`／`Enqueue(context.Context, domain.JobPayload) error` のシグネチャで判定する（`domain.JobPayload` はパスが `internal/domain` で終わるパッケージの型）。こうすると `internal/service` を import しない `internal/repository/pg` の `pg.DB.Run` も対象になり、モジュール名を変えても動く（`txenqueue` の testdata に `example.com/acme/...` の写しがある）。
- **パッケージの判定**はパスの末尾（`internal/domain`、`internal/repository/pg`）。`pgaccess` は対象パッケージに `*pgxpool.Pool` を持つ `DB` 型が見つからないと**エラーで止まる**（`tx.go` を作り直したのに analyzer が黙って何も検査しなくなる、depguard の glob と同じ失敗を避ける）。
- **テストファイルも検査する**（`-test` の既定）。`contract` タグは analysis のドライバが `-tags` を無視するので `GOFLAGS=-tags=contract` で渡す。`pgaccess` だけは `tx.go` のテストが内部を検査するためテストを除外する。
- **抑止コメントは作らない、使わせない**。どのルールにも現在のコードに正当な例外が無い。例外が現れたら analyzer や設定（パスで絞った除外）を直す。`//nolint` で外すことは `nolintguard` が拒否する（keywaylint の analyzer は golangci-lint の外で動くので、もともと `//nolint` は効かない）。
- **`txenqueue` の範囲**：`Run` に渡した関数リテラルの中（入れ子・`defer`・`go` 含む）の `Enqueue`、その中から静的に呼んだ関数が推移的に `Enqueue` する場合（analysis の fact でパッケージをまたぐ。`NoteService.Create` のように自分の `Run` の後で投入するメソッドも、別の `Run` の中で呼べば外側の再試行で再送されるので報告する）、`Enqueue` する名前付き関数・メソッド値を `Run` に渡した場合。関数値・interface 経由の呼び出し先は追わない。ヘルパーの中の関数リテラルにある `Enqueue` はヘルパーの「投入」に数えない（返すだけのクロージャで誤検出しないため）。
- **依存**：`golang.org/x/tools` はルートの `go.mod` に入れた（`go run ./tools/...` で動かすため）。バージョンは v0.49.0：v0.50 以降は `golang.org/x/sync` を上げ、それが Lambda のバイナリに入るため。`go list -deps ./cmd/...` とビルドしたバイナリの `go version -m` で、x/tools が Lambda に入らず x/sync・x/text の版も変わらないことを確認した。
