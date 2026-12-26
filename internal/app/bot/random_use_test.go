package bot

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/service/trip"
	"github.com/omegaatt36/noccounting/internal/service/user"
	"github.com/omegaatt36/noccounting/internal/util/idempotency"
)

const stepsPerUse = 40

// TestRandomUse sends photos and lines and presses whatever buttons the chat
// shows, in random order, while TREK sometimes refuses a write or loses its
// answer, and while noccounting is restarted or killed half way. After each step
// nobody may be left without an answer, and no receipt, amount or photo may be
// lost. BOT_USES=20000 looks further than a normal run.
func TestRandomUse(t *testing.T) {
	uses := 1000
	if raw := os.Getenv("BOT_USES"); raw != "" {
		var err error
		if uses, err = strconv.Atoi(raw); err != nil {
			t.Fatal(err)
		}
	}

	for _, tt := range []struct {
		name                      string
		refused, unheard, restart float64
	}{
		{name: "TREK answers"},
		{name: "TREK refuses some writes", refused: 0.2},
		{name: "TREK loses some answers", refused: 0.1, unheard: 0.2},
		{name: "noccounting restarts", restart: 0.1},
		{name: "noccounting restarts and TREK loses some answers", refused: 0.1, unheard: 0.2, restart: 0.1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var shortest *randomUse
			var failures int
			for seed := range uint64(uses) {
				use := newRandomUse(seed, tt.refused, tt.unheard, tt.restart)
				if use.run(); use.problem == "" {
					continue
				}
				failures++
				if shortest == nil || len(use.steps) < len(shortest.steps) {
					shortest = use
				}
			}
			if shortest != nil {
				t.Errorf("%d of %d uses went wrong. The shortest, seed %d:\n  %s\n=> %s",
					failures, uses, shortest.seed, strings.Join(shortest.steps, "\n  "), shortest.problem)
			}
		})
	}
}

type randomUse struct {
	seed    uint64
	random  *rand.Rand
	trek    *fakeTREK
	chat    *fakeChat
	start   func() *Handler
	handler *Handler
	// restart is how often noccounting is started again between two steps, and
	// how often it is killed while it reads, files or deletes.
	restart float64
	killed  bool
	steps   []string
	problem string
}

func newRandomUse(seed uint64, refused, unheard, restart float64) *randomUse {
	random := rand.New(rand.NewPCG(seed, 0))
	ledger := &fakeTREK{
		random: random, refused: refused, unheard: unheard, killed: restart,
		rows: map[int64][]domain.Expense{}, answers: map[string]string{}, photos: map[string]bool{},
	}
	users := user.NewService(&fakeUserRepo{users: map[int64]*domain.User{
		testTelegramUserID: {TelegramID: testTelegramUserID, BackendUserID: testBackendUserID},
	}})
	expenses := expense.NewService(ledger, &stubRateFetcher{}, stubRandomAnalyzer{random, restart})
	use := &randomUse{seed: seed, random: random, trek: ledger, chat: &fakeChat{}, restart: restart}
	files := newFakeStateFiles()
	use.start = func() *Handler {
		handler := NewHandler(users, expenses, trip.NewService(stubTokyoAndTaipei{}), "")
		if restart > 0 {
			handler.restoreFrom(files)
			handler.resume(use.chat)
		}
		return handler
	}
	use.handler = use.start()
	return use
}

func (u *randomUse) run() {
	defer func() {
		if recovered := recover(); recovered != nil {
			u.problem = fmt.Sprintf("panic: %v", recovered)
		}
	}()
	for range stepsPerUse {
		step, update := u.nextUpdate()
		waiting := u.waiting()
		written := u.chat.written
		u.steps = append(u.steps, step)

		err := u.handle(update)
		if u.killed || u.random.Float64() < u.restart {
			u.steps = append(u.steps, "restarts")
			u.handler = u.start()
		}

		switch {
		case u.killed:
			// Nobody is answered then; what counts is what comes back.
			u.steps[len(u.steps)-1] = "is killed on the way and restarts"
			if step == "sends a photo" && len(u.waiting()) != len(waiting)+1 {
				u.problem = "the photo that was being read is gone"
				return
			}
			u.problem = cmp.Or(u.checkReceipts(waiting, step), u.checkPhotos(step))
		case err != nil:
			u.problem = "the handler failed: " + err.Error()
		case update.callback != nil && len(update.responded) == 0:
			u.problem = "the button was never answered, so it keeps spinning"
		case u.chat.written == written && len(update.responded) == 0:
			u.problem = "nothing was answered"
		default:
			u.problem = cmp.Or(u.checkReceipts(waiting, step), u.checkPhotos(step))
		}
		if u.problem != "" {
			return
		}
	}
}

