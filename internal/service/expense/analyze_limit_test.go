package expense

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/omegaatt36/noccounting/domain"
)

// blockingAnalyzer holds every call until release is closed and reports each
// call that starts, so a test can count how many run at once.
type blockingAnalyzer struct {
	started chan struct{}
	release chan struct{}
}

func (a *blockingAnalyzer) Analyze(ctx context.Context, _ []byte) (*domain.ReceiptAnalysis, error) {
	a.started <- struct{}{}
	select {
	case <-a.release:
		return &domain.ReceiptAnalysis{Total: 1}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestAnalyzeReceipt_ReadsAtMostThreeAtOnce(t *testing.T) {
	analyzer := &blockingAnalyzer{started: make(chan struct{}, 10), release: make(chan struct{})}
	svc := NewService(&spyRepo{}, nil, analyzer)

	const photos, atOnce = 5, 3
	var wg sync.WaitGroup
	errs := make(chan error, photos)
	for range photos {
		wg.Go(func() {
			_, err := svc.AnalyzeReceipt(t.Context(), []byte("photo"))
			errs <- err
		})
	}

	for range atOnce {
		<-analyzer.started
	}
	if got := cap(svc.analyses); got != atOnce {
		t.Errorf("%d receipts can be read at once, want %d", got, atOnce)
	}
	select {
	case <-analyzer.started:
		t.Fatalf("a fourth receipt was read while %d were still being read", atOnce)
	default:
	}

	close(analyzer.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("AnalyzeReceipt() error = %v, want every queued receipt read", err)
		}
	}
	if got := atOnce + len(analyzer.started); got != photos {
		t.Errorf("receipts read = %d, want %d", got, photos)
	}
}

func TestAnalyzeReceipt_GivesUpWaitingWithTheCaller(t *testing.T) {
	analyzer := &blockingAnalyzer{started: make(chan struct{}, 10), release: make(chan struct{})}
	defer close(analyzer.release)
	svc := NewService(&spyRepo{}, nil, analyzer)

	for range maxConcurrentAnalyses {
		go func() { _, _ = svc.AnalyzeReceipt(t.Context(), []byte("photo")) }()
		<-analyzer.started
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := svc.AnalyzeReceipt(ctx, []byte("photo"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("AnalyzeReceipt() error = %v, want context.Canceled while every slot is taken", err)
	}
}
