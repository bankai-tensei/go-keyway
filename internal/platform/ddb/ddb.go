// Package ddb is the hand-written DynamoDB runtime shared by the generated
// table code in internal/gen/dynamo. Everything resource-independent lives
// here, so the generated files contain only per-table declarations:
//
//   - DB: the client plus the TABLE_PREFIX naming convention
//   - attribute codecs (S, N, Bool, Time, UUID and Decoder)
//   - conditional writes (Write) and their sentinel errors, usable alone or
//     in one TransactWriteItems call (Transact)
//   - paged index queries that return exactly the requested number of
//     items (IndexQuery)
//   - EnsureTables for DynamoDB Local
//
// Repositories (internal/repository/dynamo) map ErrItemExists and
// ErrItemNotFound to domain errors; nothing here knows about domain.
package ddb

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// API is the part of *dynamodb.Client the runtime uses.
type API interface {
	GetItem(ctx context.Context, in *dynamodb.GetItemInput, optFns ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error)
	PutItem(ctx context.Context, in *dynamodb.PutItemInput, optFns ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error)
	DeleteItem(ctx context.Context, in *dynamodb.DeleteItemInput, optFns ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error)
	Query(ctx context.Context, in *dynamodb.QueryInput, optFns ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error)
	Scan(ctx context.Context, in *dynamodb.ScanInput, optFns ...func(*dynamodb.Options)) (*dynamodb.ScanOutput, error)
	BatchWriteItem(ctx context.Context, in *dynamodb.BatchWriteItemInput, optFns ...func(*dynamodb.Options)) (*dynamodb.BatchWriteItemOutput, error)
	TransactWriteItems(ctx context.Context, in *dynamodb.TransactWriteItemsInput, optFns ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error)
	CreateTable(ctx context.Context, in *dynamodb.CreateTableInput, optFns ...func(*dynamodb.Options)) (*dynamodb.CreateTableOutput, error)
	DescribeTable(ctx context.Context, in *dynamodb.DescribeTableInput, optFns ...func(*dynamodb.Options)) (*dynamodb.DescribeTableOutput, error)
}

var _ API = (*dynamodb.Client)(nil)

// DB is what generated table handles need: a client and the naming
// convention. Build it with awsclient.NewDynamo (internal/platform/awsclient).
type DB struct {
	// API is the DynamoDB client.
	API API
	// Prefix is TABLE_PREFIX, e.g. "go-keyway-dev". The physical name of
	// a table is "<Prefix>-<logical name>", the same name infra/ gives it.
	Prefix string
	// Local is true when API talks to DynamoDB Local. Only then may
	// EnsureTables create tables; on AWS tables are managed by infra/.
	Local bool
}

// Table returns the physical name of a logical table:
// Table("bookmarks") = "go-keyway-dev-bookmarks".
func (db DB) Table(logical string) string { return db.Prefix + "-" + logical }

// Sentinel errors returned by the generated table code. Repositories map
// them to domain errors (see internal/repository/dynamo).
var (
	// ErrItemExists means a create found an item with the same key
	// (condition attribute_not_exists failed).
	ErrItemExists = errors.New("ddb: item already exists")
	// ErrItemNotFound means a get found no item, or a replace or delete
	// found no item with the key (condition attribute_exists failed).
	ErrItemNotFound = errors.New("ddb: item not found")
)
