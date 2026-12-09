# 改善点（未対応）

テンプレートを初見のコーディングエージェントに渡し、実際にアプリを作らせて見つけた問題のうち、まだ直していないものの一覧。直したら項目を消す。

## 出どころ

2026-12-03 と 2026-12-07 に、テンプレートのコピー上で 3 回の試作を行った。

| 回 | 題材 | 結果 |
|---|---|---|
| 1 | 図書の貸出管理 | 完成。弱点 7 件と文書の穴を報告。すべて修正済み（`allfields`・`sqlcorder`・`deadservice`・`conflictreason`、`domain.NewConflict`、`gen remove-samples`、`gen check` の API 規約と TODO・ファイル名の検査、書き込みスキューの文書と契約テスト） |
| 2 | イベントの申込（サンプルの削除から開始） | 完成。新たに見つかった 13 件と AGENTS.md の目次の件は、2026-12-07 にすべて修正済み（生成前の検査と「生成前から壊れている」の判定、未参照スキーマの検出、`deadservice` の拡張、再試行後の業務エラーを INFO に、`make generate` 失敗時の巻き戻し、メッセージの改善、`internal/app` の契約テスト、`servicetest` から `memory` を使えるように、`--fields` の `:readonly`、当時の AGENTS.md の 4・8.2・8.3・12 節の追記、作業ごとの入口） |
| 3 | 会議室の予約（サンプルの削除から開始。時間の重なりを並行でも防ぐ） | 完成。推測は約 8 か所。見つかった問題は 2026-12-07 にすべて修正済み（テストや `go run` が別の作業場所の DB に繋がらないよう `.env` を読み込み・食い違えば停止、テスト用 DB 名を compose のプロジェクト名で分ける、マイグレーションの履歴（名前と文のハッシュ）を記録して別のアプリの DB を拒否、`make test-contract RUN=`、`-race`、`servicetest.IDs()` を並行に安全に、`pgtest.Barrier` で悪い順序を強制、拡張した repository のメソッドに契約テストが無いと `gen check` が落ちる、テストの入力を `servicetest/<r>.go` の 1 か所に、`--fields` の `:ref=`、POST・PUT の 409 と宣言の無い状態を返すと HTTP テストが落ちる、サンプルの見本を `docs/examples` に残す、DynamoDB の一意性・持ち主ごとの一覧の型、`memory.Repo.ListWhere`、`deadservice` と gofmt の文言） |

## 面倒なだけのもの（直す優先度は低い）

- service の依存を 1 つ足すたびに、`api.go`、テストの補助 2 か所、ジョブ・cron のテストを手で直す（コンパイラが全部指すので、意図どおりではある）。
- リソースをまたぐワークフローの repository interface は、操作を所有するリソースの拡張ファイルに置く決まりにした（[extending.md](agents/extending.md#リソースをまたぐワークフローの-repository-interface)）が、機械では検査していない（`gen check` が見るのは `<R>Repository` という名前だけ）。

## 実機で確かめていないもの

一覧は [decisions/0001-verified-facts.md](decisions/0001-verified-facts.md)。要点だけ挙げる。

- マイグレーションが実際にロックを失ったときの停止、DB のほうが新しいときの動作、作成途中の非同期インデックスの状態の読み取り（Aurora DSQL 上でその状況を作っていない）。
- 書き込みスキューの契約テスト（親の行を同じ値で書き直す方法を含む）を DSQL で走らせること。Postgres の契約テストを DSQL に直接向けること。
- マイグレーションの履歴の記録と、履歴の無い既存 DB への後付け（`to_regclass` による確認を含む）を DSQL で動かすこと。サンプルの `index_note` が note の行を書き直すガードを DSQL で確かめること。
- Neon、`dsql:DbConnect` の専用ロール、GitHub Actions のワークフロー。
