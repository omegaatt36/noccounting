package expense

import (
	"context"
	"time"

	"github.com/omegaatt36/noccounting/domain"
)

// Duplicate is what a receipt being filed may already have been filed as.
type Duplicate struct {
	// Name is the expense's name, or the first line's when the receipt was split.
	Name string
	// Lines is how many expenses the earlier filing became: 1 when filed whole.
	Lines int
}

// FindDuplicate looks on trip for a receipt of total in currency already filed
// under day: one expense of that amount, or the lines filed from one receipt
// photo that add up to it. Nil when there is none, or for a receipt with no
// total. The match is a hint for the person filing, not a refusal: two coffees
// of the same price on one day are real.
func (s *Service) FindDuplicate(ctx context.Context, trip domain.Trip, day time.Time, currency domain.Currency, total uint64) (*Duplicate, error) {
	if total == 0 || day.IsZero() {
		return nil, nil
	}
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	to := from.Add(24*time.Hour - time.Nanosecond)
	expenses, err := s.repo.QueryExpensesWithFilter(ctx, trip, ExpenseFilter{DateFrom: &from, DateTo: &to})
	if err != nil {
		return nil, err
	}

	// A split receipt's lines share its photo, which is how they are told apart
	// from other expenses of the day.
	type photo struct {
		first string
		lines int
		sum   uint64
	}
	var photos []string
	byPhoto := make(map[string]*photo)
	for _, e := range expenses {
		if e.Currency != currency || !sameDay(e.ShoppedAt, from) {
			continue
		}
		if e.Price == total {
			return &Duplicate{Name: e.Name, Lines: 1}, nil
		}
		if e.ReceiptURL == "" {
			continue
		}
		p := byPhoto[e.ReceiptURL]
		if p == nil {
			p = &photo{first: e.Name}
			byPhoto[e.ReceiptURL] = p
			photos = append(photos, e.ReceiptURL)
		}
		p.lines++
		p.sum += e.Price
	}
	for _, url := range photos {
		if p := byPhoto[url]; p.lines > 1 && p.sum == total {
			return &Duplicate{Name: p.first, Lines: p.lines}, nil
		}
	}
	return nil, nil
}

func sameDay(t, day time.Time) bool {
	return t.Year() == day.Year() && t.Month() == day.Month() && t.Day() == day.Day()
}
