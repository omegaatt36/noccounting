package bot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/trip"
)

func day(value string) time.Time {
	parsed, err := time.Parse(time.DateOnly, value)
	if err != nil {
		panic(err)
	}
	return parsed
}

var (
	taipeiTrip = domain.Trip{ID: 3, Title: "溪頭", Currency: domain.CurrencyTWD, StartDate: day("2026-10-10"), EndDate: day("2026-10-12")}
	kansaiTrip = domain.Trip{ID: 9, Title: "關西", Currency: domain.CurrencyJPY, StartDate: day("2026-10-01"), EndDate: day("2026-10-05")}
)

type tripList []domain.Trip

func (l tripList) ListTrips(context.Context) ([]domain.Trip, error) { return l, nil }

func handlerOnTrips(t *testing.T, repo *spyAccountingRepo, analysis *domain.ReceiptAnalysis, trips ...domain.Trip) *Handler {
	t.Helper()
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: analysis})
	h.tripService = trip.NewService(tripList(trips))
	if _, err := h.tripService.Select(t.Context(), testTelegramUserID, trips[0].ID); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestMoveReceipt_FilesItUnderTheOtherTripOnItsOwnDay(t *testing.T) {
	analysis := newTestAnalysis()
	analysis.Date = day("2026-10-03")
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	h := handlerOnTrips(t, repo, analysis, taipeiTrip, kansaiTrip)
	id, api := readOne(t, h)
	if !strings.Contains(api.lastEdit(), "這天在「關西」的旅程裡") {
		t.Fatalf("card = %q, want it to name the trip the day fits", api.lastEdit())
	}

	receiptTap(t, h, api, receiptData("trip", id))
	if buttons := strings.Join(buttonData(lastMarkup(api)), " "); !strings.Contains(buttons, "move|"+id+"|9") || strings.Contains(buttons, "move|"+id+"|3") {
		t.Fatalf("buttons = %s, want only the other trip", buttons)
	}
	receiptTap(t, h, api, receiptData("move", id)+"|9")
	if card := api.lastEdit(); !strings.Contains(card, "關西") || !strings.Contains(card, "2026/10/03") || strings.Contains(card, "記成今天") {
		t.Fatalf("card = %q, want 關西 on the receipt's own day", card)
	}

	receiptTap(t, h, api, receiptData("single", id))
	if len(repo.createdExpenses) != 1 || !repo.createdExpenses[0].ShoppedAt.Equal(day("2026-10-03")) {
		t.Fatalf("filed %+v, want it on 10/03", repo.createdExpenses)
	}
	current, err := h.tripService.Current(t.Context(), testTelegramUserID)
	if err != nil || current.ID != taipeiTrip.ID {
		t.Errorf("the picked trip is %d, %v; moving one receipt must leave it", current.ID, err)
	}
}

func TestMoveReceipt_ATypedLineWithNoCurrencyFollowsTheTrip(t *testing.T) {
	for line, want := range map[string]string{"拉麵 1200": "¥1,200", "伴手禮 NT$450": "NT$450"} {
		h := handlerOnTrips(t, &spyAccountingRepo{}, nil, taipeiTrip, kansaiTrip)
		api := &spyBotAPI{}
		typeText(t, h, api, line)
		receiptTap(t, h, api, receiptData("move", onlyPendingReceipt(t, h))+"|9")
		if !strings.Contains(api.lastEdit(), "合計: "+want) {
			t.Errorf("%s: card = %q, want %s", line, api.lastEdit(), want)
		}
	}
}

func TestMoveReceipt_LeavesNoPhotoBehind(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	h := handlerOnTrips(t, repo, newTestAnalysis(), taipeiTrip, kansaiTrip)
	id, api := readOne(t, h)
	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { r.ReceiptURL = "55" })

	receiptTap(t, h, api, receiptData("move", id)+"|9")

	if len(repo.trashedFiles) != 1 || repo.trashedFiles[0] != "55" {
		t.Errorf("trashed %v, want the photo on the old trip", repo.trashedFiles)
	}
	h.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) {
		if r.ReceiptURL != "" {
			t.Errorf("ReceiptURL = %q, want the photo uploaded again on the new trip", r.ReceiptURL)
		}
	})
}

func TestReceiptCard_OneTripOffersNoMove(t *testing.T) {
	h := handlerOnTrips(t, &spyAccountingRepo{}, newTestAnalysis(), taipeiTrip)
	id, api := readOne(t, h)
	if buttons := strings.Join(buttonData(lastMarkup(api)), " "); strings.Contains(buttons, "trip|"+id) {
		t.Errorf("buttons = %s, want no 換旅行 with nowhere to go", buttons)
	}
}
