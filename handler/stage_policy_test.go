package handler

import (
	"encoding/json"
	"testing"
)

func TestJSONValuePresent(t *testing.T) {
	tests := []struct {
		raw  string
		want bool
	}{
		{`null`, false}, {`""`, false}, {`"  "`, false}, {`[]`, false}, {`{}`, false},
		{`"value"`, true}, {`0`, true}, {`false`, true}, {`["x"]`, true}, {`{"id":"x"}`, true},
	}
	for _, test := range tests {
		if got := jsonValuePresent(json.RawMessage(test.raw)); got != test.want {
			t.Errorf("jsonValuePresent(%s) = %v, want %v", test.raw, got, test.want)
		}
	}
}
