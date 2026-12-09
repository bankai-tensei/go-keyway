package ddb

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// Write is one conditional write on one item. Run it alone with Do, or
// combine several on the same table with Transact (all or nothing). The
// generated table code builds Writes; their conditions are the whole point:
//
//	CreateWrite   PutItem    attribute_not_exists(pk)  → ErrItemExists
//	ReplaceWrite  PutItem    attribute_exists(pk)      → ErrItemNotFound
//	DeleteWrite   DeleteItem attribute_exists(pk)      → ErrItemNotFound
type Write struct {
	item   types.TransactWriteItem
	onFail error // returned (wrapped) when the condition fails
	desc   string
	err    error // set by WithErr: the write fails without calling DynamoDB
}

// WithErr returns w unchanged when err is nil. Otherwise the returned
// Write fails with err in Do and Transact without calling DynamoDB. The
// generated code passes the error of the item's Marshal (ddb.Encoder).
func (w Write) WithErr(err error) Write {
	w.err = err
	return w
}

// names returns fresh ExpressionAttributeNames for the conditions above
// (a new map per Write, so callers cannot share and mutate one).
func names(pkAttr string) map[string]string { return map[string]string{"#pk": pkAttr} }

// CreateWrite puts item unless an item with the same key exists.
// pkAttr is the table's partition key attribute.
func CreateWrite(table, pkAttr string, item map[string]types.AttributeValue) Write {
	return Write{
		item: types.TransactWriteItem{Put: &types.Put{
			TableName:                aws.String(table),
			Item:                     item,
			ConditionExpression:      aws.String("attribute_not_exists(#pk)"),
			ExpressionAttributeNames: names(pkAttr),
		}},
		onFail: ErrItemExists,
		desc:   "create in " + table,
	}
}

// ReplaceWrite replaces every attribute of an existing item; it never
// creates one.
func ReplaceWrite(table, pkAttr string, item map[string]types.AttributeValue) Write {
	return Write{
		item: types.TransactWriteItem{Put: &types.Put{
			TableName:                aws.String(table),
			Item:                     item,
			ConditionExpression:      aws.String("attribute_exists(#pk)"),
			ExpressionAttributeNames: names(pkAttr),
		}},
		onFail: ErrItemNotFound,
		desc:   "replace in " + table,
	}
}

// DeleteWrite deletes an existing item.
func DeleteWrite(table, pkAttr string, key map[string]types.AttributeValue) Write {
	return Write{
		item: types.TransactWriteItem{Delete: &types.Delete{
			TableName:                aws.String(table),
			Key:                      key,
			ConditionExpression:      aws.String("attribute_exists(#pk)"),
			ExpressionAttributeNames: names(pkAttr),
		}},
		onFail: ErrItemNotFound,
		desc:   "delete in " + table,
	}
}

// Do runs the write on its own. A failed condition returns an error
// matching the write's sentinel (ErrItemExists or ErrItemNotFound).
func (w Write) Do(ctx context.Context, api API) error {
	if w.err != nil {
		return fmt.Errorf("ddb: %s: %w", w.desc, w.err)
	}
	var err error
	switch {
	case w.item.Put != nil:
		p := w.item.Put
		_, err = api.PutItem(ctx, &dynamodb.PutItemInput{
			TableName:                p.TableName,
			Item:                     p.Item,
			ConditionExpression:      p.ConditionExpression,
			ExpressionAttributeNames: p.ExpressionAttributeNames,
		})
	case w.item.Delete != nil:
		d := w.item.Delete
		_, err = api.DeleteItem(ctx, &dynamodb.DeleteItemInput{
			TableName:                d.TableName,
			Key:                      d.Key,
			ConditionExpression:      d.ConditionExpression,
			ExpressionAttributeNames: d.ExpressionAttributeNames,
		})
	default:
		return errors.New("ddb: empty Write (build it with CreateWrite, ReplaceWrite or DeleteWrite)")
	}
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*types.ConditionalCheckFailedException](err); ok {
		return fmt.Errorf("ddb: %s: %w", w.desc, w.onFail)
	}
	return fmt.Errorf("ddb: %s: %w", w.desc, err)
}

// MaxTransactItems is DynamoDB's limit on writes per TransactWriteItems.
const MaxTransactItems = 100

// TxConditionError reports which write of a transaction failed its
// condition. It unwraps to that write's sentinel, so
// errors.Is(err, ErrItemNotFound) works on a transaction's error too.
type TxConditionError struct {
	Index int    // position of the failed write in the Transact call
	Desc  string // e.g. "replace in go-keyway-dev-bookmarks"
	Err   error  // ErrItemExists or ErrItemNotFound
}

func (e *TxConditionError) Error() string {
	return fmt.Sprintf("ddb: transaction write %d (%s): %v", e.Index, e.Desc, e.Err)
}

func (e *TxConditionError) Unwrap() error { return e.Err }

// Transact runs writes in one TransactWriteItems call: all succeed or none
// does. The generated per-table Transact methods call this with writes on
// one table only (this template limits DynamoDB transactions to one
// repository; use pg when an operation must span resources). A failed
// condition returns a *TxConditionError for the first failing write.
func Transact(ctx context.Context, api API, writes ...Write) error {
	if len(writes) == 0 {
		return nil
	}
	if len(writes) > MaxTransactItems {
		return fmt.Errorf("ddb: transaction has %d writes; DynamoDB allows at most %d", len(writes), MaxTransactItems)
	}
	items := make([]types.TransactWriteItem, len(writes))
	for i, w := range writes {
		if w.item.Put == nil && w.item.Delete == nil {
			return fmt.Errorf("ddb: transaction write %d is empty", i)
		}
		if w.err != nil {
			return fmt.Errorf("ddb: transaction write %d (%s): %w", i, w.desc, w.err)
		}
		items[i] = w.item
	}
	_, err := api.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	if err == nil {
		return nil
	}
	if tce, ok := errors.AsType[*types.TransactionCanceledException](err); ok {
		for i, r := range tce.CancellationReasons {
			if aws.ToString(r.Code) == "ConditionalCheckFailed" && i < len(writes) {
				return &TxConditionError{Index: i, Desc: writes[i].desc, Err: writes[i].onFail}
			}
		}
	}
	return fmt.Errorf("ddb: transaction of %d writes: %w", len(writes), err)
}
