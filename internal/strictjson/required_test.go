package strictjson

import (
	"strings"
	"testing"
)

type requiredFixture struct {
	Count    int              `json:"count"`
	Enabled  bool             `json:"enabled"`
	Nested   requiredNested   `json:"nested"`
	Items    []requiredNested `json:"items"`
	Optional *requiredNested  `json:"optional,omitempty"`
	Ignored  string           `json:"-"`
}

type requiredNested struct {
	Zero  int    `json:"zero"`
	Label string `json:"label,omitempty"`
}

func TestRequiredNamesMatchExactly(t *testing.T) {
	type record struct {
		requiredNested
		Labels map[string]requiredNested `json:"labels"`
	}
	var result record
	// Field names are fixed, but user-defined map keys are case sensitive.
	valid := `{"zero":0,"labels":{"X":{"zero":1},"x":{"zero":2}}}`
	if err := ParseRequired([]byte(valid), &result); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`{"zero":0,"Zero":1,"labels":{}}`,
		`{"zero":0,"LABEL":"x","labels":{}}`,
		`{"zero":0,"labels":{"X":{"Zero":1,"zero":2}}}`,
	} {
		if err := ParseRequired([]byte(invalid), &result); err == nil {
			t.Errorf("accepted alias in %s", invalid)
		}
	}
}

func TestParseRequiredRetainsExplicitZeroValuesAndRecurses(t *testing.T) {
	content := []byte(`{"count":0,"enabled":false,"nested":{"zero":0},"items":[{"zero":0},{"zero":1}]}`)
	var target requiredFixture
	if err := ParseRequired(content, &target); err != nil {
		t.Fatal(err)
	}
	if target.Count != 0 || target.Enabled || target.Nested.Zero != 0 || len(target.Items) != 2 {
		t.Fatalf("unexpected required fixture: %#v", target)
	}
}

func TestParseRequiredRejectsMissingFieldsAtEveryStructDepth(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "root zero",
			content: `{"enabled":false,"nested":{"zero":0},"items":[]}`,
			want:    "$.count: required property is missing",
		},
		{
			name:    "nested zero",
			content: `{"count":0,"enabled":false,"nested":{},"items":[]}`,
			want:    "$.nested.zero: required property is missing",
		},
		{
			name:    "array element zero",
			content: `{"count":0,"enabled":false,"nested":{"zero":0},"items":[{"zero":0},{}]}`,
			want:    "$.items[1].zero: required property is missing",
		},
		{
			name:    "present optional object",
			content: `{"count":0,"enabled":false,"nested":{"zero":0},"items":[],"optional":{}}`,
			want:    "$.optional.zero: required property is missing",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var target requiredFixture
			if err := ParseRequired([]byte(test.content), &target); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("ParseRequired() error = %v, want %q", err, test.want)
			}
		})
	}
}
