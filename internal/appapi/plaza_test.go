package appapi

import "testing"

func TestPlazaTab33Usable(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"missing tab 33", `{"tab_item":[{"tab_type":2,"cell_data":[{"show_type":339,"post_data":[{"post_id":"x"}]}]}]}`, false},
		{"tab 33 empty cells", `{"tab_item":{"tab_type":33,"cell_data":[]}}`, false},
		{"tab 33 with cells", `{"tab_item":[{"tab_type":33,"cell_data":[{"show_type":384}]}]}`, true},
	}
	for _, tc := range cases {
		data, err := parseJSONObjectBytes([]byte(tc.raw))
		if err != nil {
			t.Fatalf("%s: parse fixture: %v", tc.name, err)
		}
		if got := plazaTab33Usable(data); got != tc.want {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
	if plazaTab33Usable(nil) {
		t.Fatal("nil data must not be usable")
	}
}
