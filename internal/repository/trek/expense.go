package trek

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/util/idempotency"
)

const budgetPathSuffix = "/budget"

var ErrInvalidExpense = errors.New("the expense is not one TREK can store as given")

type tripRepo struct {
	client       *Client
	tripID       int64
	baseCurrency domain.Currency
	payers       *PayerResolver
	rates        rateProvider
	budgetCache  *budgetCache
}

func newTripRepo(client *Client, trip domain.Trip, payers *PayerResolver, rates rateProvider, cache ...*budgetCache) *tripRepo {
	var bCache *budgetCache
	if len(cache) > 0 {
		bCache = cache[0]
	}
	return &tripRepo{
		client:       client,
		tripID:       trip.ID,
		baseCurrency: trip.Currency,
		payers:       payers,
		rates:        rates,
		budgetCache:  bCache,
	}
}

type budgetCache struct {
	mu        sync.Mutex
	items     []budgetItem
	fetchedAt time.Time
	ttl       time.Duration
}

func newBudgetCache(ttl time.Duration) *budgetCache {
	return &budgetCache{ttl: ttl}
}

func (c *budgetCache) get(ctx context.Context, client *Client, tripID int64) ([]budgetItem, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.items != nil && time.Since(c.fetchedAt) < c.ttl {
		return c.items, nil
	}

	var resp budgetItemsResponse
	if err := client.do(ctx, http.MethodGet, tripPath(tripID, budgetPathSuffix), nil, &resp); err != nil {
		return nil, err
	}
	c.items, c.fetchedAt = resp.Items, time.Now()
	return resp.Items, nil
}

func (c *budgetCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = nil
	c.fetchedAt = time.Time{}
}

func (r *tripRepo) CreateExpense(ctx context.Context, e *domain.Expense) error {
	body, err := r.newBudgetItem(ctx, e)
	if err != nil {
		return err
	}
	body.Note = encodeNote(e.Method, "")

	created, err := r.postBudgetItem(ctx, body)
	if err != nil {
		return fmt.Errorf("creating the TREK budget item for %q: %w", e.Name, err)
	}

	if created.Item.ID > 0 {
		e.ID = strconv.FormatInt(created.Item.ID, 10)
	}

	if math.Abs(created.Item.TotalPrice-body.TotalPrice) > storedAmountTolerance {
		slog.WarnContext(ctx, "TREK stored an amount other than the one noccounting sent; the expense exists without the total it was recorded with",
			"trip_id", r.tripID, "item_id", created.Item.ID, "name", e.Name,
			"sent", body.TotalPrice, "stored", created.Item.TotalPrice)
	}

	if unlinked := unlinkedReceipts(created.Item.Receipts, body.ReceiptFileIDs); len(unlinked) > 0 {
		slog.WarnContext(ctx, "the expense was created but TREK did not link its receipt; the receipt image is on the trip and attached to nothing",
			"trip_id", r.tripID, "item_id", created.Item.ID, "name", e.Name, "file_ids", unlinked)
	}

	slog.DebugContext(ctx, "created a TREK budget item",
		"trip_id", r.tripID, "item_id", created.Item.ID, "name", e.Name, "currency", e.Currency)
	return nil
}

type createdItem struct {
	Item struct {
		ID         int64               `json:"id"`
		TotalPrice float64             `json:"total_price"`
		Receipts   []budgetItemReceipt `json:"receipts"`
	} `json:"item"`
}

// maxDeletedReplays bounds how often one expense can be filed, lose its answer
// and be deleted before filing it again gives up.
const maxDeletedReplays = 5

// postBudgetItem creates the item under the context's idempotency key. TREK
// answers a key it has seen with the answer it kept, even when that item was
// deleted since; a retry that gets such an answer goes on to the next key.
func (r *tripRepo) postBudgetItem(ctx context.Context, body budgetItemRequest) (createdItem, error) {
	key := idempotency.Key(ctx)
	for attempt := 1; ; attempt++ {
		var created createdItem
		err := r.client.doIdempotent(ctx, http.MethodPost, tripPath(r.tripID, budgetPathSuffix), key, body, &created)
		// A create whose answer was lost may have gone through too.
		r.budgetCache.invalidate()
		if err != nil {
			return createdItem{}, err
		}
		if key == "" || !idempotency.Retried(ctx) || r.listed(ctx, created.Item.ID) {
			return created, nil
		}
		if attempt == maxDeletedReplays {
			return createdItem{}, fmt.Errorf("TREK answered %d keys in a row with items that are deleted", attempt)
		}
		slog.InfoContext(ctx, "TREK answered a retried create with an item deleted since; creating it anew",
			"trip_id", r.tripID, "item_id", created.Item.ID)
		key = fmt.Sprintf("%s.%d", idempotency.Key(ctx), attempt+1)
	}
}

