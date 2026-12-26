package expense

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/util/idempotency"
)

type TodaySummary struct {
	Date       time.Time
	Currency   domain.Currency
	Items      []CategorySummary
	GrandTotal decimal.Decimal
	ItemCount  int
}

type CategorySummary struct {
	Category domain.Category
	Total    decimal.Decimal
}

type Service struct {
	repo            AccountingRepo
	rateFetcher     ExchangeRateFetcher // optional
	receiptAnalyzer ReceiptAnalyzer     // optional
	// analyses holds one token per receipt being read; see maxConcurrentAnalyses.
	analyses chan struct{}
}

// maxConcurrentAnalyses caps the receipts read at once. An album of ten photos
// would otherwise send ten vision requests together, and a rate-limited model
// endpoint answers some of them 429 more times than the analyzer retries.
const maxConcurrentAnalyses = 3

func NewService(repo AccountingRepo, rateFetcher ExchangeRateFetcher, receiptAnalyzer ReceiptAnalyzer) *Service {
	return &Service{
		repo:            repo,
		rateFetcher:     rateFetcher,
		receiptAnalyzer: receiptAnalyzer,
		analyses:        make(chan struct{}, maxConcurrentAnalyses),
	}
}

func (s *Service) CreateExpense(ctx context.Context, trip domain.Trip, expense *domain.Expense) error {
	if err := s.defaultParticipants(ctx, trip, expense); err != nil {
		return err
	}
	return s.repo.CreateExpense(ctx, trip, expense)
}

func (s *Service) QueryExpensesWithFilter(ctx context.Context, trip domain.Trip, filter ExpenseFilter) ([]domain.Expense, error) {
	return s.repo.QueryExpensesWithFilter(ctx, trip, filter)
}

func (s *Service) GetExpense(ctx context.Context, trip domain.Trip, id string) (*domain.Expense, error) {
	expenses, err := s.repo.QueryExpenses(ctx, trip)
	if err != nil {
		return nil, err
	}
	for i := range expenses {
		if expenses[i].ID == id {
			return &expenses[i], nil
		}
	}
	return nil, domain.ErrExpenseNotFound
}

func (s *Service) UpdateExpense(ctx context.Context, trip domain.Trip, expense *domain.Expense) error {
	if err := s.defaultParticipants(ctx, trip, expense); err != nil {
		return err
	}
	return s.repo.UpdateExpense(ctx, trip, expense)
}

func (s *Service) DeleteExpense(ctx context.Context, trip domain.Trip, id string) error {
	return s.repo.DeleteExpense(ctx, trip, id)
}

func (s *Service) Settlement(ctx context.Context, trip domain.Trip) (*domain.Settlement, error) {
	return s.repo.Settlement(ctx, trip)
}

// RecordTransfer records that one of the settlement's transfers was paid. It
// takes the amount from the settlement as it stands now rather than from the
// caller, so a page shown before other expenses changed it cannot record a stale amount.
func (s *Service) RecordTransfer(ctx context.Context, trip domain.Trip, fromID, toID string, day time.Time) (domain.Transfer, error) {
	settlement, err := s.repo.Settlement(ctx, trip)
	if err != nil {
		return domain.Transfer{}, err
	}
	for _, transfer := range settlement.Transfers {
		if transfer.FromID == fromID && transfer.ToID == toID {
			return transfer, s.repo.RecordTransfer(ctx, trip, transfer, day)
		}
	}
	return domain.Transfer{}, domain.ErrTransferNotOwed
}

func (s *Service) ReceiptImage(ctx context.Context, trip domain.Trip, id string) ([]byte, error) {
	return s.repo.ReceiptImage(ctx, trip, id)
}

// TrashReceipt moves a receipt photo no expense links any more to the trip's
// trash, and says whether it did.
func (s *Service) TrashReceipt(ctx context.Context, trip domain.Trip, fileID string) (bool, error) {
	return s.repo.TrashFile(ctx, trip, fileID)
}

