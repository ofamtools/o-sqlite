package values_test

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"ofam.dev/o-sqlite/subsystems/values"
)

func TestRowDiffEncodesUnambiguousSQLiteValues(t *testing.T) {
	row := values.RowDiff{
		Key: []any{int64(math.MaxInt64)}, Kind: values.DiffChanged,
		Left:  map[string]any{"blob": []byte{0xff}, "text": "/w==", "invalid": "\xff", "real": math.Inf(1)},
		Right: map[string]any{"blob": []byte{}, "number": int64(3), "missingValue": nil},
	}
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"key":[{"sqliteType":"integer","value":"9223372036854775807"}]`,
		`"blob":{"sqliteType":"blob-base64","value":"/w=="}`,
		`"blob":{"sqliteType":"blob-base64","value":""}`,
		`"text":"/w=="`, `"invalid":{"sqliteType":"text-base64","value":"/w=="}`,
		`"real":{"sqliteType":"real","value":"+Inf"}`, `"number":3`, `"missingValue":null`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("JSON %s is missing %s", data, want)
		}
	}
	if got := values.CellText(values.DiffCell([]byte{0xff})); got != "X'ff'" {
		t.Errorf("blob cell text = %q", got)
	}
}
