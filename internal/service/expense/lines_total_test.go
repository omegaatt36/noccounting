package expense

import (
	"encoding/json"
	"errors"
	"flag"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
)

// randomLines are up to eleven lines, some of them discounts, free or worth a
// single unit, each for one person or for everyone.
func randomLines(random *rand.Rand, highest int64) []domain.ReceiptItem {
	lines := make([]domain.ReceiptItem, random.IntN(12))
	for i := range lines {
		price := 1 + random.Int64N(highest)
		switch random.IntN(12) {
		case 0:
			price = -price
		case 1:
			price = 0
		case 2:
			price = 1
		}
		lines[i] = domain.ReceiptItem{Name: "品", Price: price}
		if person := random.IntN(4); person < 3 {
			lines[i].ParticipantIDs = []string{[]string{"3", "8", "9"}[person]}
		}
	}
	return lines
}

// randomTotal is around what the lines come to, as tax, a discount or a
// misread price would leave it.
func randomTotal(random *rand.Rand, sum uint64) uint64 {
	if sum == 0 || random.IntN(4) == 0 {
		return max(1, sum)
	}
	return 1 + random.Uint64N(2*sum)
}

func addUp(t *testing.T, lines []domain.ReceiptItem) uint64 {
	t.Helper()
	var sum uint64
	for _, line := range lines {
		if line.Price < 0 {
			t.Fatalf("a line costs %d: %v", line.Price, lines)
		}
		sum += uint64(line.Price)
	}
	return sum
}

func TestLines_AlwaysAddUpToTheTotal(t *testing.T) {
	for _, highest := range []int64{3, 50, 5000, 1e12} {
		random := rand.New(rand.NewPCG(uint64(highest), 0))
		for range 20000 {
			items := randomLines(random, highest)
			analysis := &domain.ReceiptAnalysis{Items: items}
			analysis.Total = randomTotal(random, analysis.ItemsTotal())
			given := slices.Clone(items)

			assigned, _, err := AssignedLines(items, analysis.Total)
			switch {
			case analysis.ItemsTotal() == 0:
				if !errors.Is(err, domain.ErrReceiptWithoutItems) {
					t.Fatalf("AssignedLines(%v) error = %v, want ErrReceiptWithoutItems", items, err)
				}
				continue
			case err != nil:
				if !analysis.ItemsExceedTotal() {
					t.Fatalf("AssignedLines(%v, %d) error = %v for lines within the total", items, analysis.Total, err)
				}
			case addUp(t, assigned) != analysis.Total:
				t.Fatalf("AssignedLines(%v, %d) = %v, which is not the total", items, analysis.Total, assigned)
			}

			if whole := WholeLines(items, analysis.Total); addUp(t, whole) != analysis.Total {
				t.Fatalf("WholeLines(%v, %d) = %v, which is not the total", items, analysis.Total, whole)
			}

			if !analysis.ItemsExceedTotal() {
				split, _ := splitLines(analysis, domain.CategoryFood)
				if addUp(t, split) != analysis.Total {
					t.Fatalf("splitLines(%v, %d) = %v, which is not the total", items, analysis.Total, split)
				}
			}

			if !slices.EqualFunc(items, given, func(a, b domain.ReceiptItem) bool { return a.Price == b.Price }) {
				t.Fatalf("the receipt's own lines changed from %v to %v", given, items)
			}
		}
	}
}

var update = flag.Bool("update", false, "write the receipts the Mini App's tests compare its preview with")

// previewFixture is read by web/ts/preview.test.mjs too.
const previewFixture = "../../../web/ts/testdata/assigned-lines.json"

type previewCase struct {
	Lines []previewLine `json:"lines"`
	Total uint64        `json:"total"`
	// Refused is for lines the server does not give out to people.
	Refused bool `json:"refused"`
	// Owes is what each of 3, 8 and 9 comes to, a shared line in equal parts.
	Owes map[string]float64 `json:"owes,omitempty"`
}

type previewLine struct {
	Price int64  `json:"price"`
	Owner string `json:"owner,omitempty"`
}

// TestPreviewFixture_IsWhatTheServerDoes keeps the Mini App's own arithmetic,
// which shows what each person comes to before the receipt is sent, in step with
// AssignedLines. After changing that, run this with -update and see what the
// Mini App's tests say.
func TestPreviewFixture_IsWhatTheServerDoes(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 0))
	cases := make([]previewCase, 0, 300)
	for len(cases) < cap(cases) {
		items := randomLines(random, 3000)
		analysis := &domain.ReceiptAnalysis{Items: items}
		priced := len(slices.DeleteFunc(slices.Clone(items), func(item domain.ReceiptItem) bool { return item.Price <= 0 }))
		if priced < 2 {
			continue
		}
		analysis.Total = randomTotal(random, analysis.ItemsTotal())

		one := previewCase{Total: analysis.Total}
		for _, item := range items {
			line := previewLine{Price: item.Price}
			if len(item.ParticipantIDs) > 0 {
				line.Owner = item.ParticipantIDs[0]
			}
			one.Lines = append(one.Lines, line)
		}
		assigned, _, err := AssignedLines(items, analysis.Total)
		if one.Refused = err != nil; !one.Refused {
			one.Owes = map[string]float64{}
			for _, line := range assigned {
				people := line.ParticipantIDs
				if len(people) == 0 {
					people = []string{"3", "8", "9"}
				}
				for _, person := range people {
					one.Owes[person] += float64(line.Price) / float64(len(people))
				}
			}
		}
		cases = append(cases, one)
	}
	// One receipt to a line, so that a change shows which ones it moved.
	want := []byte("[")
	for i, one := range cases {
		raw, err := json.Marshal(one)
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			want = append(want, ',')
		}
		want = append(append(want, '\n'), raw...)
	}
	want = append(want, "\n]\n"...)

	if *update {
		if err := os.WriteFile(previewFixture, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(previewFixture)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("%s is out of date; run this test with -update", previewFixture)
	}
}
