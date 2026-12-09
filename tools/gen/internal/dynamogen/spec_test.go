package dynamogen

import (
	"strings"
	"testing"
)

const validSpec = `table: things
attributes:
  id: uuid
  owner_id: uuid?
  title: string
  created_at: time
key:
  pk: id
indexes:
  list:
    pk: {const: all}
    sk: id
  by_owner:
    pk: owner_id
    sk: created_at
`

func TestParseValid(t *testing.T) {
	tb, err := Parse("db/dynamo/things.yaml", []byte(validSpec))
	if err != nil {
		t.Fatal(err)
	}
	if tb.Name != "things" || tb.GoName != "Things" || tb.PK.Name != "id" || tb.SK != nil {
		t.Errorf("table = %+v", tb)
	}
	if len(tb.Attrs) != 4 || tb.Attrs[1].GoName != "OwnerID" || !tb.Attrs[1].Nullable || tb.Attrs[1].Type != TypeUUID {
		t.Errorf("attrs = %+v", tb.Attrs)
	}
	if len(tb.Indexes) != 2 {
		t.Fatalf("indexes = %+v", tb.Indexes)
	}
	list, byOwner := tb.Indexes[0], tb.Indexes[1]
	if list.PK.Const != "all" || list.PK.Attr != nil || list.SK.Name != "id" || list.ConstAttr() != "gsi_list_pk" {
		t.Errorf("list = %+v", list)
	}
	if byOwner.PK.Attr == nil || byOwner.PK.Attr.Name != "owner_id" || byOwner.SK.Name != "created_at" {
		t.Errorf("by_owner = %+v", byOwner)
	}
}

