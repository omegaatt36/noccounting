package trek

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

// testdata/trek_ticket_split.json holds receipts split by TREK's own
// splitTicketLines (shared/src/money/money.ts at v5.3.0, run under Node):
// random lines in whole and decimal prices, each for one person, two, three
// or nobody, with the shares and total TREK worked out for them.
func TestSplitTicketLines_MatchesTREKsOwnSplit(t *testing.T) {
	raw, err := os.ReadFile("testdata/trek_ticket_split.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Lines []ticketLine `json:"lines"`
		Out   struct {
			Shares     map[string]int64 `json:"shares"`
			TotalMinor int64            `json:"totalMinor"`
		} `json:"out"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}

	for i, c := range cases {
		got, err := splitTicketLines(c.Lines)
		if err != nil {
			t.Fatalf("case %d: splitTicketLines() error = %v", i, err)
		}
		if got.total != c.Out.TotalMinor {
			t.Errorf("case %d: total = %d, TREK %d", i, got.total, c.Out.TotalMinor)
		}
		if len(got.shares) != len(c.Out.Shares) {
			t.Errorf("case %d: shares = %v, TREK %v", i, got.shares, c.Out.Shares)
			continue
		}
		for id, want := range c.Out.Shares {
			userID, _ := strconv.ParseInt(id, 10, 64)
			if got.shares[userID] != want {
				t.Errorf("case %d: user %s owes %d, TREK %d", i, id, got.shares[userID], want)
			}
		}
	}
}

func TestSplitTicketLines_GivesTheLeftoverToTheLowestIDs(t *testing.T) {
	got, err := splitTicketLines([]ticketLine{{Name: "朝のとろたまセット", Price: "590", Parts: []int64{11, 3, 8}}})
	if err != nil {
		t.Fatal(err)
	}
	// 59000 hundredths over three: 19666 each and two left, for ids 3 and 8.
	want := map[int64]int64{3: 19667, 8: 19667, 11: 19666}
	for id, amount := range want {
		if got.shares[id] != amount {
			t.Errorf("shares = %v, want %v", got.shares, want)
			break
		}
	}
}

func TestSplitTicketLines_LinesNobodyIsOnStillCountTowardsTheTotal(t *testing.T) {
	got, err := splitTicketLines([]ticketLine{{Name: "lotion", Price: "1000"}, {Name: "bag", Price: "10"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.total != 101000 || len(got.shares) != 0 {
		t.Errorf("split = %+v, want 1010 that nobody owes", got)
	}
}

func TestSplitTicketLines_ALineForNobodyIsCarriedByEveryoneOnTheReceipt(t *testing.T) {
	got, err := splitTicketLines([]ticketLine{
		{Name: "lotion", Price: "1000", Parts: []int64{8}},
		{Name: "bag", Price: "10", Parts: []int64{}},
		{Name: "drops", Price: "500", Parts: []int64{3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.shares[3] != 50500 || got.shares[8] != 100500 || got.total != 151000 {
		t.Errorf("split = %+v", got)
	}
}
