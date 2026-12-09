//go:build contract

package dynamo

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	gen "github.com/bankai-tensei/go-keyway/internal/gen/dynamo"
	"github.com/bankai-tensei/go-keyway/internal/platform/awsclient"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/ddb"
)

// Shared setup for every DynamoDB contract test (per-resource tests call
// testDB and resetTable).
//
// By default the tests run against DynamoDB Local (compose) with
// TABLE_PREFIX + "-contracttest_<compose project>" (config.DynamoTest), so
// they never touch the tables `make dev` uses nor another checkout's;
// missing tables are created from the generated definitions.
// To run them against a deployed stage instead, set DYNAMO_ENDPOINT=aws and
// TABLE_PREFIX=go-keyway-<stage> (the tests then DELETE EVERY ITEM of that
// stage's tables) and optionally DYNAMO_TEST_LIST_SETTLE.

// testDB returns the database under test and the List settle time.
func testDB(t *testing.T) (ddb.DB, time.Duration) {
	t.Helper()
	cfg, err := config.LoadDynamoTest()
	if err != nil {
		t.Fatal(err)
	}
	awsCfg, err := awsclient.LoadConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	db := awsclient.NewDynamo(awsCfg, cfg.Dynamo)
	if db.Local {
		if err := gen.EnsureTables(t.Context(), db); err != nil {
			t.Fatalf("EnsureTables (is DynamoDB Local up? `make test-contract` starts it): %v", err)
		}
	}
	return db, cfg.ListSettle
}

// resetTable returns a Harness.Reset that deletes every item of a table.
func resetTable(db ddb.DB, logical string) func(context.Context) error {
	return func(ctx context.Context) error { return clearTable(ctx, db.API, db.Table(logical)) }
}

// clearTable deletes every item of a table, reading its key schema from
// the table itself. Test-only: it is not part of any shipped package.
func clearTable(ctx context.Context, api ddb.API, table string) error {
	desc, err := api.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(table)})
	if err != nil {
		return fmt.Errorf("clear %s: %w", table, err)
	}
	var keyAttrs []string
	for _, k := range desc.Table.KeySchema {
		keyAttrs = append(keyAttrs, aws.ToString(k.AttributeName))
	}
	scan := &dynamodb.ScanInput{TableName: aws.String(table), ConsistentRead: aws.Bool(true)}
	for {
		out, err := api.Scan(ctx, scan)
		if err != nil {
			return fmt.Errorf("clear %s: scan: %w", table, err)
		}
		for batch := range slices.Chunk(out.Items, 25) { // BatchWriteItem takes at most 25
			pending := make([]types.WriteRequest, len(batch))
			for i, item := range batch {
				key := make(map[string]types.AttributeValue, len(keyAttrs))
				for _, a := range keyAttrs {
					key[a] = item[a]
				}
				pending[i] = types.WriteRequest{DeleteRequest: &types.DeleteRequest{Key: key}}
			}
			for attempt := 0; len(pending) > 0; attempt++ {
				if attempt == 10 {
					return fmt.Errorf("clear %s: %d deletes still unprocessed", table, len(pending))
				}
				res, err := api.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
					RequestItems: map[string][]types.WriteRequest{table: pending},
				})
				if err != nil {
					return fmt.Errorf("clear %s: batch delete: %w", table, err)
				}
				pending = res.UnprocessedItems[table]
			}
		}
		if len(out.LastEvaluatedKey) == 0 {
			return nil
		}
		scan.ExclusiveStartKey = out.LastEvaluatedKey
	}
}
