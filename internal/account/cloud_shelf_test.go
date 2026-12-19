package account

import (
	"encoding/json"
	"testing"
)

func TestCloudShelfBookIdentity(t *testing.T) {
	cases := []struct {
		name     string
		raw      map[string]any
		wantID   string
		wantType string
		wantOK   bool
	}{
		{name: "novel", raw: map[string]any{"book_id": "1", "book_type": json.Number("0")}, wantID: "1", wantType: "0", wantOK: true},
		{name: "audio", raw: map[string]any{"book_id": "2", "book_type": json.Number("1")}, wantID: "2", wantType: "1", wantOK: true},
		{name: "default novel", raw: map[string]any{"book_id": "3"}, wantID: "3", wantType: "0", wantOK: true},
		{name: "video history", raw: map[string]any{"book_id": "4", "book_type": json.Number("2")}, wantOK: false},
		{name: "missing id", raw: map[string]any{"book_type": json.Number("0")}, wantOK: false},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			id, bookType, ok := cloudShelfBookIdentity(item.raw)
			if id != item.wantID || bookType != item.wantType || ok != item.wantOK {
				t.Fatalf("got (%q, %q, %v), want (%q, %q, %v)", id, bookType, ok, item.wantID, item.wantType, item.wantOK)
			}
		})
	}
}
