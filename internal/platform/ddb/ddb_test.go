package ddb

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
)

func TestTimeEncoding(t *testing.T) {
	ts := time.Date(2025, 3, 4, 5, 6, 7, 123456789, time.FixedZone("JST", 9*3600))
	s := FormatTime(ts)
	if s != "2025-03-03T20:06:07.123456Z" {
		t.Fatalf("FormatTime = %q", s)
	}
	// Fixed width, so string order is time order.
	if a, b := FormatTime(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)), FormatTime(time.Date(2025, 1, 1, 0, 0, 0, 1000, time.UTC)); len(a) != len(b) || a >= b {
		t.Errorf("not fixed-width ordered: %q, %q", a, b)
	}
	d := NewDecoder(map[string]types.AttributeValue{"t": Time(ts)})
	got := d.Time("t")
	if d.Err() != nil || !got.Equal(ts.Truncate(time.Microsecond)) || got.Location() != time.UTC {
		t.Errorf("round trip = %v (%v), err %v", got, got.Location(), d.Err())
	}
}

// The Encoder refuses exactly the times the Decoder cannot read back, so
// an item is never written in a form its own Get would fail on.
func TestEncoderRefusesUnreadableTimes(t *testing.T) {
	for _, tc := range []struct {
		t  time.Time
		ok bool
	}{
		{time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC), true},
		{time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC), true},
		{time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("", -(23*3600+59*60))), false}, // year 10000 in UTC
		{time.Date(-1, 1, 1, 0, 0, 0, 0, time.UTC), false},
	} {
		var e Encoder
		av := e.Time("t", tc.t)
		d := NewDecoder(map[string]types.AttributeValue{"t": av})
		got := d.Time("t")
		if tc.ok {
			if e.Err() != nil || d.Err() != nil || !got.Equal(tc.t) {
				t.Errorf("%v: encode err %v, decode %v err %v", tc.t, e.Err(), got, d.Err())
			}
			continue
		}
		if e.Err() == nil || !strings.Contains(e.Err().Error(), `attribute "t"`) {
			t.Errorf("%v: Encoder.Err() = %v, want an error naming the attribute", tc.t, e.Err())
		}
		if d.Err() == nil {
			t.Errorf("%v: the Decoder read %v back; the Encoder refused a readable time", tc.t, got)
		}
	}
}

func TestWriteWithErrSkipsDynamoDB(t *testing.T) {
	calls := 0
	api := &fakeAPI{put: func(*dynamodb.PutItemInput) error { calls++; return nil }}
	boom := errors.New("boom")
	if err := CreateWrite("tbl", "id", nil).WithErr(boom).Do(t.Context(), api); !errors.Is(err, boom) {
		t.Errorf("Do = %v, want boom", err)
	}
	if err := Transact(t.Context(), api, ReplaceWrite("tbl", "id", nil).WithErr(boom)); !errors.Is(err, boom) {
		t.Errorf("Transact = %v, want boom", err)
	}
	if calls != 0 {
		t.Errorf("DynamoDB was called %d times", calls)
	}
	if err := CreateWrite("tbl", "id", nil).WithErr(nil).Do(t.Context(), api); err != nil || calls != 1 {
		t.Errorf("WithErr(nil): Do = %v, calls %d", err, calls)
	}
}

func TestDecoderRoundTrip(t *testing.T) {
	id := uuid.MustParse("01890a5d-ac96-774b-bcce-b302099a8057")
	ts := time.Date(2025, 1, 2, 3, 4, 5, 6000, time.UTC)
	m := map[string]types.AttributeValue{
		"s": S("x"), "n": N(-42), "b": Bool(true), "t": Time(ts), "u": UUID(id),
		"null": &types.AttributeValueMemberNULL{Value: true},
	}
	d := NewDecoder(m)
	if d.String("s") != "x" || d.Int("n") != -42 || !d.Bool("b") || !d.Time("t").Equal(ts) || d.UUID("u") != id {
		t.Error("required values did not round-trip")
	}
	if p := d.StringPtr("s"); p == nil || *p != "x" {
		t.Error("StringPtr")
	}
	if p := d.IntPtr("n"); p == nil || *p != -42 {
		t.Error("IntPtr")
	}
	if p := d.BoolPtr("b"); p == nil || !*p {
		t.Error("BoolPtr")
	}
	if p := d.TimePtr("t"); p == nil || !p.Equal(ts) {
		t.Error("TimePtr")
	}
	if p := d.UUIDPtr("u"); p == nil || *p != id {
		t.Error("UUIDPtr")
	}
	if d.StringPtr("missing") != nil || d.TimePtr("null") != nil || d.UUIDPtr("null") != nil {
		t.Error("missing or NULL nullable attributes must decode as nil")
	}
	if err := d.Err(); err != nil {
		t.Errorf("Err = %v", err)
	}
}