// listed reports whether the item is on the trip. When the budget cannot be
// read it counts as listed: taking it for deleted could file it twice.
func (r *tripRepo) listed(ctx context.Context, itemID int64) bool {
	items, err := r.budgetItems(ctx)
	if err != nil {
		slog.WarnContext(ctx, "could not check whether an item is still on the trip", "trip_id", r.tripID, "item_id", itemID, "error", err)
		return true
	}
	return slices.ContainsFunc(items, func(item budgetItem) bool { return item.ID == itemID })
}

func unlinkedReceipts(stored []budgetItemReceipt, wanted []int64) []int64 {
	if len(wanted) == 0 {
		return nil
	}

	linked := make(map[int64]bool, len(stored))
	for _, receipt := range stored {
		linked[receipt.ID] = true
	}

	unlinked := make([]int64, 0, len(wanted))
	for _, id := range wanted {
		if !linked[id] {
			unlinked = append(unlinked, id)
		}
	}
	return unlinked
}

func (r *tripRepo) newBudgetItem(ctx context.Context, e *domain.Expense) (budgetItemRequest, error) {
	if err := validateExpense(e); err != nil {
		return budgetItemRequest{}, err
	}

	total, err := majorUnits(e.Price, e.Currency)
	if err != nil {
		return budgetItemRequest{}, err
	}

	rate, err := rateForWrite(ctx, e.Currency, r.baseCurrency, e.ExchangeRate, r.rates)
	if err != nil {
		return budgetItemRequest{}, fmt.Errorf("the rate to store for the %s expense %q: %w", e.Currency, e.Name, err)
	}

	payer, err := r.payerFor(ctx, e)
	if err != nil {
		return budgetItemRequest{}, err
	}
	payers, err := PayerInput(payer, total)
	if err != nil {
		return budgetItemRequest{}, err
	}

	participants, err := r.participantsFor(ctx, e)
	if err != nil {
		return budgetItemRequest{}, err
	}

	lineParts, err := r.linePartsFor(ctx, e)
	if err != nil {
		return budgetItemRequest{}, err
	}
	receipt := *e
	if lineParts == nil {
		receipt.ReceiptItems = linesForTotal(e)
	}
	lines, err := r.ticketLines(&receipt, participants, lineParts)
	if err != nil {
		return budgetItemRequest{}, err
	}
	var ticket string
	if len(lines) > 0 {
		if ticket, err = encodeTicket(e, lines); err != nil {
			return budgetItemRequest{}, err
		}
	}

	body := budgetItemRequest{
		Name:           strings.TrimSpace(e.Name),
		Category:       string(e.Category),
		Currency:       e.Currency,
		TotalPrice:     total,
		ExchangeRate:   rate,
		ExpenseDate:    e.ShoppedAt.Format(time.DateOnly),
		Payers:         payersKey(payers),
		MemberIDs:      &participants,
		ReceiptFileIDs: receiptFileIDs(e),
		TicketJSON:     ticket,
	}

	// Lines for different people make a receipt split, which TREK settles from
	// each member's amount; TREK's own editor sends them worked out the same way.
	if lineParts != nil {
		members, err := memberShares(e, total, participants, lines)
		if err != nil {
			return budgetItemRequest{}, err
		}
		ids := make([]int64, 0, len(members))
		for _, member := range members {
			ids = append(ids, member.UserID)
		}
		body.Members = &members
		body.MemberIDs = &ids
	}
	return body, nil
}

// linesForTotal are the lines of a receipt everyone shares, made to add up to
// the expense's total. TREK's editor (useExpenseForm.ts, v5.3.0) opens any
// expense that has receipt lines as a receipt and takes the total from them, so
// lines without the tax, or from before the total was changed, would change the
// amount the next time it is saved there. A line with no price stays for
// ticketLines to report.
func linesForTotal(e *domain.Expense) []domain.ReceiptItem {
	lines := expense.WholeLines(e.ReceiptItems, e.Price)
	for _, line := range e.ReceiptItems {
		if line.Price <= 0 {
			lines = append(lines, line)
		}
	}
	return lines
}

func receiptFileIDs(e *domain.Expense) []int64 {
	fileID, err := strconv.ParseInt(strings.TrimSpace(e.ReceiptURL), 10, 64)
	if err != nil || fileID <= 0 {
		slog.Debug("the expense names no receipt file id, so this write links no receipt",
			"name", e.Name, "receipt", e.ReceiptURL)
		return nil
	}
	return []int64{fileID}
}

func payersKey(payers []TrekPayer) *[]TrekPayer {
	if payers == nil {
		return nil
	}
	return &payers
}

