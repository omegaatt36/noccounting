package bot

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
)

// fakeStateFiles is a directory that outlives the handlers of a test.
type fakeStateFiles struct {
	mu       sync.Mutex
	files    fstest.MapFS
	writeErr error
}

func newFakeStateFiles() *fakeStateFiles { return &fakeStateFiles{files: fstest.MapFS{}} }

func (f *fakeStateFiles) FS() fs.FS {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.files)
}

func (f *fakeStateFiles) Write(name string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writeErr != nil {
		return f.writeErr
	}
	f.files[name] = &fstest.MapFile{Data: slices.Clone(data), ModTime: time.Now()}
	return nil
}

func (f *fakeStateFiles) Remove(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, name)
	return nil
}

func (f *fakeStateFiles) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.files))
}

// errKilled is what a double panics with where a test has the process killed.
var errKilled = errors.New("killed")

func isKill(recovered any) bool {
	err, ok := recovered.(error)
	return ok && errors.Is(err, errKilled)
}

// untilKilled runs a handler that a double kills half way.
func untilKilled(t *testing.T, handle func() error) {
	t.Helper()
	defer func() {
		if recovered := recover(); !isKill(recovered) {
			t.Fatalf("recovered %v, want the process killed on the way", recovered)
		}
	}()
	err := handle()
	t.Fatalf("finished with %v, want the process killed on the way", err)
}

// restartable is one chat whose noccounting can be started again over the same files.
type restartable struct {
	t        *testing.T
	repo     expense.AccountingRepo
	analyzer expense.ReceiptAnalyzer
	files    *fakeStateFiles
	api      *spyBotAPI
	*Handler
}

func startRestartable(t *testing.T, repo expense.AccountingRepo, analyzer expense.ReceiptAnalyzer) *restartable {
	t.Helper()
	r := &restartable{t: t, repo: repo, analyzer: analyzer, files: newFakeStateFiles(), api: &spyBotAPI{}}
	r.restart()
	return r
}

func (r *restartable) restart() {
	r.t.Helper()
	r.Handler = newTestHandler(r.repo, r.analyzer)
	r.restoreFrom(r.files)
	r.resume(r.api)
}

func (r *restartable) sendPhoto() error {
	r.api.fileReader = io.NopCloser(strings.NewReader("jpeg"))
	return r.handlePhoto(newPhotoContext(r.api))
}

func (r *restartable) sendsPhoto() string {
	r.t.Helper()
	if err := r.sendPhoto(); err != nil {
		r.t.Fatal(err)
	}
	return onlyPendingReceipt(r.t, r.Handler)
}

func (r *restartable) press(action, id string) {
	r.t.Helper()
	receiptTap(r.t, r.Handler, r.api, receiptData(action, id))
}

func TestRestart_AWaitingReceiptIsFiledWithItsPhoto(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	r := startRestartable(t, repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id := r.sendsPhoto()
	drawn := r.api.editCalls

	r.restart()
	if r.api.editCalls != drawn || len(r.api.sent) != 1 {
		t.Errorf("a card whose buttons still work was drawn again: %q", r.api.lastEdit())
	}
	r.press("toggle_method", id)
	r.restart()
	r.press("total", id)
	typeText(t, r.Handler, r.api, "1500")
	r.restart()
	r.press("single", id)

	if len(repo.createdExpenses) != 1 {
		t.Fatalf("filed %d expenses, want 1", len(repo.createdExpenses))
	}
	filed := repo.createdExpenses[0]
	if filed.Price != 1500 || filed.Name != "松屋 午餐" || filed.Currency != domain.CurrencyJPY || len(filed.ReceiptItems) != 3 {
		t.Errorf("filed %+v, want the receipt as it was changed", filed)
	}
	if filed.Method != domain.PaymentMethodCash || filed.ReceiptURL != "file-id" || repo.uploadCalls != 1 {
		t.Errorf("filed %+v after %d uploads, want the method picked and the photo", filed, repo.uploadCalls)
	}
	if got := r.files.names(); !slices.Equal(got, []string{"filed-" + id + ".json"}) {
		t.Errorf("files = %v, want only what undo needs", got)
	}
}

func TestRestart_ATypedExpenseStillWaits(t *testing.T) {
	repo := &spyAccountingRepo{}
	r := startRestartable(t, repo, nil)
	typeText(t, r.Handler, r.api, "拉麵 1200")
	id := onlyPendingReceipt(t, r.Handler)

	r.restart()
	r.press("single", id)

	if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].Price != 1200 || repo.uploadCalls != 0 {
		t.Errorf("filed %+v after %d uploads, want the line and no photo", repo.createdExpenses, repo.uploadCalls)
	}
}

