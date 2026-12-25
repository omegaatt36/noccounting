package bot

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
)

// buttonData lists every button's callback data as handleCallback receives it, minus telebot's \f prefix.
func buttonData(markup *tele.ReplyMarkup) []string {
	if markup == nil {
		return nil
	}
	var data []string
	for _, row := range markup.InlineKeyboard {
		for _, btn := range row {
			data = append(data, btn.Unique+"|"+btn.Data)
		}
	}
	return data
}

func lastMarkup(api *spyBotAPI) *tele.ReplyMarkup {
	if len(api.markups) == 0 {
		return nil
	}
	return api.markups[len(api.markups)-1]
}

// fileOne reads a photo and files it, returning the receipt's id and the bot the cards went through.
func fileOne(t *testing.T, h *Handler, action string) (string, *spyBotAPI) {
	t.Helper()
	api := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("jpeg")))}
	if err := h.handlePhoto(newPhotoContext(api)); err != nil {
		t.Fatalf("handlePhoto: %v", err)
	}
	id := onlyPendingReceipt(t, h)
	if err := h.handleReceiptCallback(newCallbackContext(api, receiptData(action, id)), receiptData(action, id)); err != nil {
		t.Fatalf("handleReceiptCallback(%s): %v", action, err)
	}
	return id, api
}

func filedCallback(t *testing.T, h *Handler, api *spyBotAPI, action, id string) *spyContext {
	t.Helper()
	data := "filed|" + action + "|" + id
	ctx := newCallbackContext(api, data)
	if err := h.handleFiledCallback(ctx, data); err != nil {
		t.Fatalf("handleFiledCallback(%s): %v", action, err)
	}
	return ctx
}

func TestHandlePhoto_TurnsTheStatusLineIntoTheCard(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	api := &spyBotAPI{fileReader: io.NopCloser(bytes.NewReader([]byte("jpeg")))}
	ctx := newPhotoContext(api)

	if err := h.handlePhoto(ctx); err != nil {
		t.Fatalf("handlePhoto: %v", err)
	}

	if len(api.sent) != 1 || len(ctx.sentMsgs) != 0 {
		t.Fatalf("posted %v and %v, want only the status line", api.sent, ctx.sentMsgs)
	}
	if !strings.HasPrefix(api.lastEdit(), "📸 松屋 午餐") {
		t.Errorf("status line became %q, want the receipt card", api.lastEdit())
	}
}

func TestFileReceipt_SingleCardOffersEditAndUndo(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})

	id, api := fileOne(t, h, "single")

	if !strings.HasPrefix(api.lastEdit(), "✅ 已新增消費記錄") {
		t.Fatalf("card became %q, want the filed expense", api.lastEdit())
	}
	want := []string{"edit_select|exp-1", "filed|undo|" + id}
	if got := buttonData(lastMarkup(api)); !slices.Equal(got, want) {
		t.Errorf("buttons = %v, want %v", got, want)
	}
}

func TestFileReceipt_SplitCardEditsOneLineAtATime(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "split")

	ctx := filedCallback(t, h, api, "edit", id)

	if len(ctx.sentMsgs) != 1 {
		t.Fatalf("sent %v, want the list of lines", ctx.sentMsgs)
	}
	markup, _ := ctx.sentOpts[0][0].(*tele.ReplyMarkup)
	want := []string{"edit_select|exp-1", "edit_select|exp-2", "edit_select|exp-3"}
	if got := buttonData(markup); !slices.Equal(got, want) {
		t.Errorf("buttons = %v, want %v", got, want)
	}
}

func TestUndoFiled_AsksThenDeletesEveryLineOnce(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "split")

	filedCallback(t, h, api, "undo", id)
	if len(repo.deletedExpenseIDs) != 0 {
		t.Fatalf("undo deleted %v before it was confirmed", repo.deletedExpenseIDs)
	}
	if got := buttonData(lastMarkup(api)); !slices.Equal(got, []string{"filed|undo_confirm|" + id, "filed|keep|" + id}) {
		t.Fatalf("buttons = %v, want confirm and keep", got)
	}

	filedCallback(t, h, api, "undo_confirm", id)
	filedCallback(t, h, api, "undo_confirm", id)

	if want := []string{"exp-1", "exp-2", "exp-3"}; !slices.Equal(repo.deletedExpenseIDs, want) {
		t.Errorf("deleted %v, want %v once each", repo.deletedExpenseIDs, want)
	}
	if !strings.Contains(strings.Join(stringsOf(api.edited), "\n"), "↩️ 已撤銷，刪除了 3 筆") {
		t.Errorf("card never said the receipt was undone: %v", api.edited)
	}
}