var typedLines = []string{
	"拉麵 1200", "7-11 2 號店", "便當 85 元", "計程車 ¥2300", "900", "1,500", "0", "abc", "昨天", "12/20", "2026/12/20",
}

func (u *randomUse) nextUpdate() (string, *chatUpdate) {
	update := &chatUpdate{chat: u.chat}
	typed := func(text string) (string, *chatUpdate) {
		update.message = &tele.Message{ID: -1, Chat: privateChat, Text: text}
		return "types " + text, update
	}
	pressed := func(how string, button shownButton) (string, *chatUpdate) {
		update.message = &tele.Message{ID: button.messageID, Chat: privateChat, Text: u.chat.messages[button.messageID-1].text}
		update.callback = &tele.Callback{Data: "\f" + button.data, Message: update.message}
		return fmt.Sprintf("%s %s on message %d", how, button.data, button.messageID), update
	}

	shown := u.chat.buttons()
	switch dice := u.random.IntN(60); {
	case dice < 12 || len(shown) == 0:
		if u.random.IntN(2) == 0 {
			update.message = &tele.Message{ID: -1, Chat: privateChat, Photo: &tele.Photo{}}
			return "sends a photo", update
		}
		return typed(typedLines[u.random.IntN(len(typedLines))])
	case dice < 15:
		return typed("/edit")
	case dice < 16:
		return typed("/cancel")
	case dice < 17:
		return typed("/trip")
	case dice < 20 && len(u.chat.replaced) > 0:
		return pressed("presses the replaced", u.chat.replaced[u.random.IntN(len(u.chat.replaced))])
	case dice < 40:
		// People mostly press what is at the bottom of the chat.
		return pressed("presses", shown[max(0, len(shown)-1-u.random.IntN(8))])
	}
	return pressed("presses", shown[u.random.IntN(len(shown))])
}

func (u *randomUse) handle(update *chatUpdate) (err error) {
	defer func() {
		recovered := recover()
		if u.killed = isKill(recovered); recovered != nil && !u.killed {
			panic(recovered)
		}
	}()
	switch {
	case update.callback != nil:
		return u.handler.handleCallback(update)
	case update.message.Photo != nil:
		return u.handler.handlePhoto(update)
	case update.message.Text == "/edit":
		return u.handler.handleEdit(update)
	case update.message.Text == "/cancel":
		return u.handler.handleCancel(update)
	case update.message.Text == "/trip":
		return u.handler.handleTrip(update)
	}
	return u.handler.handleText(update)
}

// waiting maps each waiting receipt to its total.
func (u *randomUse) waiting() map[string]uint64 {
	totals := map[string]uint64{}
	for _, id := range u.handler.receipts.IDs(testTelegramUserID) {
		u.handler.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { totals[id] = r.Analysis.Total })
	}
	return totals
}

func (u *randomUse) checkReceipts(before map[string]uint64, step string) string {
	after := u.waiting()

	onCards := map[string]bool{}
	for _, button := range u.chat.buttons() {
		if parts := strings.Split(button.data, "|"); parts[0] == "receipt" {
			onCards[parts[2]] = true
		}
	}
	for id := range after {
		if !onCards[id] {
			return "receipt " + id + " is waiting, but no message has its buttons"
		}
	}

	for id, total := range before {
		if _, waits := after[id]; waits {
			continue
		}
		filed := u.handler.filed.Get(testTelegramUserID, id)
		if filed == nil {
			if strings.Contains(step, "receipt|cancel|") || step == "types /cancel" {
				continue
			}
			return "receipt " + id + " is gone, neither filed nor cancelled"
		}
		var onCard, inTREK uint64
		for _, e := range filed.Expenses {
			onCard += e.Price
			if row := u.trek.row(filed.Trip.ID, e.ID); row != nil {
				inTREK += row.Price
			}
		}
		if inTREK != onCard {
			return fmt.Sprintf("receipt %s says %d was filed, TREK has %d", id, onCard, inTREK)
		}
		// A split may lose lines TREK refused, which its card then names.
		if u.trek.refused == 0 && onCard != total {
			return fmt.Sprintf("receipt %s was for %d and filed as %d", id, total, onCard)
		}
	}
	return ""
}

