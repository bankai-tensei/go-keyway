# 貢献の手順

1. 規約と手順は [AGENTS.md](AGENTS.md) にすべてあります。人もコーディングエージェントも、作業の前に読んでください。
2. 変更は `main` から切ったブランチで行い、Pull Request を送ってください。`main` へは直接プッシュできません（`ci` が通った PR だけがマージされます）。
3. PR を出す前に、手元で `make ci` が通ることを確かめてください。CI（`.github/workflows/ci.yml`）も同じ `make ci` を走らせるだけです。
4. 生成物（`internal/gen/`、`infra/tables_gen.go` など）は手で編集せず、`make generate` で作り直してコミットします。CI は生成物の差分があると落ちます。
5. バグの報告と提案は Issue へ。脆弱性は [SECURITY.md](SECURITY.md) の手順で非公開で報告してください。

コントリビューションは [LICENSE](LICENSE)（MIT）のもとで提供されたものとして扱います。