func (r *tripRepo) payerFor(ctx context.Context, e *domain.Expense) (*Payer, error) {
	if strings.TrimSpace(e.PaidByID) == "" {
		return nil, nil
	}
	if r.payers == nil {
		return nil, fmt.Errorf("%w: %q names payer %q and no payer resolver is configured, so it would be stored as paid by nobody",
			ErrInvalidExpense, e.Name, e.PaidByID)
	}

	payer, err := r.payers.Resolve(ctx, PayerRef{ID: e.PaidByID})
	if err != nil {
		return nil, fmt.Errorf("the payer of %q: %w", e.Name, err)
	}
	return payer, nil
}

func (r *tripRepo) participantsFor(ctx context.Context, e *domain.Expense) ([]int64, error) {
	if r.payers == nil {
		return nil, fmt.Errorf("%w: %q is shared between the trip and no roster is configured to name who is on it",
			ErrInvalidExpense, e.Name)
	}

	participants, err := r.payers.Participants(ctx, e.ParticipantIDs)
	if err != nil {
		return nil, fmt.Errorf("who shares %q: %w", e.Name, err)
	}
	return participants, nil
}

// Omitted ticket_json preserves existing lines; omitted payers and total_price
// preserve who paid how much.
type budgetItemRequest struct {
	Name         string          `json:"name"`
	Category     string          `json:"category"`
	Currency     domain.Currency `json:"currency"`
	TotalPrice   float64         `json:"total_price,omitempty"`
	ExchangeRate float64         `json:"exchange_rate"`
	Note         string          `json:"note"`
	ExpenseDate  string          `json:"expense_date"`
	Payers       *[]TrekPayer    `json:"payers,omitempty"`
	MemberIDs    *[]int64        `json:"member_ids,omitempty"`
	// Members carries each person's amount, only on a receipt split line by line.
	Members *[]budgetItemMember `json:"members,omitempty"`

	ReceiptFileIDs []int64 `json:"receipt_file_ids,omitempty"`
	TicketJSON     string  `json:"ticket_json,omitempty"`
}

func validateExpense(e *domain.Expense) error {
	if e == nil {
		return fmt.Errorf("%w: there is no expense to write", ErrInvalidExpense)
	}
	if strings.TrimSpace(e.Name) == "" {
		return fmt.Errorf("%w: %q has no name, and TREK's create schema requires one", ErrInvalidExpense, e.Name)
	}
	if !e.Category.IsValid() {
		return fmt.Errorf("%w: %q has the category %q, which is not one of TREK's cost categories", ErrInvalidExpense, e.Name, e.Category)
	}
	if e.Price == 0 {
		return fmt.Errorf("%w: the amount of %q is 0, which TREK stores as an expense with no amount", ErrInvalidExpense, e.Name)
	}
	if e.ShoppedAt.IsZero() {
		return fmt.Errorf("%w: the date of %q is not set, and the zero time would be stored as 0001-01-01", ErrInvalidExpense, e.Name)
	}
	return nil
}

var minorUnitsPerUnit = map[domain.Currency]int32{
	domain.CurrencyTWD: 1,
	domain.CurrencyJPY: 1,
}

const maxMinorAmount = uint64(1) << 53

func minorUnitsFor(currency domain.Currency) (int32, bool) {
	perUnit, known := minorUnitsPerUnit[domain.Currency(strings.ToUpper(string(currency)))]
	return perUnit, known
}

func majorUnits(amount uint64, currency domain.Currency) (float64, error) {
	perUnit, known := minorUnitsFor(currency)
	if !known {
		return 0, fmt.Errorf("%w: %d %s cannot be written in major units, because noccounting has no minor-unit table entry for %s",
			ErrInvalidExpense, amount, currency, currency)
	}
	if amount > maxMinorAmount {
		return 0, fmt.Errorf("%w: %d %s does not fit a float64 exactly, so TREK would store a different amount", ErrInvalidExpense, amount, currency)
	}

	return decimal.NewFromUint64(amount).Div(decimal.NewFromInt32(perUnit)).InexactFloat64(), nil
}

func minorUnits(amount float64, currency domain.Currency) (uint64, error) {
	perUnit, known := minorUnitsFor(currency)
	if !known {
		return 0, fmt.Errorf("a stored amount of %v %s cannot be read in minor units, because noccounting has no minor-unit table entry for %s",
			amount, currency, currency)
	}
	if !isPositiveNumber(amount) {
		return 0, fmt.Errorf("the stored amount %v %s is not a positive amount of money", amount, currency)
	}

	minor := decimal.NewFromFloat(amount).Mul(decimal.NewFromInt32(perUnit)).Round(0)
	whole := minor.BigInt()
	if !whole.IsUint64() || whole.BitLen() > 63 {
		return 0, fmt.Errorf("the stored amount %v %s is larger than noccounting can hold", amount, currency)
	}
	return whole.Uint64(), nil
}

