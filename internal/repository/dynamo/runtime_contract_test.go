//go:build contract

package dynamo

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/bankai-tensei/go-keyway/internal/platform/ddb"
)

// Tests of the resource-independent runtime (internal/platform/ddb) on
// DynamoDB Local, with a table defined here rather than generated: the
// transaction seam, paged index queries and EnsureTables. They live here
// because `make test-contract` runs internal/repository/... against
// compose.

// rtTable is a minimal table: pk "id" (S), GSI "by_group" (grp S, seq N).
func rtTable(name string) *dynamodb.CreateTableInput {
	return &dynamodb.CreateTableInput{
		TableName:   aws.String(name),
		BillingMode: types.BillingModePayPerRequest,
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("id"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("grp"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("seq"), AttributeType: types.ScalarAttributeTypeN},
		},
		KeySchema: []types.KeySchemaElement{{AttributeName: aws.String("id"), KeyType: types.KeyTypeHash}},
		GlobalSecondaryIndexes: []types.GlobalSecondaryIndex{{
			IndexName: aws.String("by_group"),
			KeySchema: []types.KeySchemaElement{
				{AttributeName: aws.String("grp"), KeyType: types.KeyTypeHash},
				{AttributeName: aws.String("seq"), KeyType: types.KeyTypeRange},
			},
			Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll},
		}},
	}
}

func rtItem(id string, seq int64, payload string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"id": ddb.S(id), "grp": ddb.S("g"), "seq": ddb.N(seq), "payload": ddb.S(payload),
	}
}

func rtKey(id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"id": ddb.S(id)}
}

// rtDB returns a local DB with a fresh, empty runtime test table.
func rtDB(t *testing.T) (ddb.DB, string) {
	t.Helper()
	db, _ := testDB(t)
	if !db.Local {
		t.Skip("runtime tests create their own table; they run on DynamoDB Local only")
	}
	const logical = "contracttest_runtime"
	table := db.Table(logical)
	if err := ddb.EnsureTables(t.Context(), db, rtTable(table)); err != nil {
		t.Fatal(err)
	}
	if err := resetTable(db, logical)(t.Context()); err != nil {
		t.Fatal(err)
	}
	return db, table
}

func exists(t *testing.T, db ddb.DB, table, id string) bool {
	t.Helper()
	_, err := ddb.Get(t.Context(), db.API, table, rtKey(id))
	switch {
	case err == nil:
		return true
	case errors.Is(err, ddb.ErrItemNotFound):
		return false
	}
	t.Fatalf("Get(%s): %v", id, err)
	return false
}

func TestRuntimeConditionalWrites(t *testing.T) {
	db, table := rtDB(t)
	ctx := t.Context()
	if err := ddb.CreateWrite(table, "id", rtItem("a", 1, "x")).Do(ctx, db.API); err != nil {
		t.Fatal(err)
	}
	if err := ddb.CreateWrite(table, "id", rtItem("a", 1, "y")).Do(ctx, db.API); !errors.Is(err, ddb.ErrItemExists) {
		t.Errorf("create existing = %v, want ErrItemExists", err)
	}
	if err := ddb.ReplaceWrite(table, "id", rtItem("b", 2, "x")).Do(ctx, db.API); !errors.Is(err, ddb.ErrItemNotFound) {
		t.Errorf("replace missing = %v, want ErrItemNotFound", err)
	}
	if exists(t, db, table, "b") {
		t.Error("replace of a missing item created it")
	}
	if err := ddb.DeleteWrite(table, "id", rtKey("b")).Do(ctx, db.API); !errors.Is(err, ddb.ErrItemNotFound) {
		t.Errorf("delete missing = %v, want ErrItemNotFound", err)
	}
	if err := ddb.DeleteWrite(table, "id", rtKey("a")).Do(ctx, db.API); err != nil {
		t.Errorf("delete existing = %v", err)
	}
}

