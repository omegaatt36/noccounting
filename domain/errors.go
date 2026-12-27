package domain

import "errors"

var ErrUserNotFound = errors.New("user not found")

// ErrNotOnTrip: the backend would silently drop a payer or participant who is not on the trip.
var ErrNotOnTrip = errors.New("not a member of the trip")

var ErrUnsupportedSplit = errors.New("custom split edits are not supported")

// ErrSeveralPayers: the edit would need a new amount for each of the people who paid.
var ErrSeveralPayers = errors.New("several people paid, and how much each did can only be changed in the backend")

var ErrExpenseNotFound = errors.New("expense not found")

var ErrUnsupportedCurrency = errors.New("unsupported currency")

// ErrReceiptWithoutTotal: neither the receipt's total nor its lines could be read.
var ErrReceiptWithoutTotal = errors.New("the receipt has no total")

// ErrReceiptWithoutItems: a split line by line was asked of a receipt with no priced line.
var ErrReceiptWithoutItems = errors.New("the receipt has no priced line")

// ErrReceiptItemsExceedTotal: a receipt whose lines add up to more than its total cannot be split without recording more than was paid.
var ErrReceiptItemsExceedTotal = errors.New("the receipt's lines add up to more than its total")

// ErrTransferNotOwed: the settlement no longer asks the one person to pay the other, usually because it changed since it was shown.
var ErrTransferNotOwed = errors.New("the settlement no longer has this transfer")
