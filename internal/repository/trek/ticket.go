package trek

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
)

const legacyTicketPrefix = "TICKETJSON:"

// TREK ticket prices use decimal strings; name_zh preserves an optional translation.
type ticketLine struct {
	NameZH string  `json:"name_zh,omitempty"`
	Name   string  `json:"name"`
	Price  string  `json:"price"`
	Parts  []int64 `json:"parts"`
}

type ticketReceipt struct {
	Items []ticketLine `json:"items"`
}

func (r *tripRepo) ticketJSON(e *domain.Expense, participants []int64) (string, error) {
	lines, err := r.ticketLines(e, participants, nil)
	if err != nil || len(lines) == 0 {
		return "", err
	}
	return encodeTicket(e, lines)
}

func encodeTicket(e *domain.Expense, lines []ticketLine) (string, error) {
	stored, err := json.Marshal(ticketReceipt{Items: lines})
	if err != nil {
		return "", fmt.Errorf("writing the receipt lines of %q: %w", e.Name, err)
	}
	return string(stored), nil
}

// ticketLines are the receipt's lines as TREK stores them. lineParts, when not
// nil, names who each line of e.ReceiptItems is for, by index; a line without
// its own people, and every line when lineParts is nil, is for participants.
func (r *tripRepo) ticketLines(e *domain.Expense, participants []int64, lineParts [][]int64) ([]ticketLine, error) {
	if e == nil || len(e.ReceiptItems) == 0 {
		return nil, nil
	}

	perUnit, known := minorUnitsFor(e.Currency)
	if !known {
		return nil, fmt.Errorf("%w: a receipt line of %s cannot be written in major units, because noccounting has no minor-unit table entry for %s",
			ErrInvalidExpense, e.Currency, e.Currency)
	}

	shared := slices.Clone(participants)
	if shared == nil {
		shared = []int64{}
	}

	items := make([]ticketLine, 0, len(e.ReceiptItems))
	var refused []string
	for i, line := range e.ReceiptItems {
		if line.Price <= 0 || line.Price > int64(maxMinorAmount) {
			refused = append(refused, line.Name)
			continue
		}
		parts := shared
		if i < len(lineParts) && lineParts[i] != nil {
			parts = lineParts[i]
		}
		items = append(items, ticketLine{
			Name:   line.Name,
			NameZH: line.NameZH,
			Price:  decimal.NewFromInt(line.Price).Div(decimal.NewFromInt32(perUnit)).String(),
			Parts:  parts,
		})
	}
	if len(refused) > 0 {
		slog.Warn("receipt lines noccounting cannot store were left off the item's receipt",
			"trip_id", r.tripID, "name", e.Name, "currency", e.Currency, "lines", refused)
	}
	return items, nil
}

// assignsLines reports an expense whose receipt lines name their own people,
// as the Mini App's 逐項分攤 files them.
func assignsLines(e *domain.Expense) bool {
	for _, line := range e.ReceiptItems {
		if line.ParticipantIDs != nil {
			return true
		}
	}
	return false
}

// linePartsFor resolves who each receipt line is for, by index; nil when no
// line names its own people. A line naming nobody is for the whole expense.
func (r *tripRepo) linePartsFor(ctx context.Context, e *domain.Expense) ([][]int64, error) {
	if !assignsLines(e) {
		return nil, nil
	}
	parts := make([][]int64, len(e.ReceiptItems))
	for i, line := range e.ReceiptItems {
		if len(line.ParticipantIDs) == 0 {
			continue
		}
		ids, err := r.payers.Participants(ctx, line.ParticipantIDs)
		if err != nil {
			return nil, fmt.Errorf("who line %q of %q is for: %w", line.Name, e.Name, err)
		}
		parts[i] = ids
	}
	return parts, nil
}

// memberShares are what each person owes for an expense split line by line,
// worked out as TREK's own cost editor does when it saves a receipt split:
// everyone on the expense is listed, at zero when no line is theirs. The lines
// must add up to the total, or the settlement would carry a difference nobody
// owes.
func memberShares(e *domain.Expense, total float64, participants []int64, lines []ticketLine) ([]budgetItemMember, error) {
	split, err := splitTicketLines(lines)
	if err != nil {
		return nil, fmt.Errorf("%w: the receipt lines of %q: %w", ErrInvalidExpense, e.Name, err)
	}
	if want := hundredths(decimal.NewFromFloat(total)); split.total != want {
		return nil, fmt.Errorf("%w: the receipt lines of %q add up to %s, not its total %s, so the split would leave a difference nobody owes",
			ErrInvalidExpense, e.Name, decimal.New(split.total, -2), decimal.New(want, -2))
	}

	ids := slices.Clone(participants)
	for id := range split.shares {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)

	members := make([]budgetItemMember, 0, len(ids))
	for _, id := range ids {
		amount := decimal.New(split.shares[id], -2).InexactFloat64()
		members = append(members, budgetItemMember{UserID: id, Amount: &amount})
	}
	return members, nil
}

func decodeTicketJSON(stored string, currency domain.Currency) []domain.ReceiptItem {
	if strings.TrimSpace(stored) == "" {
		return nil
	}

	var receipt ticketReceipt
	if err := json.Unmarshal([]byte(stored), &receipt); err != nil {
		return nil
	}
	if len(receipt.Items) == 0 {
		return nil
	}

	lines := make([]domain.ReceiptItem, 0, len(receipt.Items))
	for _, item := range receipt.Items {
		amount, err := strconv.ParseFloat(item.Price, 64)
		if err != nil {
			return nil
		}
		price, err := minorUnits(amount, currency)
		if err != nil {
			return nil
		}
		lines = append(lines, domain.ReceiptItem{Name: item.Name, NameZH: item.NameZH, Price: int64(price)})
	}
	return lines
}
