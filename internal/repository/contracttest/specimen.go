package contracttest

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Specimen is an entity of no resource. The suite's own tests
// (suite_test.go) and internal/repository/memory's tests run the contract
// on it, so the suite and the reference repository stay tested in a tree
// without any resource (for instance right after
// `go run ./tools/gen remove-samples`). Its fields cover what the suite
// compares: a string, an integer, a nullable time and the timestamps.
type Specimen struct {
	ID        uuid.UUID
	Label     string
	Count     int64
	SeenAt    *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// SpecimenHarness returns the Harness for Specimen.
func SpecimenHarness(repo CRUD[Specimen], reset func(context.Context) error) Harness[Specimen] {
	return Harness[Specimen]{
		Repo:  repo,
		Reset: reset,
		ID:    func(x Specimen) uuid.UUID { return x.ID },
		New: func(id uuid.UUID, n int) Specimen {
			at := fixtureTime(n)
			x := Specimen{
				ID:        id,
				Label:     fmt.Sprintf("label %d", n) + fixtureText,
				Count:     int64(n)*10 + 1,
				CreatedAt: at,
				UpdatedAt: at.Add(time.Minute),
			}
			if n%2 == 1 {
				x.SeenAt = ptr(at.Add(30 * time.Minute))
			}
			return x
		},
		Mutate: func(x Specimen) Specimen {
			x.Label += " (edited)"
			x.Count = -x.Count
			x.SeenAt = flipTime(x.SeenAt, x.UpdatedAt)
			x.CreatedAt = x.CreatedAt.Add(-fixtureStep)
			x.UpdatedAt = x.UpdatedAt.Add(fixtureStep)
			return x
		},
	}
}
