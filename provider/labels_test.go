package provider

import (
	"slices"
	"testing"
)

func TestParseIssueLabels(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"empty", "", nil},
		{"whitespace and empty items", "  , ,", nil},
		{"plain csv", "bug,help wanted", []string{"bug", "help wanted"}},
		{"trims and drops empties", " bug , , help wanted ,, ", []string{"bug", "help wanted"}},
		{"quoted comma stays one label", `"a,b", c`, []string{"a,b", "c"}},
		{"quoted literal quote", `"a""b",c`, []string{`a"b`, "c"}},
		{"strips outer quotes with trailing whitespace", `"x" , y`, []string{"x", "y"}},
		{"leading whitespace before quote is literal", ` "x", y`, []string{`"x"`, "y"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseIssueLabels(tc.raw); !slices.Equal(got, tc.want) {
				t.Fatalf("ParseIssueLabels(%q) = %#v, want %#v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestNormalizeIssueLabels(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", ""},
		{"empty items", " , , ", ""},
		{"trims", "bug, help wanted", "bug,help wanted"},
		{"quotes and empties", `"bug","a,b",,c`, "bug,a,b,c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeIssueLabels(tc.raw); got != tc.want {
				t.Fatalf("NormalizeIssueLabels(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}