// AttachReceipt uploads a photo and adds it to an expense that already exists.
func (s *Service) AttachReceipt(ctx context.Context, trip domain.Trip, id string, image []byte) error {
	if len(image) == 0 {
		return errors.New("there is no receipt image to attach")
	}
	fileID, err := s.UploadReceiptImage(ctx, trip, image)
	if err != nil {
		return err
	}
	return s.repo.AttachReceipt(ctx, trip, id, fileID)
}

func (s *Service) Members(ctx context.Context, trip domain.Trip) ([]domain.Member, error) {
	return s.repo.Members(ctx, trip)
}

func (s *Service) GetTodaySummary(ctx context.Context, trip domain.Trip, loc ...*time.Location) (*TodaySummary, error) {
	location := time.Local
	if len(loc) > 0 && loc[0] != nil {
		location = loc[0]
	}

	now := time.Now().In(location)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	endOfDay := startOfDay.Add(24 * time.Hour).Add(-time.Nanosecond)

	expenses, err := s.repo.QueryExpensesWithFilter(ctx, trip, ExpenseFilter{
		DateFrom: &startOfDay,
		DateTo:   &endOfDay,
	})
	if err != nil {
		return nil, err
	}

	totals := make(map[domain.Category]decimal.Decimal)
	var grandTotal decimal.Decimal
	for _, exp := range expenses {
		amount := exp.TotalInBase(trip.Currency)
		totals[exp.Category] = totals[exp.Category].Add(amount)
		grandTotal = grandTotal.Add(amount)
	}

	// Categories keep domain.CategoryValues order so output order is deterministic
	var items []CategorySummary
	for _, cat := range domain.CategoryValues() {
		total, exists := totals[cat]
		if exists && !total.IsZero() {
			items = append(items, CategorySummary{
				Category: cat,
				Total:    total,
			})
		}
	}

	return &TodaySummary{
		Date:       startOfDay,
		Currency:   trip.Currency,
		Items:      items,
		GrandTotal: grandTotal,
		ItemCount:  len(expenses),
	}, nil
}

