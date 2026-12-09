// Command keywaylint runs the repository's own go/analysis analyzers: the
// rules from AGENTS.md that depguard, forbidigo and the other linters in
// .golangci.yml cannot express.
//
//	make lint   (runs: GOFLAGS=-tags=contract go run ./tools/lint/keywaylint ./...)
//
// Each analyzer is a package under tools/lint/ whose doc comment states the
// rule, the reason and the fix, and whose diagnostics start with the
// analyzer's name and cite the AGENTS.md section:
//
//   - txenqueue: Enqueue inside the function passed to TxRunner.Run (docs/agents/jobs-cron.md 「投入」)
//   - txctx: an outer ctx used inside the function passed to TxRunner.Run (docs/agents/transactions.md)
//   - pgaccess: the pgx pool / transaction used outside tx.go in internal/repository/pg (docs/agents/transactions.md)
//   - jobpayload: job payloads that carry anything but uuid.UUID IDs (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」)
//   - allfields: a layer-boundary conversion that drops a field (AGENTS.md 「フィールドを足す・変える」)
//   - conflictreason: a conflict reason (domain.NewConflict) built from run-time text (docs/agents/api.md 「409 の理由」)
//
// Test files are analysed too (the -test flag defaults to true): a test
// that misuses Run would exercise the wrong behaviour. Analyzers that must
// not look at tests (pgaccess) skip them themselves. Build tag "contract"
// is passed through GOFLAGS so the contract tests are analysed as well
// (the analysis driver ignores -tags).
//
// There is no suppression comment: none of these rules has a legitimate
// exception in this codebase. If one appears, change the analyzer (and its
// testdata) instead of silencing it.
package main

import (
	"golang.org/x/tools/go/analysis/multichecker"

	"github.com/bankai-tensei/go-keyway/tools/lint/allfields"
	"github.com/bankai-tensei/go-keyway/tools/lint/conflictreason"
	"github.com/bankai-tensei/go-keyway/tools/lint/jobpayload"
	"github.com/bankai-tensei/go-keyway/tools/lint/pgaccess"
	"github.com/bankai-tensei/go-keyway/tools/lint/txctx"
	"github.com/bankai-tensei/go-keyway/tools/lint/txenqueue"
)

func main() {
	multichecker.Main(
		txenqueue.Analyzer,
		txctx.Analyzer,
		pgaccess.Analyzer,
		jobpayload.Analyzer,
		allfields.Analyzer,
		conflictreason.Analyzer,
	)
}
