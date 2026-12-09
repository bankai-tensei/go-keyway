package txctx_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/bankai-tensei/go-keyway/tools/lint/txctx"
)

func TestTxCtx(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), txctx.Analyzer,
		"example.com/app/internal/service",
		"example.com/app/internal/repository/pg",
	)
}
