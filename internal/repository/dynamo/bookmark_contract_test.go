//go:build contract

package dynamo

import (
	"testing"

	gen "github.com/bankai-tensei/go-keyway/internal/gen/dynamo"
	"github.com/bankai-tensei/go-keyway/internal/repository/contracttest"
)

func TestBookmarkContract(t *testing.T) {
	db, settle := testDB(t)
	h := contracttest.BookmarkHarness(NewBookmarkRepository(db), resetTable(db, gen.BookmarksTableName))
	h.ListSettle = settle
	contracttest.RunCRUD(t, h)
}