func TestRestart_ACancelledReceiptStaysCancelled(t *testing.T) {
	for name, cancel := range map[string]func(r *restartable, id string){
		"from its card": func(r *restartable, id string) { r.press("cancel", id) },
		"with /cancel": func(r *restartable, _ string) {
			if err := r.handleCancel(newCallbackContext(r.api, "")); err != nil {
				r.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := startRestartable(t, &spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
			id := r.sendsPhoto()

			cancel(r, id)
			if got := r.files.names(); len(got) != 0 {
				t.Errorf("files = %v, want the photo and the receipt gone", got)
			}
			r.restart()
			if got := r.receipts.Count(testTelegramUserID); got != 0 {
				t.Errorf("%d receipts came back", got)
			}
		})
	}
}

func TestRestart_AFailedFilingIsTriedAgainAsTheSameWrite(t *testing.T) {
	repo := &spyAccountingRepo{createErr: errors.New("trek down"), uploadResult: "77"}
	r := startRestartable(t, repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id := r.sendsPhoto()
	r.press("single", id)

	r.restart()
	repo.createErr = nil
	r.press("single", id)

	if len(repo.createKeys) != 2 || repo.createKeys[0] != repo.createKeys[1] || !slices.Equal(repo.retries, []bool{false, true}) {
		t.Errorf("keys %q sent as retries %v, want the same key and only the second a retry", repo.createKeys, repo.retries)
	}
	if repo.uploadCalls != 1 || len(repo.createdExpenses) != 1 || repo.createdExpenses[0].ReceiptURL != "77" {
		t.Errorf("uploaded %d times and filed %+v, want the photo from the first try", repo.uploadCalls, repo.createdExpenses)
	}
}

// killedOnceFiled is TREK storing the expense while noccounting is killed.
type killedOnceFiled struct {
	*spyAccountingRepo
	kill bool
}

func (k *killedOnceFiled) CreateExpense(ctx context.Context, selected domain.Trip, e *domain.Expense) error {
	err := k.spyAccountingRepo.CreateExpense(ctx, selected, e)
	if k.kill {
		panic(errKilled)
	}
	return err
}

func (k *killedOnceFiled) DeleteExpense(ctx context.Context, selected domain.Trip, id string) error {
	err := k.spyAccountingRepo.DeleteExpense(ctx, selected, id)
	if k.kill {
		panic(errKilled)
	}
	return err
}

func TestRestart_KilledWhileFilingAsksToPressAgain(t *testing.T) {
	repo := &killedOnceFiled{spyAccountingRepo: &spyAccountingRepo{uploadResult: "77"}, kill: true}
	r := startRestartable(t, repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id := r.sendsPhoto()
	data := receiptData("single", id)
	untilKilled(t, func() error { return r.handleReceiptCallback(newCallbackContext(r.api, data), data) })

	r.restart()
	if card := r.api.lastEdit(); !strings.Contains(card, "記到一半") || !slices.Contains(buttonData(lastMarkup(r.api)), data) {
		t.Fatalf("card = %q, want it to say so with 整筆記 to press again", card)
	}
	drawn := r.api.editCalls
	r.restart()
	if r.api.editCalls != drawn {
		t.Error("the next restart said it again")
	}

	repo.kill = false
	r.press("single", id)
	if len(repo.createKeys) != 2 || repo.createKeys[0] != repo.createKeys[1] || !repo.retries[1] {
		t.Errorf("keys %q, retries %v; want TREK to know it for the same write", repo.createKeys, repo.retries)
	}
	if repo.uploadCalls != 1 || repo.createdExpenses[1].ReceiptURL != "77" {
		t.Errorf("uploaded %d times, filed with %q, want the photo uploaded before", repo.uploadCalls, repo.createdExpenses[1].ReceiptURL)
	}
}

func TestRestart_KilledBeforeTheFiledReceiptIsLetGo(t *testing.T) {
	r := startRestartable(t, &spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id := r.sendsPhoto()
	waiting := r.files.files["receipt-"+id+".json"]
	r.press("single", id)
	r.files.files["receipt-"+id+".json"] = waiting

	r.restart()

	if r.receipts.Count(testTelegramUserID) != 0 || r.filed.Get(testTelegramUserID, id) == nil {
		t.Error("a filed receipt waits to be filed again")
	}
}

type killedAnalyzer struct {
	queuedAnalyzer
	kill bool
}

func (k *killedAnalyzer) Analyze(ctx context.Context, photo []byte) (*domain.ReceiptAnalysis, error) {
	if k.kill {
		k.photos = append(k.photos, photo)
		panic(errKilled)
	}
	return k.queuedAnalyzer.Analyze(ctx, photo)
}

func TestRestart_KilledWhileReadingKeepsThePhoto(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	analyzer := &killedAnalyzer{kill: true, queuedAnalyzer: queuedAnalyzer{
		results: []*domain.ReceiptAnalysis{nil, nil, newTestAnalysis()}, errs: make([]error, 3),
	}}
	r := startRestartable(t, repo, analyzer)
	untilKilled(t, r.sendPhoto)

	r.restart()
	id := onlyPendingReceipt(t, r.Handler)
	if card := r.api.lastEdit(); !strings.Contains(card, "辨識到一半") || !slices.Contains(buttonData(lastMarkup(r.api)), receiptData("reread", id)) {
		t.Fatalf("card = %q, want it to offer reading the photo again", card)
	}
	if len(analyzer.photos) != 1 {
		t.Fatal("the photo was read again by itself, which would kill the process on every start")
	}

	data := receiptData("reread", id)
	untilKilled(t, func() error { return r.handleReceiptCallback(newCallbackContext(r.api, data), data) })
	r.restart()
	if card := r.api.lastEdit(); !strings.Contains(card, "辨識到一半") {
		t.Fatalf("card = %q after being killed again, want the same offer", card)
	}

	analyzer.kill = false
	r.press("reread", id)
	r.restart()
	r.press("single", id)
	if !bytes.Equal(analyzer.photos[2], []byte("jpeg")) {
		t.Errorf("read %q the last time, want the photo sent", analyzer.photos[2])
	}
	if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].Price != 1280 || repo.createdExpenses[0].ReceiptURL != "file-id" {
		t.Errorf("filed %+v, want what was read, with its photo", repo.createdExpenses)
	}
}

func TestRestart_AFiledReceiptIsStillUndone(t *testing.T) {
	repo := &killedOnceFiled{spyAccountingRepo: &spyAccountingRepo{uploadResult: "77"}}
	r := startRestartable(t, repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id := r.sendsPhoto()
	r.press("split", id)

	r.restart()
	filedCallback(t, r.Handler, r.api, "undo", id)
	repo.kill = true
	confirm := "filed|undo_confirm|" + id
	untilKilled(t, func() error { return r.handleFiledCallback(newCallbackContext(r.api, confirm), confirm) })

	r.restart()
	repo.kill = false
	repo.deletedExpenseIDs = nil
	filedCallback(t, r.Handler, r.api, "undo_confirm", id)
	if !slices.Equal(repo.deletedExpenseIDs, []string{"exp-1", "exp-2", "exp-3"}) || !slices.Equal(repo.trashedFiles, []string{"77"}) {
		t.Errorf("deleted %v and trashed %v, want every line and the photo", repo.deletedExpenseIDs, repo.trashedFiles)
	}

	r.restart()
	again := filedCallback(t, r.Handler, r.api, "undo_confirm", id)
	if len(repo.deletedExpenseIDs) != 3 || again.responded[0].Text != "這張已經撤銷了" {
		t.Errorf("answered %q after %d deletes, want it known as undone", again.responded[0].Text, len(repo.deletedExpenseIDs))
	}
}

func TestRestart_ForgetsWhatExpired(t *testing.T) {
	r := startRestartable(t, &spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	filed := r.sendsPhoto()
	r.press("single", filed)
	r.sendsPhoto()

	later := time.Now().Add(pendingReceiptTTL + time.Minute)
	r.receipts.now = func() time.Time { return later }
	r.filed.now = r.receipts.now
	r.receipts.Sweep()
	r.filed.Sweep()

	if got := r.files.names(); len(got) != 0 {
		t.Errorf("files = %v, want none left after a day", got)
	}
}

func TestRestart_LeavesOutFilesItCannotRead(t *testing.T) {
	r := startRestartable(t, &spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	r.sendsPhoto()
	lastWritten := time.Now()
	unreadable := map[string]string{
		"receipt-000000000001.json":      `{"version":1,"user_id":12`,
		"receipt-000000000002.json":      `{"version":2,"user_id":12345}`,
		"receipt-000000000002.photo":     "jpeg",
		"receipt-000000000003.json.part": `{"ver`,
		"filed-000000000004.json":        ``,
	}
	for name, content := range unreadable {
		r.files.files[name] = &fstest.MapFile{Data: []byte(content), ModTime: lastWritten}
	}
	r.files.files["someone-elses.json"] = &fstest.MapFile{ModTime: lastWritten.AddDate(-1, 0, 0)}
	all := len(r.files.names())

	r.restart()
	onlyPendingReceipt(t, r.Handler)
	if got := r.files.names(); len(got) != all {
		t.Errorf("files = %v, want them left for the version that wrote them", got)
	}

	for name := range unreadable {
		r.files.files[name].ModTime = lastWritten.Add(-pendingReceiptTTL - time.Minute)
	}
	r.restart()
	id := onlyPendingReceipt(t, r.Handler)
	want := []string{"receipt-" + id + ".json", "receipt-" + id + ".photo", "someone-elses.json"}
	if got := r.files.names(); !slices.Equal(got, want) {
		t.Errorf("files = %v after a day, want %v", got, want)
	}
}

func TestStateFiles_ThatCannotBeWrittenLeaveTheBotWorking(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "file-id"}
	r := startRestartable(t, repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	r.files.writeErr = errors.New("no space left on device")

	r.press("single", r.sendsPhoto())

	if len(repo.createdExpenses) != 1 || repo.createdExpenses[0].ReceiptURL != "file-id" {
		t.Errorf("filed %+v, want the receipt with its photo from memory", repo.createdExpenses)
	}
}

func TestStateFiles_SayWhenThePhotoIsGone(t *testing.T) {
	repo := &spyAccountingRepo{}
	r := startRestartable(t, repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id := r.sendsPhoto()
	delete(r.files.files, "receipt-"+id+".photo")

	r.press("single", id)

	if len(repo.createdExpenses) != 1 || !strings.Contains(r.api.lastEdit(), "收據圖片讀不到了") {
		t.Errorf("filed %d and the card is %q, want it filed and the photo missed", len(repo.createdExpenses), r.api.lastEdit())
	}
}

func TestStateFiles_HoldThePhotoInsteadOfMemory(t *testing.T) {
	r := startRestartable(t, &spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id := r.sendsPhoto()

	r.receipts.Update(testTelegramUserID, id, func(p *PendingReceipt) {
		if p.Image != nil || p.PhotoBytes != len("jpeg") {
			t.Errorf("%d bytes in memory of a photo of %d, want it only in its file", len(p.Image), p.PhotoBytes)
		}
	})
}

// TestRecord_ReadsWhatVersion1Wrote pins the file format and the key a receipt
// is filed under. A receipt can wait over a deployment: were either to change
// without recordVersion, it would be lost, or filed a second time.
func TestRecord_ReadsWhatVersion1Wrote(t *testing.T) {
	const stored = `{"version":1,"user_id":12345,"work":"filing",
		"trip":{"id":3,"title":"Tokyo","currency":"JPY","start_date":"2026-12-20T00:00:00Z","end_date":"2026-12-27T00:00:00Z"},
		"can_move":true,"fits_trip":"","trip_currency":false,
		"analysis":{"summary":"松屋","items":[{"name":"牛丼","name_zh":"牛肉飯","price":480,"category":"food","participant_ids":null}],
			"currency":"JPY","total":480,"category":"food","payment_method":"","date":"2026-12-24T00:00:00Z"},
		"photo_bytes":4,"receipt_url":"77","tried":false,"day":"2026-12-24T00:00:00Z","day_chosen":true,
		"read_at":"2026-12-24T12:00:00Z","duplicate":"","card":{"chat_id":12345,"message_id":9}}`
	record, err := decodeRecord[pendingRecord]([]byte(stored))
	if err != nil {
		t.Fatal(err)
	}

	got := record.receipt("0123456789ab")

	day := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if got.Trip.ID != 3 || !got.Trip.Contains(day) || !got.CanMove || !got.DayChosen || !got.Tried || !got.Day.Equal(day) {
		t.Errorf("receipt = %+v", got)
	}
	if a := got.Analysis; a.Total != 480 || a.Items[0].NameZH != "牛肉飯" || a.Items[0].Category != domain.CategoryFood || !a.Date.Equal(day) {
		t.Errorf("analysis = %+v", a)
	}
	if messageID, chatID := got.Card.MessageSig(); messageID != "9" || chatID != 12345 {
		t.Errorf("card = message %s of chat %d", messageID, chatID)
	}
	if key, want := filingKey(got, got.Day, false), "receipt-0123456789ab-b5dd60c0c4e5a3c8"; key != want {
		t.Errorf("filingKey() = %q, want %q", key, want)
	}
}

func TestResume_SendsACardThatWasNeverShown(t *testing.T) {
	r := startRestartable(t, &spyAccountingRepo{}, nil)
	r.receipts.Add(testTelegramUserID, &PendingReceipt{Trip: testTrip, Analysis: newTestAnalysis()})

	r.restart()

	if len(r.api.sent) != 1 || r.api.editCalls != 0 {
		t.Errorf("sent %v after %d edits, want the card", r.api.sent, r.api.editCalls)
	}
}
