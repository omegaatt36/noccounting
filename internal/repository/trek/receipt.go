package trek

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/omegaatt36/noccounting/domain"
)

// ErrNoReceipt: the expense has no receipt file to show.
var ErrNoReceipt = errors.New("the expense has no receipt")

// budgetItem finds one expense in the trip's listing.
func (r *tripRepo) budgetItem(ctx context.Context, id string) (budgetItem, error) {
	itemID, err := budgetItemID(id)
	if err != nil {
		return budgetItem{}, err
	}
	items, err := r.budgetItems(ctx)
	if err != nil {
		return budgetItem{}, fmt.Errorf("reading the TREK budget of trip %d: %w", r.tripID, err)
	}
	for _, item := range items {
		if item.ID == itemID {
			return item, nil
		}
	}
	return budgetItem{}, domain.ErrExpenseNotFound
}

// ReceiptImage downloads the expense's first receipt with the bot's own session,
// so the Mini App can show it without a TREK login of its own. Only a download
// path inside this trip's files is followed, whatever the listing says.
func (r *tripRepo) ReceiptImage(ctx context.Context, id string) ([]byte, error) {
	item, err := r.budgetItem(ctx, id)
	if err != nil {
		return nil, err
	}
	path := strings.TrimSpace(item.receiptURL())
	if path == "" {
		return nil, ErrNoReceipt
	}
	prefix := tripPath(r.tripID, filesPathSuffix) + "/"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, "/download") || strings.Contains(path, "..") || strings.Contains(path, "?") {
		return nil, fmt.Errorf("the receipt of TREK budget item %d points outside trip %d's files: %q", item.ID, r.tripID, path)
	}

	var image []byte
	err = r.client.call(ctx, http.MethodGet, path, func(token string) ([]byte, int, error) {
		body, status, err := r.client.raw(ctx, http.MethodGet, path, nil, token, "")
		image = body
		return body, status, err
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("downloading the receipt of TREK budget item %d: %w", item.ID, err)
	}
	return image, nil
}

// AttachReceipt links an uploaded file to an existing expense. TREK takes the
// whole list of an expense's receipts on update, so the ones it already has are
// sent along and stay linked.
func (r *tripRepo) AttachReceipt(ctx context.Context, id, fileID string) error {
	newID, err := strconv.ParseInt(strings.TrimSpace(fileID), 10, 64)
	if err != nil || newID <= 0 {
		return fmt.Errorf("%q is not a TREK file id", fileID)
	}
	item, err := r.budgetItem(ctx, id)
	if err != nil {
		return err
	}

	ids := make([]int64, 0, len(item.Receipts)+1)
	for _, receipt := range item.Receipts {
		ids = append(ids, receipt.ID)
	}
	if !slices.Contains(ids, newID) {
		ids = append(ids, newID)
	}
	body := struct {
		ReceiptFileIDs []int64 `json:"receipt_file_ids"`
	}{ids}
	if err := r.client.do(ctx, http.MethodPut, r.budgetItemPath(item.ID), body, nil); err != nil {
		return fmt.Errorf("attaching file %d to the TREK budget item %d: %w", newID, item.ID, err)
	}
	r.budgetCache.invalidate()
	return nil
}

// TrashFile moves a file to the trip's trash in TREK, from which it can be put
// back there, and says whether it did. A file that an expense still links stays:
// the lines of a split receipt share one photo, and someone may have linked it
// to another expense since.
func (r *tripRepo) TrashFile(ctx context.Context, fileID string) (bool, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(fileID), 10, 64)
	if err != nil || id <= 0 {
		return false, fmt.Errorf("%q is not a TREK file id", fileID)
	}
	items, err := r.budgetItems(ctx)
	if err != nil {
		return false, fmt.Errorf("reading the TREK budget of trip %d to see what links file %d: %w", r.tripID, id, err)
	}
	for _, item := range items {
		if slices.ContainsFunc(item.Receipts, func(receipt budgetItemReceipt) bool { return receipt.ID == id }) {
			return false, nil
		}
	}
	path := tripPath(r.tripID, filesPathSuffix+"/"+strconv.FormatInt(id, 10))
	if err := r.client.do(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return false, fmt.Errorf("moving file %d of TREK trip %d to the trash: %w", id, r.tripID, err)
	}
	return true, nil
}