func TestUndoFiled_KeepPutsTheButtonsBack(t *testing.T) {
	h := newTestHandler(&spyAccountingRepo{}, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "single")

	filedCallback(t, h, api, "undo", id)
	filedCallback(t, h, api, "keep", id)

	if got := buttonData(lastMarkup(api)); !slices.Equal(got, []string{"edit_select|exp-1", "filed|undo|" + id}) {
		t.Errorf("buttons = %v, want edit and undo back", got)
	}
}

func TestUndoFiled_ALineTREKKeepsCanBeUndoneAgain(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "single")

	repo.deleteErr = errors.New("trek down")
	filedCallback(t, h, api, "undo_confirm", id)
	if !strings.Contains(api.lastEdit(), "有 1 筆沒刪掉") {
		t.Fatalf("card = %q, want it to say the line is still there", api.lastEdit())
	}

	repo.deleteErr = nil
	filedCallback(t, h, api, "undo_confirm", id)
	if !slices.Equal(repo.deletedExpenseIDs, []string{"exp-1"}) {
		t.Errorf("deleted %v, want exp-1 on the second try", repo.deletedExpenseIDs)
	}
}

func TestFiledReceipts_ForgetReceiptsPastTheUndoWindow(t *testing.T) {
	store := NewFiledReceipts()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	store.Put(7, "a", &FiledReceipt{Expenses: []domain.Expense{{ID: "1"}}})

	now = now.Add(filedReceiptTTL + time.Second)

	if got := store.Take(7, "a"); got != nil {
		t.Errorf("Take after the window = %+v, want nil", got)
	}
}

func stringsOf(values []any) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func TestFiledReceipt_ASecondUndoTapSaysItIsUndone(t *testing.T) {
	repo := &spyAccountingRepo{}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "single")

	filedCallback(t, h, api, "undo_confirm", id)
	edits := len(api.edited)
	second := filedCallback(t, h, api, "undo_confirm", id)

	if len(second.responded) != 1 || second.responded[0].Text != "這張已經撤銷了" {
		t.Fatalf("second tap answered %+v, want it to say the receipt is undone", second.responded)
	}
	if len(api.edited) != edits {
		t.Errorf("the second tap edited the card %d more times, want the first tap's result kept", len(api.edited)-edits)
	}
}

func TestUndoFiled_TakesThePhotoWithTheLastLine(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "77"}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "split")

	repo.deleteErr = errors.New("trek down")
	filedCallback(t, h, api, "undo_confirm", id)
	if len(repo.trashedFiles) != 0 {
		t.Fatalf("trashed %v while expenses still use the photo", repo.trashedFiles)
	}

	repo.deleteErr = nil
	filedCallback(t, h, api, "undo_confirm", id)
	if !slices.Equal(repo.trashedFiles, []string{"77"}) {
		t.Errorf("trashed %v, want the receipt's photo once", repo.trashedFiles)
	}
	if !strings.HasSuffix(api.lastEdit(), "收據照片已移到 TREK 的垃圾桶") {
		t.Errorf("card = %q, want it to say where the photo went", api.lastEdit())
	}
}

func TestUndoFiled_APhotoThatStaysIsOnlyMentioned(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "77", trashErr: errors.New("no permission")}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "single")

	filedCallback(t, h, api, "undo_confirm", id)

	if len(repo.deletedExpenseIDs) != 1 || !strings.Contains(api.lastEdit(), "已撤銷，刪除了 1 筆") || !strings.Contains(api.lastEdit(), "還留在 TREK") {
		t.Errorf("deleted %v and card = %q, want the undo done and the photo mentioned", repo.deletedExpenseIDs, api.lastEdit())
	}
}

func TestUndo_TakesALineDeletedSinceAsUndone(t *testing.T) {
	repo := &spyAccountingRepo{uploadResult: "77"}
	h := newTestHandler(repo, &stubReceiptAnalyzer{result: newTestAnalysis()})
	id, api := fileOne(t, h, "single")
	repo.deleteErr = fmt.Errorf("deleting: %w", domain.ErrExpenseNotFound)

	filedCallback(t, h, api, "undo_confirm", id)

	if !strings.Contains(api.lastEdit(), "已撤銷") || h.filed.Get(testTelegramUserID, id) != nil {
		t.Errorf("card became %q, want it undone", api.lastEdit())
	}
	if !slices.Equal(repo.trashedFiles, []string{"77"}) {
		t.Errorf("trashed %v, want the photo", repo.trashedFiles)
	}
}
