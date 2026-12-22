package trek

import (
	"fmt"
	"slices"

	"github.com/shopspring/decimal"
)

// ticketSplit is a receipt split line by line, in whole hundredths of the
// expense's currency, as TREK keeps member amounts.
type ticketSplit struct {
	shares map[int64]int64
	total  int64
}

// splitTicketLines is TREK's own splitTicketLines (shared/src/money/money.ts,
// v5.3.0), so the amounts noccounting writes are the ones TREK would work out
// itself when the expense is opened and saved there, or when someone leaves
// the trip and the receipt is split again. Each line's price, in hundredths,
// is shared by its people in ascending id order: everyone gets the floor of
// an equal share and the hundredths left over go to the lowest ids. A line
// nobody is on is carried by everyone who appears anywhere on the receipt.
func splitTicketLines(lines []ticketLine) (ticketSplit, error) {
	split := ticketSplit{shares: map[int64]int64{}}

	var everyone []int64
	for _, line := range lines {
		everyone = append(everyone, line.Parts...)
	}
	everyone = sortedUnique(everyone)

	for _, line := range lines {
		price, err := decimal.NewFromString(line.Price)
		if err != nil {
			return ticketSplit{}, fmt.Errorf("the price %q of %q is not a number: %w", line.Price, line.Name, err)
		}
		minor := hundredths(price)
		split.total += minor

		ids := everyone
		if len(line.Parts) > 0 {
			ids = sortedUnique(line.Parts)
		}
		n := int64(len(ids))
		if n == 0 {
			continue
		}
		base := floorDiv(minor, n)
		remainder := minor - base*n
		for i, id := range ids {
			share := base
			if int64(i) < remainder {
				share++
			}
			split.shares[id] += share
		}
	}
	return split, nil
}

// hundredths is TREK's toMinor: the amount times 100, rounded half up.
func hundredths(amount decimal.Decimal) int64 {
	return amount.Shift(2).Round(0).IntPart()
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

func sortedUnique(ids []int64) []int64 {
	out := slices.Clone(ids)
	slices.Sort(out)
	return slices.Compact(out)
}