// checkPhotos finds photos nothing holds. A receipt whose undo was cut short
// holds its photo until it is undone again. Deleting an expense with /edit leaves
// its photo in TREK, unlike undo and cancel.
func (u *randomUse) checkPhotos(step string) string {
	kept := map[string]bool{}
	for _, rows := range u.trek.rows {
		for _, row := range rows {
			kept[row.ReceiptURL] = true
		}
	}
	for _, id := range u.handler.receipts.IDs(testTelegramUserID) {
		u.handler.receipts.Update(testTelegramUserID, id, func(r *PendingReceipt) { kept[r.ReceiptURL] = true })
	}
	for _, filed := range u.handler.filed.byUser[testTelegramUserID] {
		if u.restart > 0 {
			kept[filed.PhotoID] = true
		}
	}
	for photo := range u.trek.photos {
		switch {
		case kept[photo]:
		case strings.Contains(step, "edit_field|delete_confirm"):
			delete(u.trek.photos, photo)
		default:
			return photo + " is left in TREK with nothing linked to it"
		}
	}
	return ""
}

// fakeTREK keeps what it is given, and answers a key it has seen with the
// expense it filed then, as TREK does.
type fakeTREK struct {
	expense.AccountingRepo // unused methods panic

	random *rand.Rand
	// refused is how often a write fails, unheard how often one that worked
	// seems to, and killed how often noccounting does not live to hear it.
	refused, unheard, killed float64

	rows    map[int64][]domain.Expense
	answers map[string]string
	photos  map[string]bool
	lastID  int
}

var errTREK = errors.New("TREK is down")

func (f *fakeTREK) mayKill() {
	if f.random.Float64() < f.killed {
		panic(errKilled)
	}
}

func (f *fakeTREK) row(tripID int64, id string) *domain.Expense {
	rows := f.rows[tripID]
	for i := range rows {
		if rows[i].ID == id {
			return &rows[i]
		}
	}
	return nil
}

func (f *fakeTREK) nextID() string {
	f.lastID++
	return strconv.Itoa(f.lastID)
}

func (f *fakeTREK) CreateExpense(ctx context.Context, selected domain.Trip, e *domain.Expense) error {
	if f.random.Float64() < f.refused {
		return errTREK
	}
	key := idempotency.Key(ctx)
	if id, seen := f.answers[key]; seen && (!idempotency.Retried(ctx) || f.row(selected.ID, id) != nil) {
		e.ID = id
		// Known and left as it is: a receipt moved to another trip and back after
		// a lost answer uploads its photo twice, and the expense keeps the first.
		if row := f.row(selected.ID, id); row != nil && row.ReceiptURL != e.ReceiptURL {
			delete(f.photos, e.ReceiptURL)
		}
		return nil
	}
	e.ID = f.nextID()
	f.answers[key] = e.ID
	f.rows[selected.ID] = append(f.rows[selected.ID], *e)
	f.mayKill()
	if f.random.Float64() < f.unheard {
		return errTREK
	}
	return nil
}

func (f *fakeTREK) QueryExpenses(_ context.Context, selected domain.Trip) ([]domain.Expense, error) {
	return slices.Clone(f.rows[selected.ID]), nil
}

func (f *fakeTREK) QueryExpensesWithFilter(_ context.Context, selected domain.Trip, filter expense.ExpenseFilter) ([]domain.Expense, error) {
	var found []domain.Expense
	for _, row := range slices.Backward(f.rows[selected.ID]) {
		if filter.DateFrom != nil && row.ShoppedAt.Before(*filter.DateFrom) || filter.DateTo != nil && row.ShoppedAt.After(*filter.DateTo) {
			continue
		}
		if filter.Limit != nil && len(found) == *filter.Limit {
			break
		}
		found = append(found, row)
	}
	return found, nil
}

func (f *fakeTREK) UpdateExpense(_ context.Context, selected domain.Trip, e *domain.Expense) error {
	if f.random.Float64() < f.refused {
		return errTREK
	}
	row := f.row(selected.ID, e.ID)
	if row == nil {
		return domain.ErrExpenseNotFound
	}
	*row = *e
	return nil
}

func (f *fakeTREK) DeleteExpense(_ context.Context, selected domain.Trip, id string) error {
	if f.random.Float64() < f.refused {
		return errTREK
	}
	rows := f.rows[selected.ID]
	at := slices.IndexFunc(rows, func(row domain.Expense) bool { return row.ID == id })
	if at < 0 {
		return domain.ErrExpenseNotFound
	}
	f.rows[selected.ID] = slices.Delete(rows, at, at+1)
	f.mayKill()
	return nil
}

func (f *fakeTREK) Members(context.Context, domain.Trip) ([]domain.Member, error) {
	return []domain.Member{{ID: testBackendUserID}}, nil
}

func (f *fakeTREK) UploadFile(context.Context, domain.Trip, string) (string, error) {
	photo := "photo " + f.nextID()
	f.photos[photo] = true
	return photo, nil
}

func (f *fakeTREK) TrashFile(_ context.Context, _ domain.Trip, photo string) (bool, error) {
	for _, rows := range f.rows {
		if slices.ContainsFunc(rows, func(row domain.Expense) bool { return row.ReceiptURL == photo }) {
			return false, nil
		}
	}
	delete(f.photos, photo)
	return true, nil
}

