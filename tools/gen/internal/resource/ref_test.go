package resource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Like readonly_test.go, these tests do not use the samples, so they stay
// after gen remove-samples (make test-gen runs reference fields end to end).

func TestRefFields(t *testing.T) {
	fields, err := ParseFields("room_id:uuid:ref=rooms, host_id:uuid?:ref=people,title:string")
	if err != nil {
		t.Fatal(err)
	}
	if fields[0].Ref != "rooms" || fields[0].Nullable || fields[1].Ref != "people" || !fields[1].Nullable || fields[2].Ref != "" {
		t.Errorf("fields = %+v", fields)
	}
	if s := FormatFields(fields); s != "room_id:uuid:ref=rooms,host_id:uuid?:ref=people,title:string" {
		t.Errorf("FormatFields = %q", s)
	}
	// The stores know the type only.
	if fields[1].Spec() != "uuid?" {
		t.Errorf("Spec = %q, want uuid?", fields[1].Spec())
	}
	r, err := New(Spec{Name: "reservations", Store: StorePG, Fields: "room_id:uuid:ref=rooms,starts_at:time"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.RefFields()) != 1 || r.RefIndexMigrationName(r.Fields[0]) != "create_reservations_room_id_idx" || r.RefFunc(r.Fields[0]) != "reservationRoomID" {
		t.Errorf("RefFields %d, index migration %q, RefFunc %q", len(r.RefFields()), r.RefIndexMigrationName(r.Fields[0]), r.RefFunc(r.Fields[0]))
	}
}

func TestInvalidRefFields(t *testing.T) {
	for spec, want := range map[string]string{
		"room_id:ref=rooms":                     "write room_id:uuid:ref=rooms",
		"room_id:ref(rooms)":                    "write room_id:uuid:ref=rooms",
		"room_id:uuid:ref(rooms)":               "write the reference as ref=rooms (no parentheses",
		"room_id:string:ref=rooms":              "its type is uuid: write room_id:uuid:ref=rooms",
		"room_id:uuid:ref=Rooms":                "plural snake_case",
		"room_id:uuid:ref=rooms:ref=halls":      "more than one ref=",
		"room_id:uuid:readonly:ref=rooms,x:int": "cannot be :readonly",
		"x:int:readonly:readonly,y:int":         ":readonly appears twice",
	} {
		_, err := ParseFields(spec)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseFields(%q) = %v, want %q", spec, err, want)
		}
	}
	if _, err := New(Spec{Name: "categories", Store: StorePG, Fields: "parent_id:uuid?:ref=categories"}); err == nil || !strings.Contains(err.Error(), "cannot reference itself") {
		t.Errorf("self reference: %v", err)
	}
}

// resolveRefs finds the referenced resource in the tree and refuses one
// that does not exist, is named by its singular, or lacks what the
// generated code uses.
func TestResolveRefs(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/repository/contracttest/room.go", "package contracttest\n\nfunc RoomHarness() {}\n")
	write("internal/handler/room.go", "package handler\n\n// RoomHandler serves /rooms.\ntype RoomHandler struct{}\n")
	write(AppPath, "package app\n\nfunc f() {\n\troomRepo := 1\n}\n")
	write("internal/service/servicetest/room.go", "package servicetest\n\nfunc Room(id uuid.UUID, n int) domain.Room {\n}\n")

	resolve := func(fields string) (*Resource, error) {
		r, err := New(Spec{Name: "reservations", Store: StoreDynamo, Fields: fields})
		if err != nil {
			t.Fatal(err)
		}
		return r, resolveRefs(root, r)
	}
	r, err := resolve("room_id:uuid:ref=rooms,backup_room_id:uuid?:ref=rooms")
	if err != nil {
		t.Fatal(err)
	}
	if tg := r.Fields[0].Target; tg == nil || tg.Go != "Room" || tg.Var != "rooms" || tg.Lower != "room" {
		t.Errorf("Target = %+v", tg)
	}
	if ps := r.Parents(); len(ps) != 1 {
		t.Errorf("Parents = %d, want 1 (two fields, one resource)", len(ps))
	}
	if w := r.wiring()[4].line; w != "reservationService := service.NewReservationService(reservationRepo, service.NoTx{}, service.Now, service.NewID, roomRepo)" {
		t.Errorf("app-services line = %q", w)
	}

	for fields, want := range map[string]string{
		"room_id:uuid:ref=halls": "there is no resource halls (existing: rooms); generate it first",
		"room_id:uuid:ref=room":  "name it by its plural, as gen resource does: ref=rooms",
	} {
		if _, err := resolve(fields); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("resolve(%q) = %v, want %q", fields, err, want)
		}
	}
	write(AppPath, "package app\n")
	write("internal/service/servicetest/room.go", "package servicetest\n")
	_, err = resolve("room_id:uuid:ref=rooms")
	for _, want := range []string{"has no variable roomRepo", "has no func Room(id uuid.UUID, n int) domain.Room"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("resolve without the wiring and the seed = %v, want %q", err, want)
		}
	}
}
