# セキュリティ

## 脆弱性の報告

脆弱性を見つけたら、公開の Issue には書かず、GitHub の [Report a vulnerability](https://github.com/bankai-tensei/go-keyway/security/advisories/new)（Security タブ → Advisories）から非公開で報告してください。再現手順と影響範囲（どのコマンド・どの生成物・どのデプロイ構成か）を添えてもらえると助かります。

対象は `main` ブランチの最新のコミットです。

## テンプレートとしての前提（脆弱性ではないもの）

- **認証・認可は入っていません。** `make deploy` でデプロイされる API は、誰でも読み書きできます。テンプレートから作るアプリで、API Gateway の authorizer などを自分で足してください。検証用にデプロイしたら、終わったら `make destroy` で消してください（`infra/README.md`）。
- ステージには API Gateway のスロットリングを設定していますが、利用量の上限や課金の保護にはなりません。
- 依存関係の更新は Dependabot が PR を作ります。`tools/tools.mod`（oapi-codegen・sqlc）と CI の golangci-lint のバージョンは対象外なので、手で上げます（`AGENTS.md`）。
