# API（OpenAPI・エラー・検証・middleware・ログ）

`api/openapi.yaml` を編集する、エラーの返し方を決める、業務ルールの 409 を足すときに読む。手で足すオペレーションの所有・命名・置き場所は [extending.md](extending.md#手で足すエンドポイント)、生成されるリソースの命名は [gen.md](gen.md#命名規約)。

## OpenAPI の書き方

`api/openapi.yaml`（OpenAPI 3.0.3）が API の唯一の正。

- 編集 → `make generate` → コンパイルエラーに従って `internal/handler` を直す。`handler.Server` が `api.StrictServerInterface` を満たすことはコンパイル時に検査されるので、ハンドラの書き忘れはビルドで落ちる。
- 新しいパスは `paths` の末尾、新しいスキーマは `components.schemas` の末尾に足す（ジェネレータも同じ位置に追記するので、既存の順序は変わらない）。
- 正規形を保つ：`make generate` の最初で `go run ./tools/gen fmt` が yaml.v3 で整形し直す（2 スペース、キー順とコメントは保持）。整形差分が出たまま commit すると CI が落ちる。
- **409 を返しうるオペレーションには `"409": $ref: "#/components/responses/Conflict"` を書く。** 生成された `POST`・`PUT` には最初からある（`Create` の ID 重複と、後から足すワークフローの理由のため）。手で足した操作には自分で書く。
  - 書き忘れは HTTP テストが落とす：`internal/app` のテストの `a.do` は、応答のステータスがそのオペレーションに宣言されていなければ `POST /books/{id}/loans answered 409, which api/openapi.yaml does not declare for this operation: add "409" …` で失敗する（`apitest_test.go` の `undeclaredStatus`）。409 以外のステータスも同じ。未定義のパス・メソッドと 413 は対象外。テストが通らない経路の宣言漏れは検出しない。

### OpenAPI の共有部品

新しいオペレーションはこれを `$ref` で使う。独自のエラー型や独自のページングパラメータを作らない。

- `#/components/schemas/Problem` — RFC 9457 のエラー本文（`type`, `title`, `status`, `detail`, `instance`, `request_id`, `errors[{field, message}]`、409 の理由の `code`）
- `#/components/responses/BadRequest` / `NotFound` / `Conflict` / `Internal` — `application/problem+json`。エラー応答はステータスコードを明示して列挙する（`default` は使わない）
- `#/components/parameters/ID`（`{id}`）、`#/components/parameters/Cursor`（不透明な文字列）／ `Limit`（1〜100、既定 20）

## エラー

- ハンドラは失敗したら **`return nil, err` するだけ**。ステータスコードを選ばない、エラー応答を自分で書かない（生成された API のエラー応答型 `api.<Op>4xx…Response`／`5xx` の使用は forbidigo が禁止）。
- service / repository は `internal/domain` のエラーを返す（`fmt.Errorf("...: %w", err)` で包んでよい）。ドメインエラーを `==` で比べない（`errors.Is` を使う。errorlint が検査）。

| ドメインエラー | HTTP |
|---|---|
| `domain.ErrNotFound` | 404 |
| `domain.ErrConflict` | 409（`detail` は固定文言） |
| `domain.NewConflict(code, detail)` で宣言した理由（`*domain.ConflictError`、`errors.Is(err, domain.ErrConflict)` も真） | 409。`code`（snake_case の安定した識別子。クライアントのコードはこれで分岐する）と `detail`（クライアント向けの文） |
| `domain.ErrInvalidArgument` / `domain.InvalidArgument(domain.FieldError{Field, Message}...)` | 400（`errors` にフィールド詳細） |
| `domain.ErrInvalidCursor` | 400（`errors: [{field: "cursor"}]`） |
| `httpmw.ErrTrailingData`（JSON の本文の 1 つ目の値の後にデータがある：`{…}{…}`） | 400（`errors: [{field: "body"}]`） |
| `*http.MaxBytesError`（ボディ上限超過） | 413 |
| それ以外 | 500。`detail` は固定文言で、元のエラーは request_id 付きでログにだけ出る |

- 変換は `internal/apperr` の `classify` 1 か所（ここ以外でエラー応答を書かない）。oapi-codegen の 3 つのフック（std-http `ErrorHandlerFunc`、strict `RequestErrorHandlerFunc` / `ResponseErrorHandlerFunc`）、リクエストバリデータの `ErrorHandlerWithOpts`、panic 回復のすべてがここを通る。未定義パス（404）・メソッド違い（405）・スキーマ違反（400）も problem+json になる。
- クライアントに返す文言（`detail`・`errors[].message`）は API の言葉（パラメータ名・期待する型や形式）だけで書く。パラメータのバインドや JSON デコードのエラー文字列は Go の型名（`*uuid.UUID` など）を含むので、ログにだけ出す。

### 409 の理由

「在庫が無い」と「返却済み」をクライアントに区別させるときは、service が理由をパッケージ変数として 1 回宣言し、それを返す。

```go
// internal/service/loan_lending.go
var (
	ErrNoCopyAvailable = domain.NewConflict("no_copy_available", "Every copy of this book is on loan.")
	ErrAlreadyReturned = domain.NewConflict("already_returned", "The loan has already been returned.")
)
// ...
	return fmt.Errorf("lend book %s: %w", bookID, ErrNoCopyAvailable) // 包んだ文字列はログにだけ出る
```

- 応答は `{"type":"about:blank","title":"Conflict","status":409,"code":"no_copy_available","detail":"Every copy of this book is on loan.",…}`（RFC 9457 の拡張メンバ `code`、`components/schemas/Problem` に定義）。
- 引数は定数でなければならない（`conflictreason` が検査）。実行時の文脈（ID など）は包むエラーに書く。`code` が snake_case でなければ `NewConflict` が初期化時に panic してそのパッケージのテストが全部落ちる。
- 文面がクライアントに見せてよいものであることは自分で確かめる（`conflictreason` が保証するのは定数であることだけ）。
- 理由を付けられるのは 409 だけ：404 は URL が何が無いかを示し、400 は `domain.InvalidArgument` の `errors[]` で返し、500 は内部の情報を返さない。
- テストは `errors.Is(err, service.ErrNoCopyAvailable)` と、HTTP では `problem.Code`。
- オペレーションに 409 を宣言する（上の「OpenAPI の書き方」）。

### 検証の細部

- `format: uuid` はリクエストバリデータが検査する（kin-openapi の既定では検査されない）。`internal/app/api.go` の `requestValidatorOptions` がバリデータ単位のオプション（`SchemaValidationOptions`、RFC 9562 の正規表現）で登録しており、プロセス全体のグローバル（`openapi3.DefineStringFormatValidator` など `openapi3.DefineStringFormat*`）は使わない（forbidigo が全面禁止）。本文の uuid フィールドの不正も `errors[].field` にポインタ付きで返る。
- `errors[].field` は本文のフィールドなら JSON ポインタ（`/read_at`）、クエリ・パスのパラメータなら名前（`cursor`、`id`）。
- **スキーマ違反の 400 の `errors` は最初の 1 件だけ（仕様）。** リクエストバリデータは最初の違反で止まる（kin-openapi の `MultiError` を有効にしていない）ので、複数のフィールドが不正でも `errors` は 1 要素で、どれが返るかも決めていない。クライアントは直して送り直すと次の違反が返る。スキーマを通った後の service の検証（`<Resource>Input.validate()`）は見つけた問題を全部返すが、スキーマ違反と一緒には返らない。
- `date-time` は ±23:59 のオフセットを許すので、UTC にすると年が 1〜9999 の外に出る値（`9999-12-31T23:59:59-23:59`）がスキーマを通る。service が `domain.CheckTime`／`CheckTimePtr` で 400 にする（生成される `<Resource>Input.validate()`）。DynamoDB のコーデックも、読み戻せない時刻は書かない（[dynamo.md](dynamo.md#生成されるもの)）。
- `/healthz` は `GET` と `HEAD`（本文なし。死活監視や CDN が HEAD で問い合わせる）。

## middleware の順序

`internal/app/api.go` の `apiMiddleware` が唯一の定義で、順序は `TestMiddlewareOrder` で固定されている（外側から）。

1. `request-id` — API Gateway のリクエスト ID → 受信した `X-Request-Id`（英数字と `-_.:`、128 文字以内）→ 新しい UUIDv7 の順で決め、context と `X-Request-Id` 応答ヘッダに載せる
2. `access-log` — 1 リクエスト 1 行
3. `recover` — panic を 500 の problem+json に変える
4. `body-limit` — `API_MAX_BODY_BYTES`
5. `single-json-body` — JSON の本文（`application/json`・`+json`）の 1 つ目の値の後に空白以外があれば 400（バリデータと生成コードは 1 つ目の値だけ読んで残りを黙って捨てるため）
6. `authenticate` — 現在は何もしない差し込み口。JWT 検証はここに足す
7. `openapi-validator` — `api/openapi.yaml` に対するリクエスト検証（ServeMux の外側にある）

## ログ

- `log/slog` の JSON。ロガーはグローバルに置かず、`cmd/*` で `logger.New` → `app.NewAPI` → 必要な所へ引数で渡す。
- `*Context` 版（`InfoContext` など）で書けば `request_id` が自動で付く（`logger.WithRequestID` / `logger.RequestID`）。slog のグローバル関数（`slog.Info` など）は sloglint が禁止。
