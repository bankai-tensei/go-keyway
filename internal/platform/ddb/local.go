package ddb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// EnsureTables is for DynamoDB Local only. On AWS, tables belong to infra/
// (CDK) and it refuses to run: db.Local must be true.

// errNotLocal is returned when EnsureTables is called on AWS.
var errNotLocal = errors.New("ddb: refusing to run against AWS (DB.Local is false); tables on AWS are managed by infra/")

// tableWait bounds how long EnsureTables waits for a table to be ACTIVE.
const tableWait = 2 * time.Minute

// EnsureTables creates every table in inputs that does not exist yet and
// waits until all are ACTIVE. A table that exists with a different key
// schema or index set is an error (the declaration changed since it was
// created: restart DynamoDB Local with `docker compose down -v`).
// Pass the generated dynamo.CreateTableInputs(db).
func EnsureTables(ctx context.Context, db DB, inputs ...*dynamodb.CreateTableInput) error {
	if !db.Local {
		return errNotLocal
	}
	for _, in := range inputs {
		name := aws.ToString(in.TableName)
		out, err := db.API.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: in.TableName})
		switch {
		case err == nil:
			if diff := schemaDiff(in, out.Table); diff != "" {
				return fmt.Errorf("ddb: table %s exists with a different schema (%s); recreate it, e.g. `docker compose down -v`", name, diff)
			}
		case isNotFound(err):
			if _, err := db.API.CreateTable(ctx, in); err != nil {
				if _, inUse := errors.AsType[*types.ResourceInUseException](err); !inUse {
					return fmt.Errorf("ddb: create table %s: %w", name, err)
				}
			}
		default:
			return fmt.Errorf("ddb: describe table %s: %w", name, err)
		}
		if err := dynamodb.NewTableExistsWaiter(db.API).Wait(ctx, &dynamodb.DescribeTableInput{TableName: in.TableName}, tableWait); err != nil {
			return fmt.Errorf("ddb: wait for table %s: %w", name, err)
		}
	}
	return nil
}

// schemaDiff compares the parts of a table that cannot change in place.
func schemaDiff(want *dynamodb.CreateTableInput, got *types.TableDescription) string {
	if got == nil {
		return "no description"
	}
	if a, b := keys(want.KeySchema), keys(got.KeySchema); a != b {
		return fmt.Sprintf("key schema %s, declared %s", b, a)
	}
	wantIx := map[string]string{}
	for _, g := range want.GlobalSecondaryIndexes {
		wantIx[aws.ToString(g.IndexName)] = keys(g.KeySchema)
	}
	gotIx := map[string]string{}
	for _, g := range got.GlobalSecondaryIndexes {
		gotIx[aws.ToString(g.IndexName)] = keys(g.KeySchema)
	}
	if a, b := indexList(wantIx), indexList(gotIx); a != b {
		return fmt.Sprintf("indexes %s, declared %s", b, a)
	}
	return ""
}

func keys(ks []types.KeySchemaElement) string {
	parts := make([]string, len(ks))
	for i, k := range ks {
		parts[i] = aws.ToString(k.AttributeName) + ":" + string(k.KeyType)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func indexList(m map[string]string) string {
	parts := make([]string, 0, len(m))
	for name, ks := range m {
		parts = append(parts, name+ks)
	}
	slices.Sort(parts)
	return "{" + strings.Join(parts, " ") + "}"
}
