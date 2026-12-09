package names

import "testing"

func TestGo(t *testing.T) {
	for in, want := range map[string]string{
		"id":         "ID",
		"url":        "URL",
		"read_at":    "ReadAt",
		"owner_id":   "OwnerID",
		"bookmarks":  "Bookmarks",
		"api_key":    "APIKey",
		"list":       "List",
		"created_at": "CreatedAt",
		"v2_count":   "V2Count",
		"utf8_name":  "UTF8Name",
		"ip":         "IP",
		"db_ts":      "DBTS",
	} {
		if got := Go(in); got != want {
			t.Errorf("Go(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLowerGo(t *testing.T) {
	for in, want := range map[string]string{
		"note":         "note",
		"api_key":      "apiKey",
		"url_id":       "urlID",
		"user_profile": "userProfile",
		"ip":           "ip",
	} {
		if got := LowerGo(in); got != want {
			t.Errorf("LowerGo(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsSnake(t *testing.T) {
	for _, s := range []string{"id", "read_at", "a1", "v2_count", "utf8"} {
		if !IsSnake(s) {
			t.Errorf("IsSnake(%q) = false", s)
		}
	}
	for _, s := range []string{"", "ID", "readAt", "_a", "a_", "a__b", "1a", "a-b", "a1b", "a_1"} {
		if IsSnake(s) {
			t.Errorf("IsSnake(%q) = true", s)
		}
	}
}

func TestSingular(t *testing.T) {
	for in, want := range map[string]string{
		"notes":         "note",
		"bookmarks":     "bookmark",
		"widgets":       "widget",
		"user_profiles": "user_profile",
		"categories":    "category",
		"addresses":     "address",
		"statuses":      "status",
		"boxes":         "box",
		"api_keys":      "api_key",
		"people":        "person",
	} {
		got, ok := Singular(in)
		if !ok || got != want {
			t.Errorf("Singular(%q) = %q, %v; want %q, true", in, got, ok, want)
		}
	}
	for _, in := range []string{"news", "series", "data_news", "note", "campus", "metadata", "equipment"} {
		if got, ok := Singular(in); ok {
			t.Errorf("Singular(%q) = %q, true; want not derivable", in, got)
		}
	}
}

func TestArticle(t *testing.T) {
	for in, want := range map[string]string{
		"note": "a", "item": "an", "api key": "an", "user": "a", "update": "an", "unit": "a", "bookmark": "a",
	} {
		if got := Article(in); got != want {
			t.Errorf("Article(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReserved(t *testing.T) {
	if !IsGoReserved("type") || !IsGoReserved("string") || IsGoReserved("note") {
		t.Error("IsGoReserved")
	}
	if !IsSQLReserved("user") || !IsSQLReserved("order") || IsSQLReserved("title") {
		t.Error("IsSQLReserved")
	}
}
