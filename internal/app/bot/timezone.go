package bot

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"
)

func (h *Handler) setTimezone(userID int64, loc *time.Location) {
	h.userService.SetTimezone(userID, loc)
}

func (h *Handler) handleTimezone(c tele.Context) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// With no trip the zone is the default one, which is still worth showing.
	current, _ := h.tripService.Current(ctx, c.Sender().ID)
	loc := h.userService.Timezone(c.Sender().ID, current)
	name := loc.String()
	offset := tzOffsetString(loc)
	source := "依旅程"
	if _, picked := h.userService.PickedTimezone(c.Sender().ID); picked {
		source = "你設定的，重啟後會改回依旅程"
	}

	payload := strings.TrimSpace(c.Message().Payload)
	if payload != "" {
		newLoc, err := parseTimezone(payload)
		if err != nil {
			return c.Send("❌ 無法辨識的時區名稱。支援例如：Asia/Taipei, Asia/Tokyo 或直接使用 /tz 點擊按鈕選擇")
		}
		h.setTimezone(c.Sender().ID, newLoc)
		return c.Send(fmt.Sprintf("✅ 已將時區設定為：%s (%s)", newLoc.String(), tzOffsetString(newLoc)))
	}

	keyboard := &tele.ReplyMarkup{}
	keyboard.Inline(
		keyboard.Row(
			keyboard.Data("🇹🇼 台灣 (UTC+8)", "tz", "Asia/Taipei"),
			keyboard.Data("🇯🇵 日本 (UTC+9)", "tz", "Asia/Tokyo"),
		),
		keyboard.Row(keyboard.Data("🧳 跟著旅程", "tz", tzFollowTrip)),
	)

	return c.Send(fmt.Sprintf("🕒 目前統計時區：%s (%s)，%s\n\n請選擇統計時區：", name, offset, source), keyboard)
}

func (h *Handler) handleTimezoneCallback(c tele.Context, data string) error {
	parts := strings.Split(data, "|")
	if len(parts) < 2 {
		return c.Respond(&tele.CallbackResponse{Text: "無效的選擇"})
	}
	tzName := parts[1]
	if tzName == tzFollowTrip {
		h.userService.ClearTimezone(c.Sender().ID)
		_ = c.Respond(&tele.CallbackResponse{Text: "已改為跟著旅程"})
		return c.Send("✅ 時區改為跟著旅程：日圓的旅程用日本時間，其他用台灣時間")
	}
	newLoc, err := parseTimezone(tzName)
	if err != nil {
		return c.Respond(&tele.CallbackResponse{Text: "無法辨識的時區"})
	}
	h.setTimezone(c.Sender().ID, newLoc)
	if err := c.Respond(&tele.CallbackResponse{Text: "已更新時區為 " + newLoc.String()}); err != nil {
		slog.Warn("Failed to respond callback", "error", err)
	}
	return c.Send(fmt.Sprintf("✅ 已將時區更新為：%s (%s)", newLoc.String(), tzOffsetString(newLoc)))
}

// tzFollowTrip is the /tz choice that drops a pick so the trip decides.
const tzFollowTrip = "trip"

func parseTimezone(input string) (*time.Location, error) {
	cleaned := strings.TrimSpace(input)
	switch strings.ToLower(cleaned) {
	case "taipei", "taiwan", "asia/taipei", "utc+8", "+8", "gmt+8":
		return time.LoadLocation("Asia/Taipei")
	case "tokyo", "japan", "asia/tokyo", "utc+9", "+9", "gmt+9":
		return time.LoadLocation("Asia/Tokyo")
	default:
		return time.LoadLocation(cleaned)
	}
}

func tzOffsetString(loc *time.Location) string {
	_, offset := time.Now().In(loc).Zone()
	hours := offset / 3600
	mins := (offset % 3600) / 60
	if mins != 0 {
		return fmt.Sprintf("UTC%+d:%02d", hours, mins)
	}
	return fmt.Sprintf("UTC%+d", hours)
}