func TestRuntimeTransact(t *testing.T) {
	db, table := rtDB(t)
	ctx := t.Context()

	if err := ddb.Transact(ctx, db.API,
		ddb.CreateWrite(table, "id", rtItem("a", 1, "x")),
		ddb.CreateWrite(table, "id", rtItem("b", 2, "x")),
	); err != nil {
		t.Fatalf("Transact(create a, create b) = %v", err)
	}
	if !exists(t, db, table, "a") || !exists(t, db, table, "b") {
		t.Fatal("committed transaction did not store both items")
	}

	// A failed condition cancels every write and says which one failed.
	err := ddb.Transact(ctx, db.API,
		ddb.CreateWrite(table, "id", rtItem("c", 3, "x")),
		ddb.DeleteWrite(table, "id", rtKey("a")),
		ddb.CreateWrite(table, "id", rtItem("b", 2, "y")),
	)
	txErr, ok := errors.AsType[*ddb.TxConditionError](err)
	if !ok || txErr.Index != 2 || !errors.Is(err, ddb.ErrItemExists) {
		t.Fatalf("Transact with a duplicate create = %v, want *TxConditionError{Index: 2} matching ErrItemExists", err)
	}
	if exists(t, db, table, "c") || !exists(t, db, table, "a") {
		t.Error("cancelled transaction applied some of its writes")
	}

	err = ddb.Transact(ctx, db.API, ddb.ReplaceWrite(table, "id", rtItem("zz", 9, "x")))
	if !errors.Is(err, ddb.ErrItemNotFound) {
		t.Errorf("Transact(replace missing) = %v, want ErrItemNotFound", err)
	}

	many := make([]ddb.Write, ddb.MaxTransactItems+1)
	if err := ddb.Transact(ctx, db.API, many...); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("Transact(101 writes) = %v, want the size error", err)
	}
}

// TestRuntimeIndexQueryShortPages: items big enough that DynamoDB's 1 MB
// per-call limit splits the result, so a single Query returns fewer items
// than asked; Run must still return exactly Limit, in order, honouring
// After as an exclusive keyset position.
func TestRuntimeIndexQueryShortPages(t *testing.T) {
	db, table := rtDB(t)
	ctx := t.Context()
	big := strings.Repeat("x", 300_000) // ~300 KB: at most 3 items per 1 MB page
	const n = 12
	for i := range n {
		if err := ddb.CreateWrite(table, "id", rtItem(fmt.Sprintf("i%02d", i), int64(i), big)).Do(ctx, db.API); err != nil {
			t.Fatal(err)
		}
	}
	q := ddb.IndexQuery{Table: table, Index: "by_group", PKAttr: "grp", PK: ddb.S("g"), SKAttr: "seq", Limit: 10}

	// Precondition: one raw Query call really is short.
	raw, err := db.API.Query(ctx, &dynamodb.QueryInput{
		TableName: aws.String(table), IndexName: aws.String("by_group"),
		KeyConditionExpression:    aws.String("grp = :g"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":g": ddb.S("g")},
		Limit:                     aws.Int32(10),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw.Items) >= 10 {
		t.Fatalf("precondition: one Query returned %d items; items are not big enough to force short pages", len(raw.Items))
	}

	seqs := func(items []map[string]types.AttributeValue) []int64 {
		out := make([]int64, len(items))
		for i, it := range items {
			out[i] = ddb.NewDecoder(it).Int("seq")
		}
		return out
	}
	check := func(name string, q ddb.IndexQuery, want ...int64) {
		t.Helper()
		items, err := q.Run(ctx, db.API)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := seqs(items); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: seq = %v, want %v", name, got, want)
		}
	}
	check("descending", q, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2)
	after := q
	after.After = ddb.N(5)
	check("descending after 5", after, 4, 3, 2, 1, 0)
	asc := q
	asc.Ascending, asc.After, asc.Limit = true, ddb.N(7), 3
	check("ascending after 7", asc, 8, 9, 10)
	gone := q
	gone.After, gone.Limit = ddb.N(100), 2 // position need not exist
	check("after a missing position", gone, 11, 10)
}

func TestRuntimeEnsureTables(t *testing.T) {
	db, table := rtDB(t)
	ctx := t.Context()
	// Idempotent for an existing, matching table.
	if err := ddb.EnsureTables(ctx, db, rtTable(table)); err != nil {
		t.Errorf("EnsureTables on an existing table = %v", err)
	}
	// A changed declaration is reported, not silently ignored.
	changed := rtTable(table)
	changed.GlobalSecondaryIndexes = nil
	if err := ddb.EnsureTables(ctx, db, changed); err == nil || !strings.Contains(err.Error(), "different schema") {
		t.Errorf("EnsureTables with a changed schema = %v, want a schema error", err)
	}
	// Never against AWS.
	aws := db
	aws.Local = false
	if err := ddb.EnsureTables(ctx, aws, rtTable(table)); err == nil {
		t.Error("EnsureTables with Local=false succeeded")
	}
}