func (r *tripRepo) QueryExpenses(ctx context.Context) ([]domain.Expense, error) {
	return r.QueryExpensesWithFilter(ctx, expense.ExpenseFilter{})
}

func (r *tripRepo) QueryExpensesWithFilter(ctx context.Context, filter expense.ExpenseFilter) ([]domain.Expense, error) {
	listed, err := r.listExpenses(ctx)
	if err != nil {
		return nil, err
	}
	sortExpenses(listed)
	return selectExpenses(listed, filter)
}

func (r *tripRepo) UpdateExpense(ctx context.Context, e *domain.Expense) error {
	if e == nil {
		return fmt.Errorf("%w: there is no expense to update", ErrInvalidExpense)
	}
	itemID, err := budgetItemID(e.ID)
	if err != nil {
		return err
	}

	if e.SplitLocked {
		return r.updateLockedExpense(ctx, itemID, e)
	}

	row, err := r.storedRowOf(ctx, itemID)
	if err != nil {
		return err
	}
	// The amounts were set after e was read, and this update would clear them.
	if row.item.splitLocked() {
		return fmt.Errorf("%w: %q was given amounts per person in TREK", domain.ErrUnsupportedSplit, e.Name)
	}
	// Either side can be the newer one: e may have been read before the others
	// were added in TREK, or before they were taken off.
	if e.SeveralPayers() || row.item.severalPayers() {
		return r.updateKeepingPayers(ctx, itemID, e, row)
	}

	body, err := r.editedBudgetItem(ctx, e, row)
	if err != nil {
		return err
	}
	// TREK keeps absent payers; an empty array clears them.
	if body.Payers == nil {
		body.Payers = &[]TrekPayer{}
	}

	return r.putBudgetItem(ctx, itemID, e, body, body.TotalPrice)
}

// editedBudgetItem is e as the update of row, with what e does not say kept: the
// text of the note, an amount finer than whole units, and who shares it.
func (r *tripRepo) editedBudgetItem(ctx context.Context, e *domain.Expense, row storedRow) (budgetItemRequest, error) {
	edited := *e
	if len(edited.ParticipantIDs) == 0 {
		edited.ParticipantIDs = row.item.memberIDs()
	}
	body, err := r.newBudgetItem(ctx, &edited)
	if err != nil {
		return budgetItemRequest{}, err
	}
	body.Note = encodeNote(e.Method, row.noteText)
	r.keepStoredAmount(&body, &edited, row.item)
	// An empty array has TREK write the split anew, which also clears the number
	// of people an expense nobody shares is planned for.
	if len(edited.ParticipantIDs) == 0 {
		body.MemberIDs = nil
	}
	return body, nil
}

// updateKeepingPayers edits an expense several people paid for. The payers and
// the total they add up to are left out of the update, so TREK keeps both.
func (r *tripRepo) updateKeepingPayers(ctx context.Context, itemID int64, e *domain.Expense, row storedRow) error {
	field, err := r.paymentChange(e, row.item)
	if err != nil {
		return err
	}
	if field != "" {
		return fmt.Errorf("%w: the %s of %q", domain.ErrSeveralPayers, field, e.Name)
	}

	// The first payer may have left the trip since, which is no reason to refuse
	// an edit that does not write them.
	unpaid := *e
	unpaid.PaidByID = ""
	body, err := r.editedBudgetItem(ctx, &unpaid, row)
	if err != nil {
		return err
	}
	body.Payers, body.TotalPrice = nil, 0

	return r.putBudgetItem(ctx, itemID, e, body, row.item.TotalPrice)
}

// keepStoredAmount puts the stored total and line prices into an edit that did
// not change the amount. TREK takes amounts to the hundredth, which e's whole
// units round, so writing e.Price back would change what the expense cost.
func (r *tripRepo) keepStoredAmount(body *budgetItemRequest, e *domain.Expense, stored budgetItem) {
	currency := stored.currencyOr(r.baseCurrency)
	if !sameCurrency(e.Currency, currency) {
		return
	}
	price, err := minorUnits(stored.TotalPrice, currency)
	if err != nil || price != e.Price {
		return
	}

	whole := body.TotalPrice == stored.TotalPrice
	body.TotalPrice = stored.TotalPrice
	if body.Payers != nil {
		for i := range *body.Payers {
			(*body.Payers)[i].Amount = stored.TotalPrice
		}
	}
	if body.TicketJSON == "" {
		return
	}
	// Shared by nobody, the stored lines are kept with whoever is on them.
	if len(*body.MemberIDs) == 0 {
		body.TicketJSON = ""
		return
	}
	if ticket := storedTicket(e, stored, *body.MemberIDs); ticket != "" {
		body.TicketJSON = ticket
	} else if !whole {
		// The lines written for e.Price would miss the total kept above.
		body.TicketJSON = ""
	}
}

