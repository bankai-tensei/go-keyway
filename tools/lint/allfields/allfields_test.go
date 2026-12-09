package allfields_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/bankai-tensei/go-keyway/tools/lint/allfields"
)

func TestAllFields(t *testing.T) {
	const m = "example.com/app/internal/"
	analysistest.Run(t, analysistest.TestData(), allfields.Analyzer,
		m+"service", m+"handler", m+"handler/job", m+"repository/pg", m+"repository/dynamo", m+"app", m+"platform/x")
}