func TestDecoderErrors(t *testing.T) {
	d := NewDecoder(map[string]types.AttributeValue{
		"wrongtype": N(1),
		"badint":    &types.AttributeValueMemberN{Value: "1.5"},
		"badtime":   S("2025-01-02T03:04:05Z"),
		"baduuid":   S("01890A5D-AC96-774B-BCCE-B302099A8057"),
		"bool":      S("true"),
	})
	d.String("wrongtype")
	d.Int("badint")
	d.Time("badtime")
	d.UUID("baduuid")
	d.Bool("bool")
	d.String("absent")
	err := d.Err()
	if err == nil {
		t.Fatal("want errors")
	}
	for _, want := range []string{
		`"wrongtype": want type S`, `"badint": "1.5" is not an int64`, `"badtime"`, `"baduuid"`,
		`"bool": want type BOOL`, `"absent": missing`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

// fakeAPI records calls and returns canned results. Unused methods panic.
type fakeAPI struct {
	API
	put      func(*dynamodb.PutItemInput) error
	transact func(*dynamodb.TransactWriteItemsInput) error
	pages    []*dynamodb.QueryOutput
	queries  []*dynamodb.QueryInput
}

func (f *fakeAPI) PutItem(_ context.Context, in *dynamodb.PutItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error) {
	return &dynamodb.PutItemOutput{}, f.put(in)
}

func (f *fakeAPI) TransactWriteItems(_ context.Context, in *dynamodb.TransactWriteItemsInput, _ ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error) {
	return &dynamodb.TransactWriteItemsOutput{}, f.transact(in)
}

func (f *fakeAPI) Query(_ context.Context, in *dynamodb.QueryInput, _ ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error) {
	cp := *in
	f.queries = append(f.queries, &cp)
	out := f.pages[0]
	f.pages = f.pages[1:]
	return out, nil
}

func TestWriteDo(t *testing.T) {
	var got *dynamodb.PutItemInput
	api := &fakeAPI{put: func(in *dynamodb.PutItemInput) error {
		got = in
		return &types.ConditionalCheckFailedException{Message: aws.String("no")}
	}}
	err := CreateWrite("tbl", "id", map[string]types.AttributeValue{"id": S("a")}).Do(t.Context(), api)
	if !errors.Is(err, ErrItemExists) {
		t.Errorf("Do = %v, want ErrItemExists", err)
	}
	if aws.ToString(got.ConditionExpression) != "attribute_not_exists(#pk)" || got.ExpressionAttributeNames["#pk"] != "id" {
		t.Errorf("condition = %q %v", aws.ToString(got.ConditionExpression), got.ExpressionAttributeNames)
	}
	err = ReplaceWrite("tbl", "id", nil).Do(t.Context(), api)
	if !errors.Is(err, ErrItemNotFound) {
		t.Errorf("replace Do = %v, want ErrItemNotFound", err)
	}
	other := errors.New("throttled")
	api.put = func(*dynamodb.PutItemInput) error { return other }
	if err := ReplaceWrite("tbl", "id", nil).Do(t.Context(), api); !errors.Is(err, other) || errors.Is(err, ErrItemNotFound) {
		t.Errorf("other error = %v", err)
	}
	if err := (Write{}).Do(t.Context(), api); err == nil {
		t.Error("empty Write succeeded")
	}
}

func TestTransactMapsCancellationReasons(t *testing.T) {
	api := &fakeAPI{transact: func(in *dynamodb.TransactWriteItemsInput) error {
		if len(in.TransactItems) != 2 {
			t.Errorf("sent %d items", len(in.TransactItems))
		}
		return &types.TransactionCanceledException{CancellationReasons: []types.CancellationReason{
			{Code: aws.String("None")}, {Code: aws.String("ConditionalCheckFailed")},
		}}
	}}
	err := Transact(t.Context(), api,
		CreateWrite("tbl", "id", nil),
		DeleteWrite("tbl", "id", nil),
	)
	txErr, ok := errors.AsType[*TxConditionError](err)
	if !ok || txErr.Index != 1 || !errors.Is(err, ErrItemNotFound) {
		t.Errorf("Transact = %v, want TxConditionError{Index: 1} matching ErrItemNotFound", err)
	}
	if err := Transact(t.Context(), api); err != nil {
		t.Errorf("empty Transact = %v", err)
	}
	api.transact = func(*dynamodb.TransactWriteItemsInput) error {
		return &types.TransactionCanceledException{CancellationReasons: []types.CancellationReason{{Code: aws.String("TransactionConflict")}}}
	}
	if err := Transact(t.Context(), api, CreateWrite("tbl", "id", nil)); err == nil || errors.Is(err, ErrItemExists) {
		t.Errorf("conflict = %v, want a non-sentinel error", err)
	}
}

func TestIndexQueryFollowsShortPages(t *testing.T) {
	item := func(i int64) map[string]types.AttributeValue { return map[string]types.AttributeValue{"n": N(i)} }
	lek := map[string]types.AttributeValue{"k": S("x")}
	api := &fakeAPI{pages: []*dynamodb.QueryOutput{
		{Items: []map[string]types.AttributeValue{item(1)}, LastEvaluatedKey: lek},
		{Items: nil, LastEvaluatedKey: lek}, // an empty page that is not the end
		{Items: []map[string]types.AttributeValue{item(2), item(3)}, LastEvaluatedKey: lek},
	}}
	q := IndexQuery{Table: "t", Index: "ix", PKAttr: "p", PK: S("all"), SKAttr: "id", After: S("z"), Limit: 3}
	items, err := q.Run(t.Context(), api)
	if err != nil || len(items) != 3 {
		t.Fatalf("Run = %d items, %v; want 3", len(items), err)
	}
	if n := len(api.queries); n != 3 {
		t.Fatalf("%d Query calls, want 3", n)
	}
	first := api.queries[0]
	if aws.ToString(first.KeyConditionExpression) != "#pk = :pk AND #sk < :after" || aws.ToBool(first.ScanIndexForward) || aws.ToInt32(first.Limit) != 3 {
		t.Errorf("first query = %q forward=%v limit=%d", aws.ToString(first.KeyConditionExpression), aws.ToBool(first.ScanIndexForward), aws.ToInt32(first.Limit))
	}
	if aws.ToInt32(api.queries[2].Limit) != 2 || api.queries[2].ExclusiveStartKey == nil {
		t.Errorf("third query limit=%d start=%v; want the remaining 2 from LastEvaluatedKey", aws.ToInt32(api.queries[2].Limit), api.queries[2].ExclusiveStartKey)
	}

	if _, err := (IndexQuery{Limit: 0}).Run(t.Context(), api); err == nil {
		t.Error("Limit 0 accepted")
	}
	if _, err := (IndexQuery{Limit: 1, After: S("x")}).Run(t.Context(), api); err == nil {
		t.Error("After without a sort key accepted")
	}
}

func TestDBTable(t *testing.T) {
	if got := (DB{Prefix: "go-keyway-dev"}).Table("bookmarks"); got != "go-keyway-dev-bookmarks" {
		t.Errorf("Table = %q", got)
	}
}

func TestEnsureTablesRefusesAWS(t *testing.T) {
	if err := EnsureTables(t.Context(), DB{Local: false}); !errors.Is(err, errNotLocal) {
		t.Errorf("EnsureTables on AWS = %v", err)
	}
}
