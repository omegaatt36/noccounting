package trek

import (
	"context"
	"sync"
	"time"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
)

type Repo struct {
	client  *Client
	rates   rateProvider
	mu      sync.Mutex
	rosters map[int64]*PayerResolver
	budgets map[int64]*budgetCache
}

var _ expense.AccountingRepo = (*Repo)(nil)

func NewRepo(client *Client, rates rateProvider) *Repo {
	return &Repo{
		client:  client,
		rates:   rates,
		rosters: make(map[int64]*PayerResolver),
		budgets: make(map[int64]*budgetCache),
	}
}

func (r *Repo) forTrip(trip domain.Trip) *tripRepo {
	r.mu.Lock()
	defer r.mu.Unlock()
	resolver := r.rosters[trip.ID]
	if resolver == nil {
		resolver = NewPayerResolver(r.client, trip.ID)
		r.rosters[trip.ID] = resolver
	}
	bCache := r.budgets[trip.ID]
	if bCache == nil {
		bCache = newBudgetCache(10 * time.Second)
		r.budgets[trip.ID] = bCache
	}
	return newTripRepo(r.client, trip, resolver, r.rates, bCache)
}

func (r *Repo) CreateExpense(ctx context.Context, trip domain.Trip, e *domain.Expense) error {
	return r.forTrip(trip).CreateExpense(ctx, e)
}

func (r *Repo) QueryExpenses(ctx context.Context, trip domain.Trip) ([]domain.Expense, error) {
	return r.forTrip(trip).QueryExpenses(ctx)
}

func (r *Repo) QueryExpensesWithFilter(ctx context.Context, trip domain.Trip, filter expense.ExpenseFilter) ([]domain.Expense, error) {
	return r.forTrip(trip).QueryExpensesWithFilter(ctx, filter)
}

func (r *Repo) UpdateExpense(ctx context.Context, trip domain.Trip, e *domain.Expense) error {
	return r.forTrip(trip).UpdateExpense(ctx, e)
}

func (r *Repo) DeleteExpense(ctx context.Context, trip domain.Trip, id string) error {
	return r.forTrip(trip).DeleteExpense(ctx, id)
}

func (r *Repo) Settlement(ctx context.Context, trip domain.Trip) (*domain.Settlement, error) {
	return r.forTrip(trip).Settlement(ctx)
}

func (r *Repo) RecordTransfer(ctx context.Context, trip domain.Trip, transfer domain.Transfer, day time.Time) error {
	return r.forTrip(trip).RecordTransfer(ctx, transfer, day)
}

func (r *Repo) Members(ctx context.Context, trip domain.Trip) ([]domain.Member, error) {
	return r.forTrip(trip).Members(ctx)
}

func (r *Repo) ReceiptImage(ctx context.Context, trip domain.Trip, id string) ([]byte, error) {
	return r.forTrip(trip).ReceiptImage(ctx, id)
}

func (r *Repo) AttachReceipt(ctx context.Context, trip domain.Trip, id, fileID string) error {
	return r.forTrip(trip).AttachReceipt(ctx, id, fileID)
}

func (r *Repo) TrashFile(ctx context.Context, trip domain.Trip, fileID string) (bool, error) {
	return r.forTrip(trip).TrashFile(ctx, fileID)
}

func (r *Repo) UploadFile(ctx context.Context, trip domain.Trip, filePath string) (string, error) {
	return r.forTrip(trip).UploadFile(ctx, filePath)
}