// TestParseErrors: every rule produces an error that names the file, the
// line and the key.
func TestParseErrors(t *testing.T) {
	tests := []struct {
		name string
		file string // default db/dynamo/things.yaml
		src  string
		want string
	}{
		{"not yaml", "", "table: [", "db/dynamo/things.yaml: yaml:"},
		{"not a mapping", "", "- a\n", "things.yaml:1: (top level): must be a mapping"},
		{"unknown top-level key", "", validSpec + "ttl: expires_at\n", "things.yaml:16: ttl: unknown key (allowed: table, attributes, key, indexes)"},
		{"duplicate top-level key", "", validSpec + "table: things\n", "things.yaml:16: table: duplicate key"},
		{"missing table", "", "attributes: {id: uuid}\nkey: {pk: id}\n", "things.yaml:1: table: required key is missing"},
		{"missing attributes", "", "table: things\nkey: {pk: id}\n", "things.yaml:1: attributes: required key is missing"},
		{"missing key", "", "table: things\nattributes: {id: uuid}\n", "things.yaml:1: key: required key is missing"},
		{"missing pk", "", "table: things\nattributes: {id: uuid}\nkey: {sk: id}\n", "things.yaml:3: key.pk: required key is missing"},
		{"table not snake", "db/dynamo/Things.yaml", "table: Things\nattributes: {id: uuid}\nkey: {pk: id}\n", "Things.yaml:1: table: \"Things\" must match"},
		{"table differs from file", "", "table: other\nattributes: {id: uuid}\nkey: {pk: id}\n", "things.yaml:1: table: \"other\" must equal the file name \"things\""},
		{"reserved table", "db/dynamo/dynamo.yaml", "table: dynamo\nattributes: {id: uuid}\nkey: {pk: id}\n", "dynamo.yaml:1: table: \"dynamo\" is reserved"},
		{"table not a string", "", "table: 12\nattributes: {id: uuid}\nkey: {pk: id}\n", "things.yaml:1: table: must be a non-empty string"},
		{"attributes empty", "", "table: things\nattributes: {}\nkey: {pk: id}\n", "things.yaml:2: attributes: must be a non-empty mapping"},
		{"attributes a list", "", "table: things\nattributes: [id]\nkey: {pk: id}\n", "things.yaml:2: attributes: must be a non-empty mapping"},
		{"unknown type", "", "table: things\nattributes:\n  id: uuid\n  n: float\nkey: {pk: id}\n", "things.yaml:4: attributes.n: unknown type \"float\""},
		{"type not a string", "", "table: things\nattributes:\n  id: uuid\n  n: [int]\nkey: {pk: id}\n", "things.yaml:4: attributes.n: must be a non-empty string"},
		{"duplicate attribute", "", "table: things\nattributes:\n  id: uuid\n  id: string\nkey: {pk: id}\n", "things.yaml:4: attributes.id: duplicate attribute"},
		{"attribute not snake", "", "table: things\nattributes:\n  id: uuid\n  readAt: time\nkey: {pk: id}\n", "things.yaml:4: attributes.readAt: attribute name must match"},
		{"reserved attribute prefix", "", "table: things\nattributes:\n  id: uuid\n  gsi_x: string\nkey: {pk: id}\n", "things.yaml:4: attributes.gsi_x: attribute names starting with \"gsi_\" are reserved"},
		{"go name collision", "", "table: things\nattributes:\n  id: uuid\n  i_d: string\nkey: {pk: id}\n", "things.yaml:4: attributes.i_d: Go field name ID collides with attribute \"id\""},
		{"go name collides with method", "", "table: things\nattributes:\n  id: uuid\n  marshal: string\nkey: {pk: id}\n", "things.yaml:4: attributes.marshal: Go field name Marshal collides"},
		{"unknown key subkey", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id, hash: id}\n", "things.yaml:3: key.hash: unknown key (allowed: pk, sk)"},
		{"pk not declared", "", "table: things\nattributes: {id: uuid}\nkey: {pk: uid}\n", "things.yaml:3: key.pk: attribute \"uid\" is not declared"},
		{"sk not declared", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id, sk: seq}\n", "things.yaml:3: key.sk: attribute \"seq\" is not declared"},
		{"bool key", "", "table: things\nattributes: {id: uuid, on: bool}\nkey: {pk: on}\n", "things.yaml:3: key.pk: attribute \"on\" has type bool, which cannot be a key"},
		{"nullable table key", "", "table: things\nattributes:\n  id: uuid?\nkey: {pk: id}\n", "things.yaml:4: key.pk: attribute \"id\" is nullable"},
		{"sk equals pk", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id, sk: id}\n", "things.yaml:3: key.sk: must differ from key.pk"},
		{"indexes a list", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes: [list]\n", "things.yaml:4: indexes: must be a mapping"},
		{"index not snake", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  ByID: {pk: id}\n", "things.yaml:5: indexes.ByID: index name must match"},
		{"duplicate index", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  a: {pk: id}\n  a: {pk: id}\n", "things.yaml:6: indexes.a: duplicate index"},
		{"index unknown key", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  a: {pk: id, projection: all}\n", "things.yaml:5: indexes.a.projection: unknown key (allowed: pk, sk)"},
		{"index missing pk", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  a: {sk: id}\n", "things.yaml:5: indexes.a.pk: required key is missing"},
		{"index pk not declared", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  a: {pk: owner}\n", "things.yaml:5: indexes.a.pk: attribute \"owner\" is not declared"},
		{"index sk not declared", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  a: {pk: id, sk: at}\n", "things.yaml:5: indexes.a.sk: attribute \"at\" is not declared"},
		{"index sk equals pk", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  a: {pk: id, sk: id}\n", "things.yaml:5: indexes.a.sk: must differ from the index pk"},
		{"index bool key", "", "table: things\nattributes: {id: uuid, on: bool}\nkey: {pk: id}\nindexes:\n  a: {pk: on}\n", "things.yaml:5: indexes.a.pk: attribute \"on\" has type bool"},
		{"const unknown key", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  a: {pk: {value: all}}\n", "things.yaml:5: indexes.a.pk.value: unknown key (allowed: const)"},
		{"const empty", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  a: {pk: {const: \"\"}}\n", "things.yaml:5: indexes.a.pk.const: must be a non-empty string"},
		{"const bad chars", "", "table: things\nattributes: {id: uuid}\nkey: {pk: id}\nindexes:\n  a: {pk: {const: \"a b\"}}\n", "things.yaml:5: indexes.a.pk.const: \"a b\" must match"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := tt.file
			if file == "" {
				file = "db/dynamo/things.yaml"
			}
			_, err := Parse(file, []byte(tt.src))
			if err == nil {
				t.Fatalf("Parse succeeded, want error containing %q", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error:\n%v\nwant it to contain:\n%s", err, tt.want)
			}
		})
	}
}

func TestParseReportsEveryProblem(t *testing.T) {
	src := "table: things\nattributes:\n  id: uuid\n  n: float\nkey: {pk: uid}\nextra: 1\n"
	_, err := Parse("db/dynamo/things.yaml", []byte(src))
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"attributes.n: unknown type", "key.pk: attribute \"uid\"", "extra: unknown key"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}