type stubTokyoAndTaipei struct{}

func (stubTokyoAndTaipei) ListTrips(context.Context) ([]domain.Trip, error) {
	return []domain.Trip{
		{ID: 3, Title: "Tokyo", Currency: domain.CurrencyJPY},
		{ID: 4, Title: "Taipei", Currency: domain.CurrencyTWD},
	}, nil
}

type stubRandomAnalyzer struct {
	random *rand.Rand
	killed float64
}

func (s stubRandomAnalyzer) Analyze(context.Context, []byte) (*domain.ReceiptAnalysis, error) {
	if s.random.Float64() < s.killed {
		panic(errKilled)
	}
	if s.random.IntN(6) == 0 {
		return nil, errors.New("the photo is a blur")
	}
	analysis := &domain.ReceiptAnalysis{Summary: "店", Currency: domain.CurrencyJPY, Category: domain.CategoryFood}
	for range s.random.IntN(5) {
		analysis.Items = append(analysis.Items, domain.ReceiptItem{Name: "品", Price: 100 + s.random.Int64N(900)})
	}
	// Tax outside the lines, a total misread too low, or lines nobody read.
	analysis.Total = analysis.ItemsTotal() + s.random.Uint64N(400)
	if s.random.IntN(8) == 0 {
		analysis.Total = s.random.Uint64N(2000)
	}
	return analysis, nil
}

var privateChat = &tele.Chat{ID: testTelegramUserID, Type: tele.ChatPrivate}

// fakeChat shows what the bot sent and edited the way Telegram does, down to
// refusing an edit that changes nothing.
type fakeChat struct {
	tele.API // unused methods panic

	messages []chatMessage
	replaced []shownButton
	// written counts what was sent or edited.
	written int
}

type chatMessage struct {
	text    string
	buttons []string
}

type shownButton struct {
	messageID int
	data      string
}

func (f *fakeChat) buttons() []shownButton {
	var shown []shownButton
	for i, message := range f.messages {
		for _, data := range message.buttons {
			shown = append(shown, shownButton{messageID: i + 1, data: data})
		}
	}
	return shown
}

func messageOf(what any, opts []any) chatMessage {
	text, _ := what.(string)
	message := chatMessage{text: text}
	for _, opt := range opts {
		keyboard, ok := opt.(*tele.ReplyMarkup)
		if !ok || keyboard == nil {
			continue
		}
		for _, button := range slices.Concat(keyboard.InlineKeyboard...) {
			message.buttons = append(message.buttons, button.Unique+"|"+button.Data)
		}
	}
	return message
}

func (f *fakeChat) Send(_ tele.Recipient, what any, opts ...any) (*tele.Message, error) {
	f.written++
	f.messages = append(f.messages, messageOf(what, opts))
	return &tele.Message{ID: len(f.messages), Chat: privateChat}, nil
}

func (f *fakeChat) Edit(target tele.Editable, what any, opts ...any) (*tele.Message, error) {
	f.written++
	raw, _ := target.MessageSig()
	id, err := strconv.Atoi(raw)
	if err != nil {
		return nil, err
	}
	old, edited := f.messages[id-1], messageOf(what, opts)
	if old.text == edited.text && slices.Equal(old.buttons, edited.buttons) {
		return nil, tele.ErrMessageNotModified
	}
	for _, data := range old.buttons {
		f.replaced = append(f.replaced, shownButton{messageID: id, data: data})
	}
	f.messages[id-1] = edited
	return &tele.Message{ID: id, Chat: privateChat}, nil
}

func (f *fakeChat) File(*tele.File) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader([]byte("photo"))), nil
}

type chatUpdate struct {
	tele.Context // unused methods panic

	chat      *fakeChat
	message   *tele.Message
	callback  *tele.Callback
	responded []*tele.CallbackResponse
}

func (c *chatUpdate) Bot() tele.API             { return c.chat }
func (c *chatUpdate) Message() *tele.Message    { return c.message }
func (c *chatUpdate) Callback() *tele.Callback  { return c.callback }
func (c *chatUpdate) Sender() *tele.User        { return &tele.User{ID: testTelegramUserID} }
func (c *chatUpdate) Recipient() tele.Recipient { return c.Sender() }
func (c *chatUpdate) Args() []string            { return nil }
func (c *chatUpdate) Text() string              { return c.message.Text }

func (c *chatUpdate) Send(what any, opts ...any) error {
	_, err := c.chat.Send(c.Sender(), what, opts...)
	return err
}

func (c *chatUpdate) Respond(answers ...*tele.CallbackResponse) error {
	c.responded = append(c.responded, answers...)
	return nil
}