// UploadReceiptImage returns the file id to link an expense to; no image is no file and no error.
func (s *Service) UploadReceiptImage(ctx context.Context, trip domain.Trip, imageData []byte) (string, error) {
	if len(imageData) == 0 {
		return "", nil
	}
	tmpFile, err := os.CreateTemp("", "receipt-*.jpg")
	if err != nil {
		return "", fmt.Errorf("creating a temp file for the receipt image: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if _, err := tmpFile.Write(imageData); err != nil {
		tmpFile.Close()
		return "", fmt.Errorf("writing the receipt image to a temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("closing the receipt image temp file: %w", err)
	}

	return s.repo.UploadFile(ctx, trip, tmpPath)
}

// receiptLookback bounds how old a receipt's day may be on an undated trip: an
// older day is more likely a misread year than a receipt kept that long.
const receiptLookback = 366 * 24 * time.Hour

// ReceiptDay is the day to file a receipt under: the day printed on it when that
// day is plausible, else today. A day after today, outside a dated trip, or over
// a year old on an undated one is taken for a misreading. Both days are calendar
// days at UTC midnight.
func ReceiptDay(analysis *domain.ReceiptAnalysis, trip domain.Trip, today time.Time) time.Time {
	day := analysis.Date
	switch {
	case day.IsZero(), day.After(today):
		return today
	case trip.HasDates():
		if trip.Contains(day) {
			return day
		}
		return today
	case today.Sub(day) > receiptLookback:
		return today
	}
	return day
}

// RemainderName is the line a split receipt gets for what its items fall short
// of the total by, when the gap is too large to spread over them.
const RemainderName = "稅金／服務費等"

type ReceiptRequest struct {
	Analysis   *domain.ReceiptAnalysis
	Image      []byte
	PaidByID   string
	ShoppedAt  time.Time
	SplitItems bool
	// ReceiptURL is a file already uploaded for this receipt; when set, Image is not uploaded again.
	ReceiptURL string
	// Uploaded, when set, is told the file Image became before any expense links
	// it: the caller may not live to see the result.
	Uploaded func(fileID string)
	// ParticipantIDs share every line; empty means everyone on the trip.
	ParticipantIDs []string
	// ExchangeRate is the rate for a receipt in another currency than the trip's; zero leaves it to the backend.
	ExchangeRate decimal.Decimal
}

type ReceiptResult struct {
	Filed []domain.ReceiptItem
	// ExpenseIDs are the expenses Filed became, in the same order.
	ExpenseIDs []string
	Failed     []domain.ReceiptItem
	// ReceiptURL is the receipt's file on the trip, given with an error too, so
	// that filing again does not upload the photo a second time.
	ReceiptURL string
	// ReceiptMissing is set when there was an image that could not be attached.
	ReceiptMissing bool
	// Spread is what the total exceeds the items by, added to the filed lines
	// in proportion to their prices; zero when the receipt was not split that way.
	Spread int64
}

// CreateFromAnalysis treats a split that files some lines and loses others as no error: the result names both. Filing nothing is one.
func (s *Service) CreateFromAnalysis(ctx context.Context, trip domain.Trip, req ReceiptRequest) (ReceiptResult, error) {
	// Kept for every failure below, so that the next try links the same photo.
	result := ReceiptResult{ReceiptURL: req.ReceiptURL}
	analysis := req.Analysis

	// Refused before the image is uploaded, which would otherwise be left on the
	// trip attached to nothing.
	if analysis.Total == 0 {
		return result, domain.ErrReceiptWithoutTotal
	}
	if req.SplitItems && analysis.ItemsExceedTotal() {
		return result, domain.ErrReceiptItemsExceedTotal
	}

	category := analysis.Category
	if !category.IsValid() {
		if len(analysis.Items) > 0 && analysis.Items[0].Category.IsValid() {
			category = analysis.Items[0].Category
		} else {
			category = domain.CategoryFood
		}
	}
	method := analysis.PaymentMethod
	if !method.IsValid() {
		method = domain.PaymentMethodCash
	}

	lines, spread := splitLines(analysis, category)
	// With no priced line there is nothing to split into, so the receipt is filed whole.
	split := req.SplitItems && len(lines) > 0

	defaultSplit := &domain.Expense{ParticipantIDs: req.ParticipantIDs}
	if err := s.defaultParticipants(ctx, trip, defaultSplit); err != nil {
		return result, err
	}

	receiptURL := req.ReceiptURL
	if receiptURL == "" {
		var err error
		receiptURL, err = s.UploadReceiptImage(ctx, trip, req.Image)
		if err != nil {
			slog.WarnContext(ctx, "failed to upload the receipt image; filing without it", "error", err)
			result.ReceiptMissing = true
		}
		if receiptURL != "" && req.Uploaded != nil {
			req.Uploaded(receiptURL)
		}
	}
	result.ReceiptURL = receiptURL

	if !split {
		expense := &domain.Expense{
			Name:           analysis.Summary,
			Price:          analysis.Total,
			Currency:       analysis.Currency,
			ExchangeRate:   req.ExchangeRate,
			Category:       category,
			Method:         method,
			PaidByID:       req.PaidByID,
			ShoppedAt:      req.ShoppedAt,
			ReceiptURL:     receiptURL,
			ParticipantIDs: defaultSplit.ParticipantIDs,
			ReceiptItems:   analysis.Items,
		}
		if err := s.CreateExpense(ctx, trip, expense); err != nil {
			return result, err
		}
		result.Filed = []domain.ReceiptItem{{Name: analysis.Summary, Price: int64(analysis.Total), Category: category}}
		result.ExpenseIDs = []string{expense.ID}
		return result, nil
	}

	result.Spread = spread
	var firstErr error
	// One form filed as several lines: each line gets its own idempotency key,
	// or the backend would answer every line after the first with the first one.
	key := idempotency.Key(ctx)
	for i, item := range lines {
		lineCtx := ctx
		if key != "" {
			lineCtx = idempotency.WithKey(ctx, fmt.Sprintf("%s-%d", key, i+1))
		}
		itemCat := item.Category
		if !itemCat.IsValid() {
			itemCat = category
		}
		expense := &domain.Expense{
			Name:           item.Name,
			Price:          uint64(item.Price),
			Currency:       analysis.Currency,
			ExchangeRate:   req.ExchangeRate,
			Category:       itemCat,
			Method:         method,
			PaidByID:       req.PaidByID,
			ShoppedAt:      req.ShoppedAt,
			ReceiptURL:     receiptURL,
			ParticipantIDs: defaultSplit.ParticipantIDs,
		}
		if err := s.CreateExpense(lineCtx, trip, expense); err != nil {
			slog.WarnContext(ctx, "failed to create expense for receipt item", "item", item.Name, "error", err)
			result.Failed = append(result.Failed, item)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		result.Filed = append(result.Filed, item)
		result.ExpenseIDs = append(result.ExpenseIDs, expense.ID)
	}

	if len(result.Filed) == 0 && firstErr != nil {
		return result, firstErr
	}
	return result, nil
}

// maxSpreadPercent is how far the total may exceed the items, as a percentage
// of them, for the difference to be read as tax and service charge and spread
// over the items: a Japanese receipt that adds 8% or 10% tax after its lines,
// or a 10% service charge on top. A larger gap more likely means lines the
// model did not read, which spreading would hide inside the lines it did.
const maxSpreadPercent = 20

// splitLines are the items with a price, made to add up to the receipt's total.
// A difference within maxSpreadPercent is spread over them in proportion to
// their prices, so each line and its category carry their share of the tax; a
// larger one gets a line of its own. spread is the amount spread, zero when none.
func splitLines(analysis *domain.ReceiptAnalysis, category domain.Category) (lines []domain.ReceiptItem, spread int64) {
	lines = make([]domain.ReceiptItem, 0, len(analysis.Items)+1)
	var sum int64
	for _, item := range analysis.Items {
		if item.Price <= 0 {
			slog.Debug("skipping non-positive receipt item", "name", item.Name, "price", item.Price)
			continue
		}
		lines = append(lines, item)
		sum += item.Price
	}
	if len(lines) == 0 || analysis.Total <= uint64(sum) {
		return lines, 0
	}
	diff := int64(analysis.Total) - sum
	if diff*100 <= sum*maxSpreadPercent {
		spreadInProportion(lines, sum, diff)
		return lines, diff
	}
	return append(lines, domain.ReceiptItem{
		Name:     RemainderName,
		Price:    diff,
		Category: category,
	}), 0
}

// AssignedLines are a scanned receipt's priced lines made to add up to total,
// for an expense split line by line between people, where every unit has to
// land on a line someone carries. A gap within maxSpreadPercent either way is
// spread over the lines in proportion to their prices: tax added after the
// lines, or a coupon or tax-free discount taken off the whole receipt. A larger
// shortfall gets a line of its own, shared by everyone on the expense; lines
// that add up to more than that over the total are refused, since they more
// likely hold a price the model misread. spread is the amount spread, negative
// for a discount. Each line keeps the people it was given.
func AssignedLines(items []domain.ReceiptItem, total uint64) (lines []domain.ReceiptItem, spread int64, err error) {
	lines = make([]domain.ReceiptItem, 0, len(items)+1)
	var sum int64
	for _, item := range items {
		if item.Price <= 0 {
			slog.Debug("skipping non-positive receipt item", "name", item.Name, "price", item.Price)
			continue
		}
		item.ParticipantIDs = slices.Clone(item.ParticipantIDs)
		lines = append(lines, item)
		sum += item.Price
	}
	if len(lines) == 0 {
		return nil, 0, domain.ErrReceiptWithoutItems
	}

	diff := int64(total) - sum
	switch {
	case diff == 0:
		return lines, 0, nil
	case abs(diff)*100 <= sum*maxSpreadPercent:
		spreadInProportion(lines, sum, diff)
		return lines, diff, nil
	case diff > 0:
		return append(lines, domain.ReceiptItem{Name: RemainderName, Price: diff, Category: lines[0].Category}), 0, nil
	default:
		return nil, 0, domain.ErrReceiptItemsExceedTotal
	}
}

// WholeLines are the priced lines of a receipt everyone shares, made to add up
// to total the way AssignedLines does. Lines that come to far more than the
// total are scaled down to it rather than refused: nobody's share hangs on them.
func WholeLines(items []domain.ReceiptItem, total uint64) []domain.ReceiptItem {
	lines, _, err := AssignedLines(items, total)
	if !errors.Is(err, domain.ErrReceiptItemsExceedTotal) {
		return lines
	}
	var sum int64
	for _, item := range items {
		if item.Price > 0 {
			lines = append(lines, item)
			sum += item.Price
		}
	}
	spreadInProportion(lines, sum, int64(total)-sum)
	return lines
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// spreadInProportion adds diff to lines in proportion to their prices, which
// add up to sum; a negative diff takes off. Each line gets the whole part of
// its share and the units left over go to the lines with the largest fractions
// (the earlier line on a tie), so the lines change by exactly diff.
func spreadInProportion(lines []domain.ReceiptItem, sum, diff int64) {
	sign := int64(1)
	if diff < 0 {
		sign, diff = -1, -diff
	}
	// Shares are worked in big integers: price times diff can pass int64 on
	// totals the analyzer still accepts.
	total, gap := big.NewInt(sum), big.NewInt(diff)
	fractions := make([]*big.Int, len(lines))
	given := int64(0)
	for i := range lines {
		share, fraction := new(big.Int).QuoRem(new(big.Int).Mul(big.NewInt(lines[i].Price), gap), total, new(big.Int))
		lines[i].Price += sign * share.Int64()
		given += share.Int64()
		fractions[i] = fraction
	}
	order := make([]int, len(lines))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return fractions[b].Cmp(fractions[a]) })
	for _, i := range order[:diff-given] {
		lines[i].Price += sign
	}
}

func (s *Service) FetchExchangeRate(ctx context.Context, source, target domain.Currency) (decimal.Decimal, error) {
	if s.rateFetcher == nil {
		return decimal.Zero, nil
	}
	return s.rateFetcher.GetRate(ctx, source, target)
}

func (s *Service) ExchangeRates(ctx context.Context) []domain.RateQuote {
	var quotes []domain.RateQuote
	for _, source := range domain.CurrencyValues() {
		for _, target := range domain.CurrencyValues() {
			if source == target {
				continue
			}
			rate, err := s.FetchExchangeRate(ctx, source, target)
			if err != nil || rate.IsZero() {
				slog.WarnContext(ctx, "could not quote an exchange rate", "from", source, "to", target, "error", err)
				continue
			}
			quotes = append(quotes, domain.RateQuote{From: source, To: target, Rate: rate})
		}
	}
	return quotes
}

func (s *Service) HasReceiptAnalyzer() bool {
	return s.receiptAnalyzer != nil
}

func (s *Service) AnalyzeReceipt(ctx context.Context, imageData []byte) (*domain.ReceiptAnalysis, error) {
	if s.receiptAnalyzer == nil {
		return nil, errors.New("receipt analyzer not available")
	}
	// A receipt waiting for its turn gives up with the caller, so a Mini App
	// scan that timed out does not still take a slot later.
	select {
	case s.analyses <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting to read the receipt: %w", ctx.Err())
	}
	defer func() { <-s.analyses }()
	return s.receiptAnalyzer.Analyze(ctx, imageData)
}

func (s *Service) defaultParticipants(ctx context.Context, trip domain.Trip, e *domain.Expense) error {
	if e == nil || len(e.ParticipantIDs) != 0 {
		return nil
	}
	members, err := s.repo.Members(ctx, trip)
	if err != nil {
		return err
	}
	if len(members) == 0 {
		return domain.ErrNotOnTrip
	}
	e.ParticipantIDs = make([]string, 0, len(members))
	for _, member := range members {
		e.ParticipantIDs = append(e.ParticipantIDs, member.ID)
	}
	return nil
}
