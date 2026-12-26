package bot

import (
	"log/slog"

	tele "gopkg.in/telebot.v4"
)

// restoreFrom takes over the receipts the last process left in files, and keeps
// this one's there.
func (h *Handler) restoreFrom(files StateFiles) {
	filed := h.filed.restore(files)
	h.receipts.restore(files, func(id string) bool { return filed[id] })
}

// resume redraws the cards a restart left behind. The buttons of every other
// waiting receipt still name it, so those need nothing. A photo is not read
// again by itself: one that took the process down would do so on every start.
func (h *Handler) resume(api tele.API) {
	for _, left := range h.receipts.cutShort() {
		h.resumeReceipt(api, left.userID, left.id)
	}
}

func (h *Handler) resumeReceipt(api tele.API, userID int64, id string) {
	h.checkTrips(userID, id)
	h.recheckDuplicate(userID, id)

	var left PendingReceipt
	msg, keyboard, ok := h.renderPending(userID, id, func(r *PendingReceipt) { left = *r })
	if !ok {
		return
	}
	if left.CutShort == workFiling {
		msg += "\n\n⚠️ 記到一半時 bot 重新啟動了，不確定有沒有記進去。再按一次剛才的按鈕就好，記過的不會重複"
	}
	card, err := putCard(api, tele.ChatID(userID), left.Card, msg, keyboard)
	if err != nil {
		slog.Error("Failed to redraw a receipt card after a restart", "receipt_id", id, "error", err)
		return
	}
	h.receipts.Update(userID, id, func(r *PendingReceipt) { r.Card, r.CutShort = card, workNone })
}
