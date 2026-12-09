//go:build contract

package pg

import (
	"testing"

	"github.com/bankai-tensei/go-keyway/internal/repository/contracttest"
)

func TestNoteContract(t *testing.T) {
	repo := NewNoteRepository(testDB)
	contracttest.RunCRUD(t, contracttest.NoteHarness(repo, resetTable("notes")))
}
