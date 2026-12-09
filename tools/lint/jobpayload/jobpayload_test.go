package jobpayload_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/bankai-tensei/go-keyway/tools/lint/jobpayload"
)

func TestJobPayload(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), jobpayload.Analyzer,
		"example.com/app/internal/domain",
		"example.com/app/internal/service")
}
