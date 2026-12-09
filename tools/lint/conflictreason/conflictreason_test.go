package conflictreason_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/bankai-tensei/go-keyway/tools/lint/conflictreason"
)

func TestConflictReason(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), conflictreason.Analyzer,
		"example.com/app/internal/service")
}