// storedTicket is the stored receipt shared by participants at its stored
// prices, or empty when e changes its lines or they do not add up to the total.
func storedTicket(e *domain.Expense, stored budgetItem, participants []int64) string {
	var receipt ticketReceipt
	if err := json.Unmarshal([]byte(stored.TicketJSON), &receipt); err != nil || len(receipt.Items) == 0 {
		return ""
	}
	unchanged := slices.EqualFunc(e.ReceiptItems, decodeTicketJSON(stored.TicketJSON, e.Currency),
		func(a, b domain.ReceiptItem) bool { return a.Name == b.Name && a.Price == b.Price })
	split, err := splitTicketLines(receipt.Items)
	if !unchanged || err != nil || split.total != hundredths(decimal.NewFromFloat(stored.TotalPrice)) {
		return ""
	}
	for i := range receipt.Items {
		receipt.Items[i].Parts = participants
	}
	ticket, err := encodeTicket(e, receipt.Items)
	if err != nil {
		return ""
	}
	return ticket
}

// lockedItemRequest is an edit of an expense whose people owe amounts of their
// own. TREK keeps every field an update leaves out, so the total, the payers,
// each member's amount and the receipt lines stay exactly as stored.
type lockedItemRequest struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	Note        string `json:"note"`
	ExpenseDate string `json:"expense_date"`
}

func (r *tripRepo) updateLockedExpense(ctx context.Context, itemID int64, e *domain.Expense) error {
	if err := validateExpense(e); err != nil {
		return err
	}
	row, err := r.storedRowOf(ctx, itemID)
	if err != nil {
		return err
	}
	field, err := r.lockedChange(e, row.item)
	if err != nil {
		return err
	}
	if field != "" {
		return fmt.Errorf("%w: the %s of %q can only be changed in TREK", domain.ErrUnsupportedSplit, field, e.Name)
	}
	return r.putBudgetItem(ctx, itemID, e, lockedItemRequest{
		Name:        strings.TrimSpace(e.Name),
		Category:    string(e.Category),
		Note:        encodeNote(e.Method, row.noteText),
		ExpenseDate: e.ShoppedAt.Format(time.DateOnly),
	}, row.item.TotalPrice)
}

// lockedChange names the first thing e changes that the stored members' amounts
// hang on, or nothing when e leaves all of them alone.
func (r *tripRepo) lockedChange(e *domain.Expense, item budgetItem) (string, error) {
	if field, err := r.paymentChange(e, item); err != nil || field != "" {
		return field, err
	}
	currency := item.currencyOr(r.baseCurrency)
	if !sameMembers(e.ParticipantIDs, item.memberIDs()) {
		return "split", nil
	}
	// A row without a frozen rate was read at whatever was quoted then, so there is no stored rate to differ from.
	if !sameCurrency(currency, r.baseCurrency) && hasRate(e.ExchangeRate) && hasFrozenRate(item.ExchangeRate) {
		rate, err := fromTrekRate(item.ExchangeRate)
		if err != nil {
			return "", err
		}
		if !e.ExchangeRate.Equal(rate) {
			return "exchange rate", nil
		}
	}
	return "", nil
}

// paymentChange names the first thing e changes about what was paid and by whom,
// or nothing when e leaves all of it alone.
func (r *tripRepo) paymentChange(e *domain.Expense, item budgetItem) (string, error) {
	currency := item.currencyOr(r.baseCurrency)
	if !sameCurrency(e.Currency, currency) {
		return "currency", nil
	}
	price, err := minorUnits(item.TotalPrice, currency)
	if err != nil {
		return "", err
	}
	if e.Price != price {
		return "amount", nil
	}
	if e.PaidByID != trekUserID(item.payerID()) {
		return "payer", nil
	}
	return "", nil
}

