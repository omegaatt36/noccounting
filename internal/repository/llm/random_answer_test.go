package llm

import (
	"encoding/json"
	"testing"
)

// FuzzReceiptAnswer reads whatever a model may answer: a receipt has to come
// out with amounts in range, or an error. The seeds run with every test.
func FuzzReceiptAnswer(f *testing.F) {
	for _, answer := range []string{
		`{"currency":"JPY","total":1280,"items":[{"name":"拉麵","price":1280}]}`,
		`{"currency":"JPY","total":0,"items":[{"name":"拉麵","price":1280.5},{"name":"割引","price":-100}]}`,
		`{"currency":"JPY","total":1e300,"items":[{"name":"拉麵","price":1e300}]}`,
		`{"currency":"JPY","total":-1e300,"items":[{"name":"拉麵","price":-1e300}]}`,
		`{"currency":"円","total":9e15,"items":[{"name":"","price":1e12},{"name":"","price":1.1e12}]}`,
		`{"currency":"TWD","items":null}`,
		`{}`,
	} {
		f.Add(answer)
	}
	f.Fuzz(func(t *testing.T, answer string) {
		var response receiptResponse
		if err := json.Unmarshal([]byte(answer), &response); err != nil {
			t.Skip()
		}
		analysis, err := response.toDomain()
		if err != nil {
			return
		}
		if len(analysis.Items) != len(response.Items) {
			t.Errorf("%d lines became %d", len(response.Items), len(analysis.Items))
		}
		for _, item := range analysis.Items {
			if item.Price > maxAmount || item.Price < -maxAmount {
				t.Errorf("a line costs %d, want at most %d either way", item.Price, int64(maxAmount))
			}
		}
		if most := uint64(maxAmount) * uint64(max(1, len(analysis.Items))); analysis.Total > most {
			t.Errorf("the total is %d for %d lines", analysis.Total, len(analysis.Items))
		}
	})
}
