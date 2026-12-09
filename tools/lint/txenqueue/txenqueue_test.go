package txenqueue_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/bankai-tensei/go-keyway/tools/lint/txenqueue"
)

func TestTxEnqueue(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), txenqueue.Analyzer,
		"example.com/app/internal/notify",
		"example.com/app/internal/service",
		"example.com/app/internal/app",
	)
}

// TestRenamedModule: a copy of the template under another module path is
// checked the same way (packages are matched by path suffix and methods by
// signature, never by the module path).
func TestRenamedModule(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), txenqueue.Analyzer, "example.com/acme/internal/service")
}
