package main

import (
	"testing"

	"github.com/aws/jsii-runtime-go"
)

// TestBookmarksTable checks the table generated from the sample
// db/dynamo/bookmarks.yaml in detail (TestTablesFollowConventions checks
// every table's conventions). `go run ./tools/gen remove-samples` deletes
// it with the sample.
func TestBookmarksTable(t *testing.T) {
	_, tmpl := synth(t, "dev")
	tmpl.HasResourceProperties(jsii.String("AWS::DynamoDB::GlobalTable"), map[string]any{
		"TableName":   "go-keyway-dev-bookmarks",
		"BillingMode": "PAY_PER_REQUEST",
		"KeySchema": []any{
			map[string]any{"AttributeName": "id", "KeyType": "HASH"},
		},
		"GlobalSecondaryIndexes": []any{
			map[string]any{
				"IndexName": "list",
				"KeySchema": []any{
					map[string]any{"AttributeName": "gsi_list_pk", "KeyType": "HASH"},
					map[string]any{"AttributeName": "id", "KeyType": "RANGE"},
				},
				"Projection": map[string]any{"ProjectionType": "ALL"},
			},
		},
	})
}