func sameMembers(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// putBudgetItem sends body as the update of e's row, which TREK should answer with total.
func (r *tripRepo) putBudgetItem(ctx context.Context, itemID int64, e *domain.Expense, body any, total float64) error {
	var updated struct {
		Item struct {
			TotalPrice float64 `json:"total_price"`
		} `json:"item"`
	}
	err := r.client.do(ctx, http.MethodPut, r.budgetItemPath(itemID), body, &updated)
	r.budgetCache.invalidate()
	if err != nil {
		return fmt.Errorf("updating the TREK budget item %d for %q: %w", itemID, e.Name, err)
	}

	if math.Abs(updated.Item.TotalPrice-total) > storedAmountTolerance {
		slog.WarnContext(ctx, "TREK answered an edit with an amount other than the one expected; the expense no longer has the total it should",
			"trip_id", r.tripID, "item_id", itemID, "name", e.Name,
			"want", total, "stored", updated.Item.TotalPrice)
	}
	slog.DebugContext(ctx, "updated a TREK budget item",
		"trip_id", r.tripID, "item_id", itemID, "name", e.Name, "currency", e.Currency)
	return nil
}

const storedAmountTolerance = 1e-6

type storedRow struct {
	item     budgetItem
	noteText string
}

func (r *tripRepo) budgetItems(ctx context.Context) ([]budgetItem, error) {
	if r.budgetCache != nil {
		return r.budgetCache.get(ctx, r.client, r.tripID)
	}
	var resp budgetItemsResponse
	if err := r.client.do(ctx, http.MethodGet, tripPath(r.tripID, budgetPathSuffix), nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// storedRowOf reads the item from TREK rather than from the cache: what an
// update may overwrite depends on it, and somebody may just have changed it there.
func (r *tripRepo) storedRowOf(ctx context.Context, itemID int64) (storedRow, error) {
	r.budgetCache.invalidate()
	items, err := r.budgetItems(ctx)
	if err != nil {
		return storedRow{}, fmt.Errorf("reading the TREK budget of trip %d to keep the note of item %d: %w", r.tripID, itemID, err)
	}

	for _, item := range items {
		if item.ID == itemID {
			_, text := decodeNote(item.Note)
			if strings.HasPrefix(text, legacyTicketPrefix) {
				slog.DebugContext(ctx, "the stored note carries TREK's own receipt payload, which is not text and is not written back as a note",
					"trip_id", r.tripID, "item_id", itemID)
				text = ""
			}
			return storedRow{item: item, noteText: text}, nil
		}
	}

	slog.WarnContext(ctx, "the budget item an update names is not in the listing, so its note can only be written from the method",
		"trip_id", r.tripID, "item_id", itemID)
	return storedRow{}, nil
}

func (r *tripRepo) DeleteExpense(ctx context.Context, id string) error {
	itemID, err := budgetItemID(id)
	if err != nil {
		return err
	}

	var removed struct {
		Success bool `json:"success"`
	}
	err = r.client.do(ctx, http.MethodDelete, r.budgetItemPath(itemID), nil, &removed)
	r.budgetCache.invalidate()
	// TREK also answers 404 for a trip the account is no longer on, whose budget
	// cannot be read either.
	if apiErr := new(APIError); errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound && !r.listed(ctx, itemID) {
		return fmt.Errorf("deleting the TREK budget item %d: %w", itemID, errors.Join(domain.ErrExpenseNotFound, err))
	}
	if err != nil {
		return fmt.Errorf("deleting the TREK budget item %d: %w", itemID, err)
	}
	if !removed.Success {
		return fmt.Errorf("TREK answered the delete of its budget item %d without saying it removed it", itemID)
	}

	slog.InfoContext(ctx, "deleted a TREK budget item, permanently", "trip_id", r.tripID, "item_id", itemID)
	return nil
}

func budgetItemID(id string) (int64, error) {
	raw := strings.TrimSpace(id)
	if raw == "" {
		return 0, fmt.Errorf("%w: there is no expense id, so there is no row to address", ErrInvalidExpense)
	}

	itemID, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || itemID <= 0 {
		return 0, fmt.Errorf("%w: %q is not a TREK budget item id, which is a positive whole number", ErrInvalidExpense, id)
	}
	return itemID, nil
}

func (r *tripRepo) budgetItemPath(itemID int64) string {
	return tripPath(r.tripID, budgetPathSuffix+"/"+strconv.FormatInt(itemID, 10))
}

func (r *tripRepo) listExpenses(ctx context.Context) ([]readExpense, error) {
	if r.baseCurrency == "" {
		return nil, fmt.Errorf("reading the TREK budget of trip %d: %w", r.tripID, ErrUnknownTripCurrency)
	}

	items, err := r.budgetItems(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the TREK budget of trip %d: %w", r.tripID, err)
	}

	read := make([]readExpense, 0, len(items))
	for _, item := range items {
		decoded, err := r.expenseFrom(ctx, item)
		if err != nil {
			slog.WarnContext(ctx, "skipping a TREK budget item that could not be read; it is missing from every total",
				"trip_id", r.tripID, "item_id", item.ID, "name", item.Name,
				"expense_date", item.ExpenseDate, "currency", item.Currency, "error", err)
			continue
		}
		read = append(read, decoded)
	}

	slog.DebugContext(ctx, "read the TREK budget", "trip_id", r.tripID,
		"items", len(items), "readable", len(read))
	return read, nil
}

type readExpense struct {
	expense   domain.Expense
	createdAt time.Time
	itemID    int64
	payerID   int64
	payerRows []budgetItemPayer
}

func (r *tripRepo) expenseFrom(ctx context.Context, item budgetItem) (readExpense, error) {
	currency := item.currencyOr(r.baseCurrency)

	price, err := minorUnits(item.TotalPrice, currency)
	if err != nil {
		return readExpense{}, err
	}

	rate, err := rateForRead(ctx, item.ExchangeRate, currency, r.baseCurrency, r.rates)
	if err != nil {
		return readExpense{}, err
	}

	shoppedAt, err := time.Parse(time.DateOnly, item.ExpenseDate)
	if err != nil {
		return readExpense{}, fmt.Errorf("reading the expense date %q of item %d: %w", item.ExpenseDate, item.ID, err)
	}

	method, text := decodeNote(item.Note)
	if text != "" {
		slog.DebugContext(ctx, "a budget item carries free-form note text noccounting's domain has no field for",
			"trip_id", r.tripID, "item_id", item.ID, "text", text)
	}

	payer := item.payerID()
	lookup := item.Payers

	lines := decodeTicketJSON(item.TicketJSON, currency)
	if len(lines) == 0 && strings.TrimSpace(item.TicketJSON) != "" {
		slog.DebugContext(ctx, "a budget item carries a receipt noccounting could not read, so its expense is reported with no lines",
			"trip_id", r.tripID, "item_id", item.ID, "name", item.Name)
	}

	read := readExpense{
		expense: domain.Expense{
			ID:             strconv.FormatInt(item.ID, 10),
			Name:           item.Name,
			Price:          price,
			Currency:       currency,
			ExchangeRate:   rate,
			Category:       fromTrekCategory(item.Category),
			Method:         method,
			PaidByID:       trekUserID(payer),
			Payments:       item.payments(price, currency),
			ShoppedAt:      shoppedAt,
			ParticipantIDs: item.memberIDs(),
			SplitLocked:    item.splitLocked(),
			ReceiptURL:     item.receiptURL(),
			ReceiptItems:   lines,
		},
		createdAt: item.createdAt(),
		itemID:    item.ID,
		payerID:   payer,
		payerRows: lookup,
	}
	return read, nil
}

func trekUserID(userID int64) string {
	if userID <= 0 {
		return ""
	}
	return strconv.FormatInt(userID, 10)
}

type budgetItemsResponse struct {
	Items []budgetItem `json:"items"`
}

type budgetItem struct {
	ID           int64               `json:"id"`
	Name         string              `json:"name"`
	Category     string              `json:"category"`
	TotalPrice   float64             `json:"total_price"`
	Currency     string              `json:"currency"`
	ExchangeRate float64             `json:"exchange_rate"`
	Note         string              `json:"note"`
	ExpenseDate  string              `json:"expense_date"`
	CreatedAt    string              `json:"created_at"`
	PaidByUserID *int64              `json:"paid_by_user_id"`
	TicketJSON   string              `json:"ticket_json"`
	Payers       []budgetItemPayer   `json:"payers"`
	Members      []budgetItemMember  `json:"members"`
	Receipts     []budgetItemReceipt `json:"receipts"`
}

type budgetItemMember struct {
	UserID int64    `json:"user_id"`
	Amount *float64 `json:"amount"`
}

func (b budgetItem) currencyOr(base domain.Currency) domain.Currency {
	if strings.TrimSpace(b.Currency) == "" {
		return base
	}
	return domain.Currency(b.Currency)
}

// splitLocked reports amounts of the members' own that an equal split between
// the people memberIDs names would not come to.
func (b budgetItem) splitLocked() bool {
	custom := slices.ContainsFunc(b.Members, func(m budgetItemMember) bool { return m.Amount != nil })
	return custom && b.soleSharer() == 0
}

// soleSharer is the one person who owes all of an expense split by amounts, 0
// when there is no such person. Others may be listed at zero, as a receipt whose
// lines all went to one person is. An amount that is not the total does not
// count: TREK settles it as it stands, and an equal split would change it.
func (b budgetItem) soleSharer() int64 {
	var sharer int64
	for _, member := range b.Members {
		if member.Amount == nil {
			return 0
		}
		if *member.Amount == 0 {
			continue
		}
		if sharer != 0 || math.Abs(*member.Amount-b.TotalPrice) > storedAmountTolerance {
			return 0
		}
		sharer = member.UserID
	}
	return sharer
}

type budgetItemPayer struct {
	UserID int64   `json:"user_id"`
	Amount float64 `json:"amount"`
}

type budgetItemReceipt struct {
	ID  int64  `json:"id"`
	URL string `json:"url"`
}

func (b budgetItem) receiptURL() string {
	if len(b.Receipts) == 0 {
		return ""
	}
	return b.Receipts[0].URL
}

func (b budgetItem) payerID() int64 {
	if payerIDs := b.payerIDs(); len(payerIDs) > 0 {
		return payerIDs[0]
	}
	return 0
}

func (b budgetItem) severalPayers() bool {
	return len(b.payerIDs()) > 1
}

// payments are what each of several payers paid, in whole units that add up to
// price. Rounded one by one they can miss it by a unit or so, which the largest
// takes, where it shows least.
func (b budgetItem) payments(price uint64, currency domain.Currency) []domain.Payment {
	perUnit, known := minorUnitsFor(currency)
	if !known || !b.severalPayers() {
		return nil
	}

	payments := make([]domain.Payment, 0, len(b.Payers))
	left := decimal.NewFromUint64(price)
	largest := 0
	for _, payer := range b.Payers {
		if payer.UserID <= 0 {
			continue
		}
		amount := decimal.NewFromFloat(payer.Amount).Mul(decimal.NewFromInt32(perUnit)).Round(0)
		payments = append(payments, domain.Payment{UserID: trekUserID(payer.UserID), Amount: amount})
		left = left.Sub(amount)
		if amount.GreaterThan(payments[largest].Amount) {
			largest = len(payments) - 1
		}
	}
	payments[largest].Amount = payments[largest].Amount.Add(left)
	return payments
}

func (b budgetItem) payerIDs() []int64 {
	ids := make([]int64, 0, len(b.Payers))
	for _, payer := range b.Payers {
		if payer.UserID > 0 {
			ids = append(ids, payer.UserID)
		}
	}
	if len(ids) == 0 && b.PaidByUserID != nil && *b.PaidByUserID > 0 {
		ids = append(ids, *b.PaidByUserID)
	}
	return ids
}

// memberIDs are the people who share the expense.
func (b budgetItem) memberIDs() []string {
	if sharer := b.soleSharer(); sharer > 0 {
		return []string{trekUserID(sharer)}
	}
	ids := make([]string, 0, len(b.Members))
	for _, member := range b.Members {
		if member.UserID > 0 {
			ids = append(ids, trekUserID(member.UserID))
		}
	}
	return ids
}

func (b budgetItem) createdAt() time.Time {
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339} {
		if at, err := time.ParseInLocation(layout, b.CreatedAt, time.UTC); err == nil {
			return at
		}
	}
	return time.Time{}
}

func selectExpenses(listed []readExpense, filter expense.ExpenseFilter) ([]domain.Expense, error) {
	payer, err := filteredPayer(filter)
	if err != nil {
		return nil, err
	}
	days := newDayRange(filter)

	selected := make([]domain.Expense, 0, len(listed))
	for _, read := range listed {
		if !days.contains(read.expense.ShoppedAt) || !payer.matches(read) {
			continue
		}
		if filter.Method != nil && read.expense.Method != *filter.Method {
			continue
		}
		if filter.Limit != nil && len(selected) >= *filter.Limit {
			break
		}
		selected = append(selected, read.expense)
	}
	return selected, nil
}

type dayRange struct {
	from, to       time.Time
	hasFrom, hasTo bool
}

// TREK stores calendar dates; comparing instants would apply a timezone offset.
func newDayRange(filter expense.ExpenseFilter) dayRange {
	days := dayRange{}
	if filter.DateFrom != nil {
		days.from, days.hasFrom = calendarDay(*filter.DateFrom), true
	}
	if filter.DateTo != nil {
		days.to, days.hasTo = calendarDay(*filter.DateTo), true
	}
	return days
}

func (d dayRange) contains(day time.Time) bool {
	if d.hasFrom && day.Before(d.from) {
		return false
	}
	if d.hasTo && day.After(d.to) {
		return false
	}
	return true
}

func calendarDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

type payerFilter struct {
	userID int64
	set    bool
}

func filteredPayer(filter expense.ExpenseFilter) (payerFilter, error) {
	if filter.PaidByID == nil {
		return payerFilter{}, nil
	}

	ref, err := parseTrekUserID(PayerRef{ID: *filter.PaidByID})
	if err != nil {
		return payerFilter{}, fmt.Errorf("filtering by payer %q: %w", *filter.PaidByID, err)
	}
	if ref == 0 {
		return payerFilter{}, fmt.Errorf("%w: filtering by payer %q, which names no user", ErrInvalidPayerID, *filter.PaidByID)
	}
	return payerFilter{userID: ref, set: true}, nil
}

func (f payerFilter) matches(read readExpense) bool {
	if !f.set {
		return true
	}
	if len(read.payerRows) == 0 {
		return read.payerID == f.userID
	}
	for _, payer := range read.payerRows {
		if payer.UserID == f.userID {
			return true
		}
	}
	return false
}

func sortExpenses(listed []readExpense) {
	slices.SortFunc(listed, func(a, b readExpense) int {
		if byDate := b.expense.ShoppedAt.Compare(a.expense.ShoppedAt); byDate != 0 {
			return byDate
		}
		if byCreated := b.createdAt.Compare(a.createdAt); byCreated != 0 {
			return byCreated
		}
		return cmp.Compare(b.itemID, a.itemID)
	})
}
