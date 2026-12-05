package main

import "testing"

func TestMatchPrefix(t *testing.T) {
	cases := []struct {
		uri, prefix string
		want        bool
	}{
		{"/api/notes", "/api", true},
		{"/api", "/api", true},
		{"/api/notes", "/api/", true},
		{"/api", "/api/", true},
		{"/apiv2/notes", "/api", false},
		{"/api-docs", "/api", false},
		{"/notes", "/", true},
		{"/notes", "", true},
		{"/notes", "/api", false},
	}
	for _, tc := range cases {
		if got := matchPrefix(tc.uri, tc.prefix); got != tc.want {
			t.Errorf("matchPrefix(%q, %q) = %v, want %v", tc.uri, tc.prefix, got, tc.want)
		}
	}
}
