package ddb

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// Get reads one item with a strongly consistent read. No item →
// ErrItemNotFound.
func Get(ctx context.Context, api API, table string, key map[string]types.AttributeValue) (map[string]types.AttributeValue, error) {
	out, err := api.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(table),
		Key:            key,
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, fmt.Errorf("ddb: get from %s: %w", table, err)
	}
	if out.Item == nil {
		return nil, fmt.Errorf("ddb: get from %s: %w", table, ErrItemNotFound)
	}
	return out.Item, nil
}

// IndexQuery reads a global secondary index: the items whose partition key
// equals PK, ordered by the sort key, starting strictly after After.
// GSIs are eventually consistent: an item written a moment ago may not be
// visible yet.
type IndexQuery struct {
	Table  string // physical table name
	Index  string // index name
	PKAttr string
	PK     types.AttributeValue
	// SKAttr is the index sort key attribute; "" when the index has none
	// (then After and Ascending must be zero).
	SKAttr string
	// After, when non-nil, is an exclusive keyset position in the scan
	// direction: sk < After when descending, sk > After when ascending.
	// The item at After need not exist.
	After types.AttributeValue
	// Ascending scans the sort key upward; the default is descending.
	Ascending bool
	// Limit is the number of items wanted (>= 1).
	Limit int
}

// Run returns exactly min(Limit, matching items) items. A single Query
// call may stop early (1 MB per call), so Run keeps following
// LastEvaluatedKey until it has Limit items or the index is exhausted.
func (q IndexQuery) Run(ctx context.Context, api API) ([]map[string]types.AttributeValue, error) {
	if q.Limit < 1 {
		return nil, fmt.Errorf("ddb: query %s.%s: Limit %d < 1", q.Table, q.Index, q.Limit)
	}
	cond := "#pk = :pk"
	attrNames := map[string]string{"#pk": q.PKAttr}
	values := map[string]types.AttributeValue{":pk": q.PK}
	switch {
	case q.After != nil && q.SKAttr == "":
		return nil, fmt.Errorf("ddb: query %s.%s: After needs a sort key", q.Table, q.Index)
	case q.After != nil:
		op := "<"
		if q.Ascending {
			op = ">"
		}
		cond += " AND #sk " + op + " :after"
		attrNames["#sk"] = q.SKAttr
		values[":after"] = q.After
	}
	in := &dynamodb.QueryInput{
		TableName:                 aws.String(q.Table),
		IndexName:                 aws.String(q.Index),
		KeyConditionExpression:    aws.String(cond),
		ExpressionAttributeNames:  attrNames,
		ExpressionAttributeValues: values,
		ScanIndexForward:          aws.Bool(q.Ascending),
	}
	var items []map[string]types.AttributeValue
	for {
		// No filter expression, so Limit (items evaluated) = items returned.
		in.Limit = aws.Int32(int32(min(q.Limit-len(items), maxQueryLimit)))
		out, err := api.Query(ctx, in)
		if err != nil {
			return nil, fmt.Errorf("ddb: query %s.%s: %w", q.Table, q.Index, err)
		}
		items = append(items, out.Items...)
		if len(items) >= q.Limit || len(out.LastEvaluatedKey) == 0 {
			return items[:min(len(items), q.Limit)], nil
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
}

// maxQueryLimit caps one Query call's Limit (int32 in the API); larger
// requests simply take more calls.
const maxQueryLimit = 1 << 20

// isNotFound reports whether err is DynamoDB's ResourceNotFoundException.
func isNotFound(err error) bool {
	_, ok := errors.AsType[*types.ResourceNotFoundException](err)
	return ok
}
