package integration_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/omegaatt36/noccounting/domain"
)

func TestBrowserLogAndReviewAnExpense(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()

	app.click("#nav-stats")
	app.waitFor("the empty statistics", `document.getElementById("dashboard-content")?.innerText.includes("0 筆")`)
	app.waitFor("the empty-state call to action", app.visible(`#view-stats [data-action="show-form"]`))
	app.click(`#view-stats [data-action="show-form"]`)
	app.waitFor("the form", app.visible("#expense-form"))

	app.fillExpense("東京拉麵", "1200")
	assert.Equal(t, "1200", app.text(`document.getElementById("price").value`))
	app.click("#submit-btn")
	app.waitFor("the success toast", `document.querySelector("[data-slot=toast]")?.textContent.includes("東京拉麵")`)

	require.Equal(t, 1, app.expenseCount())
	filed := app.expenseAt(0)
	assert.Equal(t, "東京拉麵", filed.Name)
	assert.Equal(t, uint64(1200), filed.Price)
	assert.Equal(t, domain.CurrencyTWD, filed.Currency)
	assert.Equal(t, "8", filed.PaidByID)
	assert.Equal(t, "", app.text(`document.getElementById("name").value`), "the form is cleared for the next expense")

	app.click("#nav-stats")
	app.waitFor("the new expense in the statistics", `document.getElementById("dashboard-content")?.innerText.includes("1 筆")`)

	app.click(`button[data-list-category="food"]`)
	app.waitFor("the list", app.visible("#view-list"))
	app.waitFor("the expense in the list", `document.getElementById("list-content")?.innerText.includes("東京拉麵")`)
	assert.Equal(t, "food", app.text(`document.getElementById("list-category").value`), "the list is narrowed to the category")

	app.run(chromedp.SendKeys(chromedp.CSS("#list-q"), "沒有這個"))
	app.waitFor("the empty search", `document.getElementById("list-content")?.innerText.includes("沒有符合條件的消費")`)
	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		const q = document.getElementById("list-q");
		q.value = "";
		q.dispatchEvent(new Event("input", { bubbles: true }));
	})()`))
	app.waitFor("the list again", `document.getElementById("list-content")?.innerText.includes("東京拉麵")`)

	app.click("#nav-settle")
	app.waitFor("the settlement", `document.getElementById("settlement-content")?.innerText.includes("各人餘額")`)

	app.click("#nav-list")
	app.waitFor("the list", app.visible(`#list-content [data-edit]`))
	app.click(`#list-content [data-edit]`)
	app.waitFor("the editor", app.visible("#expense-form")+` && document.getElementById("form-title").textContent === "編輯消費"`)
	assert.Equal(t, "東京拉麵", app.text(`document.getElementById("name").value`))
	assert.Equal(t, "1200", app.text(`document.getElementById("price").value`))
	assert.Equal(t, "儲存變更", strings.TrimSpace(app.text(`document.getElementById("submit-label").textContent`)))
	assert.False(t, app.flag(app.visible("#receipt-row")), "scanning a receipt is for new expenses")

	app.run(chromedp.SetValue(chromedp.CSS("#name"), "東京沾麵"))
	app.click("#price")
	app.waitFor("the numpad", app.visible("#numpad-sheet"))
	app.click("#numpad-clear")
	for _, digit := range "1500" {
		app.click(fmt.Sprintf(`[data-numpad-key="%c"]`, digit))
	}
	app.click("#numpad-confirm")
	app.click("#submit-btn")
	app.waitFor("the update toast", toastSaying("已更新"))
	app.waitFor("the list", app.visible("#view-list"))

	require.Equal(t, 1, app.expenseCount(), "editing changes an expense and does not file another")
	edited := app.expenseAt(0)
	assert.Equal(t, "東京沾麵", edited.Name)
	assert.Equal(t, uint64(1500), edited.Price)
	assert.Equal(t, "8", edited.PaidByID, "what the form left alone is kept")
	app.waitFor("the edit in the list", `document.getElementById("list-content")?.innerText.includes("東京沾麵")`)
	assert.Equal(t, "新增消費", strings.TrimSpace(app.text(`document.getElementById("form-title").textContent`)), "the form is for new expenses again")
	assert.Equal(t, "", app.text(`document.getElementById("expense-id").value`))

	app.click(`#list-content [data-edit]`)
	app.waitFor("the editor", `document.getElementById("form-title").textContent === "編輯消費"`)
	app.click(`[data-action="cancel-edit"]`)
	app.waitFor("the list", app.visible("#view-list"))
	assert.Equal(t, "", app.text(`document.getElementById("name").value`), "the half-edited form is emptied")

	app.click(`#list-content [data-edit]`)
	app.waitFor("the editor", `document.getElementById("form-title").textContent === "編輯消費"`)
	app.click(`[data-action="delete-expense"]`)
	app.waitFor("the list to redraw empty", `document.getElementById("list-content")?.innerText.includes("沒有符合條件的消費")`)
	assert.Equal(t, 0, app.expenseCount())

	app.requireNoProblems()
}

func TestBrowserToastsKeepEditorActionsClickable(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()
	// Keep notifications on screen so this checks overlap, not timer speed.
	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		const schedule = window.setTimeout;
		window.setTimeout = (fn, delay, ...args) => schedule(fn, delay >= 3000 ? 60000 : delay, ...args);
	})()`))
	app.fillExpense("通知遮擋測試", "100")
	app.click("#submit-btn")
	app.waitFor("the saved toast", toastSaying("通知遮擋測試"))
	app.click("#nav-list")
	app.waitFor("the expense", app.visible(`#list-content [data-edit]`))
	app.click(`#list-content [data-edit]`)
	app.waitFor("the editor", app.visible("#edit-bar"))

	assertActionsReachable := func() {
		t.Helper()
		app.run(chromedp.Evaluate[chromedp.Void](`window.scrollTo(0, 0)`))
		// Check inside the upper half: font metrics change whether the toast
		// also covers the center of these buttons on a particular platform.
		for _, action := range []string{"cancel-edit", "delete-expense"} {
			require.True(t, app.flag(fmt.Sprintf(`(() => {
				const button = document.querySelector('[data-action="%s"]');
				const r = button.getBoundingClientRect();
				return button.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 4));
			})()`, action)), "%s must receive clicks while a toast is visible", action)
		}
	}
	assertActionsReachable()
	app.click("[data-slot=toast-close]")
	app.waitFor("the toast to close", `!document.querySelector("[data-slot=toast]")`)
	app.run(chromedp.Evaluate[chromedp.Void](`import("/static/toast.js").then(m => m.showToast("已刪除", "通知遮擋測試", "success"))`))
	app.waitFor("the client toast", toastSaying("已刪除"))
	assertActionsReachable()
	app.click(`[data-action="cancel-edit"]`)
	app.waitFor("the list", app.visible("#view-list"))
	app.requireNoProblems()
}

func TestBrowserEditFailureKeepsTheEditor(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.repo.expenses = []domain.Expense{{
		ID: "exp-0", Name: "電車", Price: 480, Currency: domain.CurrencyJPY, ExchangeRate: decimal.RequireFromString("0.22"),
		Category: domain.CategoryTransport, Method: domain.PaymentMethodIcCard, PaidByID: "9", ParticipantIDs: []string{"8"},
		ShoppedAt: time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC),
	}}
	app.open()
	app.waitReady()

	app.click("#nav-list")
	app.waitFor("the list", app.visible(`#list-content [data-edit]`))
	app.click(`#list-content [data-edit]`)
	app.waitFor("the editor", `document.getElementById("form-title").textContent === "編輯消費"`)

	assert.Equal(t, "JPY", app.text(`document.getElementById("currency-input").value`))
	assert.Equal(t, "0.22", app.text(`document.getElementById("exchange-rate-input").value`), "the stored rate is not replaced by today's")
	assert.Equal(t, "transport", app.text(`document.getElementById("category-input").value`))
	assert.Equal(t, "ic_card", app.text(`document.getElementById("method-input").value`))
	assert.Equal(t, "2026-10-03", app.text(`document.getElementById("date-input").value`))
	assert.Equal(t, "67890", app.text(`document.getElementById("paid-by-select").value`), "the payer, by the id the picker knows them by")
	assert.Equal(t, "8", app.text(`[...document.querySelectorAll('#participants input:checked')].map((box) => box.value).join(",")`))

	app.failPost.Store(true)
	app.click("#submit-btn")
	app.waitFor("the failure toast", toastSaying("儲存失敗"))
	assert.Equal(t, "編輯消費", app.text(`document.getElementById("form-title").textContent`), "the editor stays open to try again")
	assert.Equal(t, "電車", app.text(`document.getElementById("name").value`))

	app.failPost.Store(false)
	app.click("#submit-btn")
	app.waitFor("the list", app.visible("#view-list"))
	app.waitFor("the form to be for new expenses again", `document.getElementById("form-title").textContent === "新增消費"`)
	assert.Equal(t, uint64(480), app.expenseAt(0).Price)
	assert.Equal(t, "9", app.expenseAt(0).PaidByID)
}

func TestBrowserEditsALockedSplit(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	stored := domain.Expense{
		ID: "exp-0", Name: "藥妝", Price: 1200, Currency: domain.CurrencyJPY, ExchangeRate: decimal.RequireFromString("0.22"),
		Category: domain.CategoryShopping, Method: domain.PaymentMethodCash, PaidByID: "9", ParticipantIDs: []string{"8", "9"},
		SplitLocked: true, ShoppedAt: time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC),
	}
	app.repo.expenses = []domain.Expense{stored}
	app.open()
	app.waitReady()

	app.click("#nav-list")
	app.waitFor("the list", app.visible(`#list-content [data-edit]`))
	app.click(`#list-content [data-edit]`)
	app.waitFor("the note on what is locked", app.visible("#split-lock-note"))
	assert.Contains(t, app.text(`document.getElementById("details-summary").textContent`), "Alice、Bob 各自金額")
	app.click("#details-toggle")
	app.waitFor("the details", app.visible("#paid-by-select"))
	assert.True(t, app.flag(`["#price", "#currency-tabs", "#exchange-rate-input", "#paid-by-select", "#participants"].every((id) => document.querySelector(id).closest("[inert]"))`))
	assert.False(t, app.flag(`["#name", "#category-tabs", "#method-tabs", "#date-input"].some((id) => document.querySelector(id).closest("[inert]"))`))

	app.run(chromedp.SetValue(chromedp.CSS("#name"), "松本清"))
	app.click("#submit-btn")
	app.waitFor("the list", app.visible("#view-list"))

	want := stored
	want.Name = "松本清"
	assert.Equal(t, want, app.expenseAt(0), "everything but the name is as stored")
	assert.False(t, app.flag(`!!document.querySelector("#expense-form [inert], #expense-form #paid-by-select:disabled, #participants input:disabled")`), "a new expense has every field again")
	assert.False(t, app.flag(app.visible("#split-lock-note")))
	app.requireNoProblems()
}

func TestBrowserEditsAnExpenseSeveralPeoplePaid(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	stored := domain.Expense{
		ID: "exp-0", Name: "居酒屋", Price: 1200, Currency: domain.CurrencyJPY, ExchangeRate: decimal.RequireFromString("0.22"),
		Category: domain.CategoryFood, Method: domain.PaymentMethodCash, PaidByID: "9",
		Payments:       []domain.Payment{{UserID: "9", Amount: decimal.NewFromInt(800)}, {UserID: "8", Amount: decimal.NewFromInt(400)}},
		ParticipantIDs: []string{"8", "9"}, ShoppedAt: time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC),
	}
	app.repo.expenses = []domain.Expense{stored}
	app.open()
	app.waitReady()

	app.click("#nav-list")
	app.waitFor("the list", app.visible(`#list-content [data-edit]`))
	assert.Contains(t, app.text(`document.getElementById("list-content").innerText`), "Bob ¥800、Alice ¥400 · 現金")
	app.click(`#list-content [data-edit]`)
	app.waitFor("the note on what is locked", app.visible("#payers-lock-note"))
	assert.False(t, app.flag(app.visible("#split-lock-note")))
	assert.Contains(t, app.text(`document.getElementById("details-summary").textContent`), "多人 付")
	app.click("#details-toggle")
	app.waitFor("the details", app.visible("#paid-by-select"))
	assert.True(t, app.flag(`["#price", "#currency-tabs", "#paid-by-select"].every((id) => document.querySelector(id).closest("[inert]"))`))
	assert.False(t, app.flag(`["#name", "#category-tabs", "#method-tabs", "#date-input", "#exchange-rate-input", "#participants"].some((id) => document.querySelector(id).closest("[inert]"))`))

	app.run(chromedp.SetValue(chromedp.CSS("#name"), "二次會"))
	app.click("#submit-btn")
	app.waitFor("the list", app.visible("#view-list"))

	want := stored
	want.Name = "二次會"
	assert.Equal(t, want, app.expenseAt(0), "everything but the name is as stored")
	assert.False(t, app.flag(`!!document.querySelector("#expense-form [inert], #expense-form #paid-by-select:disabled, #paid-by-select option[data-role]")`), "a new expense has every field and only real payers again")
	assert.False(t, app.flag(app.visible("#payers-lock-note")))
	app.requireNoProblems()
}

func TestBrowserEditsAnExpenseNobodyShares(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	stored := domain.Expense{
		ID: "exp-0", Name: "機場接送", Price: 1200, Currency: domain.CurrencyTWD, Category: domain.CategoryTransport,
		Method: domain.PaymentMethodCash, PaidByID: "9", ShoppedAt: time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC),
	}
	app.repo.expenses = []domain.Expense{stored}
	app.open()
	app.waitReady()
	open := func() {
		t.Helper()
		app.waitFor("the list", app.visible(`#list-content [data-edit]`))
		app.click(`#list-content [data-edit]`)
		app.waitFor("the note that nobody shares it", app.visible("#unshared-note"))
	}

	app.click("#nav-list")
	open()
	assert.Contains(t, app.text(`document.getElementById("details-summary").textContent`), "沒有人分攤")
	app.run(chromedp.SetValue(chromedp.CSS("#name"), "計程車"))
	app.click("#submit-btn")
	app.waitFor("the renamed expense", `document.getElementById("list-content")?.innerText.includes("計程車")`)
	want := stored
	want.Name = "計程車"
	assert.Equal(t, want, app.expenseAt(0), "everything but the name is as stored, shared by nobody")
	assert.False(t, app.flag(app.visible("#unshared-note")))
	assert.True(t, app.flag(`[...document.querySelectorAll("#participants input")].every((box) => box.checked)`), "a new expense is shared by everyone again")

	open()
	app.click("#details-toggle")
	app.waitFor("the people", app.visible("#participants"))
	app.click(`#participants label:has(input[value="8"])`)
	assert.Contains(t, app.text(`document.getElementById("details-summary").textContent`), "只算 Alice")
	app.click("#submit-btn")
	app.waitFor("the list", app.visible("#view-list"))
	assert.Equal(t, []string{"8"}, app.expenseAt(0).ParticipantIDs)
	app.requireNoProblems()
}

func toastSaying(text string) string {
	return fmt.Sprintf(`[...document.querySelectorAll("[data-slot=toast]")].some((el) => el.textContent.includes(%q))`, text)
}

func (a *browserApp) expenseAt(i int) domain.Expense {
	a.repo.mu.Lock()
	defer a.repo.mu.Unlock()
	return a.repo.expenses[i]
}

// The category and payment choices wrap into rows, and the box around them has
// to grow with them or the next field is drawn over the second row.
func TestBrowserWrappedChoicesStayInTheirList(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()

	contained := func(tabsID string) string {
		return fmt.Sprintf(`(() => {
			const list = document.querySelector("#%s [data-slot=tabs-list]");
			const bottom = list.getBoundingClientRect().bottom;
			return [...list.querySelectorAll("button")].every((b) => b.getBoundingClientRect().bottom <= bottom + 0.5);
		})()`, tabsID)
	}
	assert.True(t, app.flag(contained("category-tabs")))
	app.click("#details-toggle")
	app.waitFor("the details", app.visible("#method-tabs"))
	assert.True(t, app.flag(contained("method-tabs")))
	app.click("#more-categories-btn")
	assert.True(t, app.flag(contained("category-tabs")), "with every category showing")

	assert.True(t, app.flag(`performance.getEntriesByType("resource")
		.filter((entry) => entry.name.includes("/static/") && !entry.name.includes("shadcn-templ"))
		.every((entry) => entry.name.includes("/static/build/"))`), "no asset is asked for by an address that outlives a deploy")

	app.requireNoProblems()
}

func TestBrowserEnforcesContentSecurityPolicy(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()

	csp := app.text(`fetch("/").then((response) => response.headers.get("content-security-policy"))`)
	assert.Contains(t, csp, "script-src 'self' https://telegram.org")

	injected := evalBrowser[bool](app, `(() => {
		const script = document.createElement("script");
		script.textContent = "window.__injected = true";
		document.head.appendChild(script);
		return window.__injected === true;
	})()`)
	assert.False(t, injected, "an inline script must be refused")
	require.Eventually(t, func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return strings.Contains(strings.Join(app.problems, "\n"), "security:")
	}, 5*time.Second, 20*time.Millisecond, "CSP violations must reach the page log observer")
}

func TestBrowserReportsPageProblems(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()
	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		console.error("browser-observer-console");
		setTimeout(() => { throw new Error("browser-observer-exception"); }, 0);
	})()`))
	require.Eventually(t, func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		problems := strings.Join(app.problems, "\n")
		return strings.Contains(problems, "console.error:") &&
			strings.Contains(problems, "browser-observer-console") &&
			strings.Contains(problems, "exception:") &&
			strings.Contains(problems, "browser-observer-exception")
	}, 5*time.Second, 20*time.Millisecond, "console errors and uncaught exceptions must reach the page observers")
}

func TestBrowserSubmitFailureKeepsTheForm(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()

	app.fillExpense("電車", "480")
	app.failPost.Store(true)
	app.click("#submit-btn")
	app.waitFor("the failure toast", `document.querySelector("[data-slot=toast]")?.textContent.includes("網路連線有問題")`)
	assert.Equal(t, "電車", app.text(`document.getElementById("name").value`), "what was typed survives the failure")
	assert.Equal(t, "480", app.text(`document.getElementById("price").value`))
	assert.Equal(t, 0, app.expenseCount())
	assert.True(t, app.submitEnabled(), "the person can try again")

	app.failPost.Store(false)
	app.click("#submit-btn")
	app.waitFor("the success toast", `document.querySelector("[data-slot=toast][data-type='success']") !== null`)
	assert.Equal(t, 1, app.expenseCount(), "one retry files one expense")
}

func (a *browserApp) submitEnabled() bool {
	a.waitFor("the submit button", `document.getElementById("submit-btn").disabled === false`)
	return evalBrowser[bool](a, `document.getElementById("submit-btn").disabled === false`)
}

func TestBrowserTripStates(t *testing.T) {
	t.Run("a service account on no trip is onboarding", func(t *testing.T) {
		app := newBrowserApp(t, appOptions{noTrips: true})
		app.open()
		app.waitFor("the empty-trip page", app.visible("#trip-empty"))
		assert.False(t, app.flag(app.visible("#app")))
	})

	t.Run("a TREK outage offers a retry that recovers", func(t *testing.T) {
		app := newBrowserApp(t, appOptions{tripsDown: true})
		app.open()
		app.waitFor("the trip error", app.visible("#trip-error"))

		app.trips.setError(nil)
		app.click(`#trip-error [data-action="reload"]`)
		app.waitReady()
		assert.True(t, app.flag(app.visible("#app")))
	})
}

func TestBrowserStatisticsFailureOffersRetry(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()

	app.repo.mu.Lock()
	app.repo.queryErr = errors.New("TREK is down")
	app.repo.mu.Unlock()

	app.click("#nav-stats")
	app.waitFor("the statistics error", app.visible("#stats-error"))

	app.repo.mu.Lock()
	app.repo.queryErr = nil
	app.repo.mu.Unlock()

	app.click(`[data-action="retry-view"][data-view="stats"]`)
	app.waitFor("the statistics", `document.getElementById("dashboard-content")?.innerText.includes("0 筆")`)
	assert.False(t, app.flag(app.visible("#stats-error")), "recovered statistics drop the error")
}

func TestBrowserTelegramMiniApp(t *testing.T) {
	t.Run("a signed-in member gets the Telegram theme and a MainButton that files the form", func(t *testing.T) {
		app := newBrowserApp(t, appOptions{telegram: true, scheme: "light"})
		app.open()
		app.waitReady()

		assert.Equal(t, "light", app.text(`document.documentElement.dataset.theme`))
		assert.Equal(t, "rgb(255, 252, 240)", app.text(`getComputedStyle(document.body).backgroundColor`))
		assert.Equal(t, "#fffcf0", strings.ToLower(app.text(`window.__tg.header`)), "Telegram's header takes the page color")
		assert.Equal(t, "#205ea6", strings.ToLower(app.text(`window.__tg.mainButton.color`)))
		assert.True(t, app.flag(`window.__tg.mainButton.isVisible`), "the MainButton is on the form")
		assert.False(t, app.flag(app.visible("#submit-btn")), "the in-page button gives way to it")

		app.click("#nav-stats")
		assert.False(t, app.flag(`window.__tg.mainButton.isVisible`), "the statistics have no form to file")
		app.click("#nav-form")
		assert.True(t, app.flag(`window.__tg.mainButton.isVisible`))

		app.run(chromedp.EvaluateAsDevTools[chromedp.Void](`window.Telegram.WebApp.colorScheme = "dark"; window.__tg.fire("themeChanged")`))
		assert.Equal(t, "dark", app.text(`document.documentElement.dataset.theme`), "the page follows Telegram's theme change")
		assert.Equal(t, "#100f0f", strings.ToLower(app.text(`window.__tg.header`)))
		assert.Equal(t, "#4385be", strings.ToLower(app.text(`window.__tg.mainButton.color`)))

		app.fillExpense("お土産", "3000")
		app.run(chromedp.EvaluateAsDevTools[chromedp.Void](`window.__tg.mainButton.click()`))
		app.waitFor("the success toast", `document.querySelector("[data-slot=toast]")?.textContent.includes("お土産")`)
		require.Equal(t, 1, app.expenseCount())
		assert.Contains(t, app.text(`window.__tg.haptics.join(",")`), "success")

		// Deleting in Telegram mode asks through Telegram.WebApp.showConfirm.
		app.click("#nav-list")
		app.waitFor("the list", app.visible(`#list-content [data-edit]`))
		app.click(`#list-content [data-edit]`)
		app.waitFor("the editor", `document.getElementById("form-title").textContent === "編輯消費"`)
		app.click(`[data-action="delete-expense"]`)
		app.waitFor("the list after delete", app.visible("#view-list"))
		assert.Equal(t, 0, app.expenseCount())
		assert.Contains(t, app.text(`window.__tg.confirms.join(",")`), "確定要刪除這筆消費嗎？")

		app.requireNoProblems()
	})

	t.Run("a forged init_data is refused", func(t *testing.T) {
		app := newBrowserApp(t, appOptions{telegram: true, badSignature: true})
		app.open()
		app.waitFor("the refusal", app.visible("#forbidden"))
		assert.False(t, app.flag(app.visible("#app")))
	})

	t.Run("someone who is not a member is refused", func(t *testing.T) {
		app := newBrowserApp(t, appOptions{telegram: true, userID: 99999})
		app.open()
		app.waitFor("the refusal", app.visible("#forbidden"))
		assert.False(t, app.flag(app.visible("#app")))
	})
}

func TestBrowserAccessibility(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()

	assert.NotContains(t, app.text(`document.querySelector('meta[name="viewport"]').content`), "user-scalable=no", "people can pinch-zoom")

	t.Run("the amount sheet is a dialog the keyboard can open and leave", func(t *testing.T) {
		app.run(chromedp.Focus(chromedp.CSS("#price")), chromedp.KeyEvent(kb.Enter))
		app.waitFor("the numpad", app.visible("#numpad-sheet"))
		assert.Equal(t, "dialog", app.text(`document.getElementById("numpad-sheet").getAttribute("role")`))
		assert.Equal(t, "true", app.text(`document.getElementById("numpad-sheet").getAttribute("aria-modal")`))
		app.waitFor("focus to move into the sheet", `document.activeElement.id === "numpad-confirm"`)

		app.run(chromedp.KeyEvent(kb.Escape))
		app.waitFor("the numpad to close", `document.getElementById("numpad-sheet").classList.contains("hidden")`)
		assert.Equal(t, "price", app.text(`document.activeElement.id`), "focus returns to the field")
	})

	t.Run("every control on screen has a name", func(t *testing.T) {
		app.click("#price") // open the sheet so its keys are counted too
		app.waitFor("the numpad", app.visible("#numpad-sheet"))

		unnamed := evalBrowser[[]string](app, `[...document.querySelectorAll("button, select, input:not([type=hidden])")]
			.filter((el) => el.getClientRects().length > 0)
			.filter((el) => !(el.getAttribute("aria-label") || el.labels?.[0]?.textContent.trim() || el.textContent.trim() || el.title))
			.map((el) => el.outerHTML.slice(0, 80))`)
		assert.Empty(t, unnamed)

		app.click("#numpad-confirm")
	})

	t.Run("the pickers are single-choice groups that track the selection", func(t *testing.T) {
		for _, group := range []string{"category-tabs", "currency-tabs", "method-tabs"} {
			checked := app.text(`document.querySelectorAll("#` + group + ` [aria-checked=true]").length + ""`)
			assert.Equal(t, "1", checked, group)
		}

		other := string(domain.CategoryValues()[1])
		app.click(`#category-tabs [data-templ-value="` + other + `"]`)
		app.waitFor("the choice to be announced", `document.querySelector('#category-tabs [data-templ-value="`+other+`"]').getAttribute("aria-checked") === "true"`)
		assert.Equal(t, "1", app.text(`document.querySelectorAll("#category-tabs [aria-checked=true]").length + ""`))
	})

	t.Run("the navigation says where you are", func(t *testing.T) {
		assert.Equal(t, "page", app.text(`document.getElementById("nav-form").getAttribute("aria-current")`))
		for _, tab := range []string{"list", "stats", "settle", "form"} {
			app.click("#nav-" + tab)
			assert.Equal(t, "page", app.text(`document.getElementById("nav-`+tab+`").getAttribute("aria-current")`), tab)
			assert.Equal(t, "1", app.text(`document.querySelectorAll("#bottom-nav [aria-current]").length + ""`), "only the tab showing is current")
		}
	})

	app.requireNoProblems()
}

type browserReceiptAnalyzer struct {
	analysis *domain.ReceiptAnalysis
	err      error
}

func (b browserReceiptAnalyzer) Analyze(_ context.Context, _ []byte) (*domain.ReceiptAnalysis, error) {
	return b.analysis, b.err
}

func TestBrowserReceiptScanAndSave(t *testing.T) {
	analyzer := browserReceiptAnalyzer{
		analysis: &domain.ReceiptAnalysis{
			Summary:       "LAWSON 超商",
			Total:         860,
			Currency:      domain.CurrencyJPY,
			Category:      domain.CategoryHealth,
			PaymentMethod: domain.PaymentMethodIcCard,
			Items: []domain.ReceiptItem{
				{Name: "からあげクン", NameZH: "炸雞塊", Price: 260, Category: domain.CategoryFood},
				{Name: "お茶", NameZH: "綠茶", Price: 600, Category: domain.CategoryGroceries},
			},
		},
	}
	app := newBrowserApp(t, appOptions{analyzer: analyzer})
	app.open()
	app.waitReady()

	assert.False(t, app.flag(app.visible("#more-categories")), "secondary categories start collapsed")

	app.scanReceipt()
	app.waitFor("the scanned summary", `document.getElementById("name").value === "LAWSON 超商"`)
	assert.Equal(t, "860", app.text(`document.getElementById("price").value`))
	assert.Equal(t, "JPY", app.text(`document.getElementById("currency-input").value`))
	assert.Equal(t, "health", app.text(`document.getElementById("category-input").value`))
	assert.Equal(t, "ic_card", app.text(`document.getElementById("method-input").value`))
	summary := app.text(`document.getElementById("details-summary").textContent`)
	assert.Contains(t, summary, "醫療", "the folded details say what the scan filled in")
	assert.Contains(t, summary, "IC卡")
	assert.False(t, app.flag(app.visible("#category-tabs")), "the lines take the page and the category is folded away")
	app.click("#details-toggle")
	assert.True(t, app.flag(app.visible("#more-categories")), "selecting a secondary category expands the section")
	assert.NotEmpty(t, app.text(`document.getElementById("receipt-token").value`), "the scan leaves a token for its photo, not an upload")

	requestID := app.text(`document.getElementById("request-id").value`)
	require.NotEmpty(t, requestID, "the form names the expense it is about to file")

	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("LAWSON 超商"))
	app.waitFor("a new request id", `document.getElementById("request-id").value !== `+strconv.Quote(requestID))
	assert.Empty(t, app.text(`document.getElementById("receipt-token").value`), "the token is spent with the expense")

	require.Equal(t, 1, app.expenseCount())
	saved := app.expenseAt(0)
	assert.Equal(t, "LAWSON 超商", saved.Name)
	assert.Equal(t, uint64(860), saved.Price)
	assert.Equal(t, domain.CurrencyJPY, saved.Currency)
	assert.Equal(t, domain.CategoryHealth, saved.Category)
	assert.Equal(t, domain.PaymentMethodIcCard, saved.Method)
	assert.Equal(t, "https://example.com/receipt.jpg", saved.ReceiptURL)
	require.Len(t, saved.ReceiptItems, 2)
	assert.Equal(t, "からあげクン（炸雞塊）", saved.ReceiptItems[0].Name)
	assert.Equal(t, int64(260), saved.ReceiptItems[0].Price)
	assert.Empty(t, saved.ReceiptItems[0].ParticipantIDs, "a receipt nobody was picked on is shared whole")
	assert.False(t, app.flag(app.visible("#receipt-lines")), "the lines go with the receipt")
	assert.True(t, app.flag(app.visible("#category-tabs")), "the plain form is back")

	app.requireNoProblems()
}

// gatedAnalyzer answers each scan with the next receipt, once release lets it.
type gatedAnalyzer struct {
	receipts chan *domain.ReceiptAnalysis
}

func (g gatedAnalyzer) Analyze(ctx context.Context, _ []byte) (*domain.ReceiptAnalysis, error) {
	select {
	case receipt := <-g.receipts:
		return receipt, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// The last expense's day and people are not the next one's: they are folded
// into one line, where a receipt from last week easily goes on unnoticed.
func TestBrowserSavingStartsTheNextExpenseAfresh(t *testing.T) {
	day := time.Now().UTC().AddDate(0, 0, -9).Truncate(24 * time.Hour)
	receipt := &domain.ReceiptAnalysis{
		Summary: "藥妝店", Total: 3000, Currency: domain.CurrencyTWD, Category: domain.CategoryShopping,
		PaymentMethod: domain.PaymentMethodCash, Date: day,
	}
	app := newBrowserApp(t, appOptions{analyzer: browserReceiptAnalyzer{analysis: receipt}})
	app.open()
	app.waitReady()
	today := app.text(`document.getElementById("date-input").value`)

	app.scanReceipt()
	app.waitFor("the receipt's day", `document.getElementById("date-input").value === `+strconv.Quote(day.Format(time.DateOnly)))
	app.click("#details-toggle")
	app.click(`#participants label:has(input[value="9"])`)
	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("藥妝店"))
	require.Equal(t, 1, app.expenseCount())
	assert.True(t, app.expenseAt(0).ShoppedAt.Equal(day))
	assert.Equal(t, []string{"8"}, app.expenseAt(0).ParticipantIDs)

	app.waitFor("today again", `document.getElementById("date-input").value === `+strconv.Quote(today))
	assert.True(t, app.flag(`[...document.querySelectorAll('#participants input')].every((box) => box.checked)`))
	app.requireNoProblems()
}

// An expense opened from 明細 uses the form a receipt was being read into. The
// scan must not land in it, and the unsaved receipt must still be there after.
func TestBrowserEditingKeepsTheUnsavedReceipt(t *testing.T) {
	gate := gatedAnalyzer{receipts: make(chan *domain.ReceiptAnalysis, 1)}
	app := newBrowserApp(t, appOptions{analyzer: gate})
	stored := domain.Expense{
		ID: "exp-0", Name: "拉麵", Price: 900, Currency: domain.CurrencyTWD, Category: domain.CategoryFood,
		Method: domain.PaymentMethodCash, PaidByID: "8", ParticipantIDs: []string{"8", "9"},
		ShoppedAt: time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC),
	}
	app.repo.expenses = []domain.Expense{stored}
	app.open()
	app.waitReady()
	openStored := func() {
		app.click("#nav-list")
		app.waitFor("the list", app.visible(`#list-content [data-edit]`))
		app.click(`#list-content [data-edit]`)
		app.waitFor("the editor", `document.getElementById("form-title").textContent === "編輯消費"`)
	}

	app.scanReceipt()
	app.waitFor("the scan to be running", app.visible("#scan-status"))
	openStored()
	gate.receipts <- drugstoreReceipt()
	app.waitFor("word that the receipt was read", toastSaying("收據辨識好了"))
	assert.Equal(t, "拉麵", app.text(`document.getElementById("name").value`), "the expense being edited is left alone")
	assert.Equal(t, "900", app.text(`document.getElementById("price").value`))
	app.click("#submit-btn")
	app.waitFor("the list", app.visible("#view-list"))
	assert.Equal(t, stored, app.expenseAt(0))

	app.waitFor("the form to be for new expenses again", `document.getElementById("form-title").textContent === "新增消費"`)
	app.click("#nav-form")
	app.waitFor("the receipt that waited", app.visible("#receipt-lines"))
	assert.Equal(t, "16500", app.text(`document.getElementById("price").value`))
	app.click(`[data-assign="0:8"]`)

	openStored()
	assert.False(t, app.flag(app.visible("#receipt-lines")))
	app.click(`[data-action="cancel-edit"]`)
	app.waitFor("the form to be for new expenses again", `document.getElementById("form-title").textContent === "新增消費"`)
	app.click("#nav-form")
	app.waitFor("the receipt again", app.visible("#receipt-lines"))
	assert.Equal(t, "ココカラファイン 藥妝店", app.text(`document.getElementById("name").value`))
	assert.Equal(t, "true false", app.text(`["0:8", "0:9"].map((key) => document.querySelector('[data-assign="' + key + '"]').getAttribute("aria-pressed")).join(" ")`), "the line stays with who it was given to")
	assert.Equal(t, "1", app.text(`document.getElementById("assign-input").value`))
	app.requireNoProblems()
}

// A taxi typed while the receipt is read is an expense of its own: the scan
// must not replace it, nor be cleared away with it once it is filed.
func TestBrowserAScanWaitsForTheExpenseBeingTyped(t *testing.T) {
	gate := gatedAnalyzer{receipts: make(chan *domain.ReceiptAnalysis, 1)}
	app := newBrowserApp(t, appOptions{analyzer: gate, extraTrips: []domain.Trip{{ID: 20, Title: "2026 Osaka Food", Currency: domain.CurrencyJPY}}})
	app.open()
	app.waitReady()

	app.scanReceipt()
	app.waitFor("the scan to be running", app.visible("#scan-status"))
	app.fillExpense("計程車", "250")
	gate.receipts <- drugstoreReceipt()
	app.waitFor("the offer of the receipt", app.visible("#scan-waiting"))
	assert.Equal(t, "計程車", app.text(`document.getElementById("name").value`))
	assert.Equal(t, "250", app.text(`document.getElementById("price").value`))

	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		const sel = document.getElementById("trip-select");
		sel.value = "20";
		sel.dispatchEvent(new Event("change", { bubbles: true }));
	})()`))
	app.waitFor("word that the receipt comes first", toastSaying("先不換旅行"))
	assert.Equal(t, "10", app.text(`document.getElementById("trip-select").value`))

	app.click("#submit-btn")
	app.waitFor("the receipt that waited", app.visible("#receipt-lines"))
	require.Equal(t, 1, app.expenseCount())
	assert.Equal(t, "計程車", app.expenseAt(0).Name)
	assert.Empty(t, app.expenseAt(0).ReceiptURL)
	assert.Equal(t, "16500", app.text(`document.getElementById("price").value`))
	assert.False(t, app.flag(app.visible("#scan-waiting")))

	// The taxi's toast slides in over the button, and would take the press.
	app.waitFor("the taxi's toast", toastSaying("計程車"))
	app.closeToasts()
	app.click("#submit-btn")
	app.waitFor("the receipt to be filed", toastSaying("藥妝店"))
	require.Equal(t, 2, app.expenseCount())

	app.fillExpense("計程車", "300")
	app.scanReceipt()
	app.waitFor("the scan to be running", app.visible("#scan-status"))
	gate.receipts <- &domain.ReceiptAnalysis{Summary: "藥妝店", Currency: domain.CurrencyJPY}
	app.waitFor("the offer of the receipt", app.visible("#scan-waiting"))
	app.click("#scan-waiting")
	app.waitFor("the receipt in place of what was typed", `document.getElementById("name").value === "藥妝店"`)
	assert.Empty(t, app.text(`document.getElementById("price").value`), "the taxi's price is not the receipt's")
	app.requireNoProblems()
}

// closeToasts takes away what lies over the bottom of the page. Wait for a toast
// that is still to come first.
func (a *browserApp) closeToasts() {
	a.t.Helper()
	a.run(chromedp.Evaluate[chromedp.Void](`document.querySelectorAll("[data-slot=toast-close]").forEach((button) => button.click())`))
	a.waitFor("the toasts to close", `!document.querySelector("[data-slot=toast]")`)
}

func (a *browserApp) scanReceipt() {
	a.t.Helper()
	a.run(chromedp.Evaluate[chromedp.Void](`(() => {
		const input = document.getElementById("receipt-file-input");
		const dt = new DataTransfer();
		dt.items.add(new File(["fake-image"], "receipt.jpg", { type: "image/jpeg" }));
		input.files = dt.files;
		input.dispatchEvent(new Event("change", { bubbles: true }));
	})()`))
}

// failingAnalyzer fails until it is let through.
type failingAnalyzer struct{ works atomic.Bool }

func (f *failingAnalyzer) Analyze(context.Context, []byte) (*domain.ReceiptAnalysis, error) {
	if !f.works.Load() {
		return nil, errors.New("the model is busy")
	}
	return drugstoreReceipt(), nil
}

// The page logs the refused request, so this one does not ask for a quiet console.
func TestBrowserAReceiptThatCouldNotBeReadIsNotTakenAgain(t *testing.T) {
	analyzer := &failingAnalyzer{}
	app := newBrowserApp(t, appOptions{analyzer: analyzer})
	app.open()
	app.waitReady()

	app.scanReceipt()
	app.waitFor("the choice", app.visible("#scan-failed"))
	app.click("#scan-by-hand-btn")
	assert.False(t, app.flag(app.visible("#scan-failed")))
	app.fillExpense("藥妝", "500")
	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("藥妝"))
	require.Equal(t, 1, app.expenseCount())
	assert.NotEmpty(t, app.expenseAt(0).ReceiptURL, "what was typed by hand has its photo")

	app.scanReceipt()
	app.waitFor("the choice", app.visible("#scan-failed"))
	analyzer.works.Store(true)
	app.click("#scan-retry-btn")
	app.waitFor("the receipt", app.visible("#receipt-lines"))
	assert.Equal(t, "16500", app.text(`document.getElementById("price").value`))
	assert.False(t, app.flag(app.visible("#scan-failed")))
}

// drugstoreReceipt is a long receipt of two people's things, the case the page is laid out for.
func drugstoreReceipt() *domain.ReceiptAnalysis {
	analysis := &domain.ReceiptAnalysis{
		Summary:  "ココカラファイン 藥妝店",
		Currency: domain.CurrencyJPY,
		Category: domain.CategoryShopping,
	}
	for i := range 15 {
		analysis.Items = append(analysis.Items, domain.ReceiptItem{
			Name: fmt.Sprintf("薬用スキンケア化粧水 つめかえ用 %d", i+1), NameZH: "藥用保濕化妝水補充包", Price: 1000,
		})
	}
	analysis.Total = 16500
	return analysis
}

func TestBrowserGivesReceiptLinesToPeople(t *testing.T) {
	app := newBrowserApp(t, appOptions{analyzer: browserReceiptAnalyzer{analysis: drugstoreReceipt()}})
	app.open()
	app.waitReady()
	app.scanReceipt()
	app.waitFor("the lines", app.visible("#receipt-lines"))

	pressed := func(key string) string {
		return app.text(fmt.Sprintf(`document.querySelector('[data-assign="%s"]').getAttribute("aria-pressed")`, key))
	}
	totals := func() string { return app.text(`document.getElementById("assign-totals").textContent`) }

	assert.Equal(t, "true true", pressed("0:8")+" "+pressed("0:9"), "a line starts out everyone's")
	assert.Contains(t, totals(), "Bob 還 Alice 約 ¥8,250")
	assert.False(t, app.flag(app.visible("#assign-note")))

	app.click(`[data-assign="all:8"]`)
	for i := 10; i < 15; i++ {
		app.click(fmt.Sprintf(`[data-assign="%d:9"]`, i))
	}
	assert.Equal(t, "true false", pressed("0:8")+" "+pressed("0:9"))
	assert.Equal(t, "false true", pressed("14:8")+" "+pressed("14:9"))
	assert.Contains(t, totals(), "Bob 還 Alice 約 ¥5,500")
	assert.Contains(t, app.text(`document.getElementById("assign-note").textContent`), "稅金等 ¥1,500")

	app.click(`[data-assign="0:8"]`)
	assert.Equal(t, "true true", pressed("0:8")+" "+pressed("0:9"), "pressing the owner again shares the line")
	app.click(`[data-assign="0:8"]`)

	assert.Equal(t, "記一筆 ¥16,500", app.text(`document.getElementById("submit-label").textContent`))
	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("藥妝店"))
	require.Equal(t, 1, app.expenseCount(), "the receipt is one expense")
	saved := app.expenseAt(0)
	assert.Equal(t, "8", saved.PaidByID)
	require.Len(t, saved.ReceiptItems, 15)
	assert.Equal(t, []string{"8"}, saved.ReceiptItems[0].ParticipantIDs)
	assert.Equal(t, []string{"9"}, saved.ReceiptItems[14].ParticipantIDs)

	app.requireNoProblems()
}

// A price misread high enough makes the lines pass the total, which used to
// hide them; corrected, they can be given out again.
func TestBrowserCorrectsAMisreadLine(t *testing.T) {
	receipt := &domain.ReceiptAnalysis{
		Summary: "藥妝店", Total: 1980, Currency: domain.CurrencyJPY, Category: domain.CategoryShopping,
		PaymentMethod: domain.PaymentMethodCash,
		Items:         []domain.ReceiptItem{{Name: "化粧水", Price: 7000}, {Name: "目薬", Price: 500}, {Name: "読み違い", Price: 40}},
	}
	app := newBrowserApp(t, appOptions{analyzer: browserReceiptAnalyzer{analysis: receipt}})
	app.open()
	app.waitReady()
	app.scanReceipt()
	app.waitFor("the lines", app.visible("#receipt-lines"))
	assert.Contains(t, app.text(`document.getElementById("assign-note").textContent`), "可能有價格讀錯")
	assert.False(t, app.flag(app.visible(`[data-assign="0:8"]`)), "lines that do not fit the total are not given out")

	typeInto := func(id, value string) {
		app.run(chromedp.Evaluate[chromedp.Void](fmt.Sprintf(`(() => {
			const field = document.getElementById(%q);
			field.value = %q;
			field.dispatchEvent(new Event("input", { bubbles: true }));
		})()`, id, value)))
	}

	app.click(`[data-assign="0:edit"]`)
	app.waitFor("the line's price", app.visible("#line-price"))
	assert.Equal(t, "7000", app.text(`document.getElementById("line-price").value`))
	typeInto("line-price", "1000")
	app.run(chromedp.SendKeys(chromedp.CSS("#line-price"), kb.Enter))
	app.waitFor("the people beside the lines", app.visible(`[data-assign="0:8"]`))
	assert.Equal(t, 0, app.expenseCount(), "Enter closes the line and does not file the form")

	app.click(`[data-assign="2:edit"]`)
	app.click(`[data-assign="remove"]`)
	app.waitFor("the line to go", `document.querySelectorAll("#assign-lines li").length === 2`)
	app.click(`[data-assign="1:9"]`)

	app.click("#add-line-btn")
	app.waitFor("the new line", app.visible("#line-name"))
	typeInto("line-name", "マスク")
	typeInto("line-price", "¥300")
	assert.Contains(t, app.text(`document.getElementById("assign-note").textContent`), "稅金等 ¥180")

	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("藥妝店"))
	require.Equal(t, 1, app.expenseCount())
	var got []string
	for _, line := range app.expenseAt(0).ReceiptItems {
		got = append(got, fmt.Sprint(line.Name, line.Price, line.ParticipantIDs))
	}
	assert.Equal(t, []string{"化粧水1100 []", "目薬550 [9]", "マスク330 []"}, got, "a line still open when the form is sent counts")
	assert.False(t, app.flag(app.visible("#receipt-lines")))
	app.requireNoProblems()
}

func TestBrowserWarnsOfAReceiptFiledBefore(t *testing.T) {
	day := time.Now().UTC().AddDate(0, 0, -4).Truncate(24 * time.Hour)
	receipt := drugstoreReceipt()
	receipt.Date = day
	app := newBrowserApp(t, appOptions{analyzer: browserReceiptAnalyzer{analysis: receipt}})
	app.repo.expenses = []domain.Expense{{
		ID: "exp-0", Name: "藥妝", Price: 16500, Currency: domain.CurrencyJPY, ExchangeRate: decimal.RequireFromString("0.22"),
		Category: domain.CategoryShopping, Method: domain.PaymentMethodCash, PaidByID: "8", ShoppedAt: day,
	}}
	app.open()
	app.waitReady()
	app.scanReceipt()
	app.waitFor("the warning", app.visible("#duplicate-note"))
	assert.Contains(t, app.text(`document.getElementById("duplicate-note").textContent`), "一樣金額的「藥妝」")
	assert.False(t, app.flag(app.visible("#day-note")))

	app.click("#details-toggle")
	app.click("#date-today-btn")
	app.waitFor("the warning to go with the day", `!(`+app.visible("#duplicate-note")+`)`)
	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("藥妝店"))
	assert.Equal(t, 2, app.expenseCount(), "the warning does not stand in the way")
	app.requireNoProblems()
}

func TestBrowserSplitsAReceiptIntoExpenses(t *testing.T) {
	app := newBrowserApp(t, appOptions{analyzer: browserReceiptAnalyzer{analysis: drugstoreReceipt()}})
	app.open()
	app.waitReady()
	app.scanReceipt()
	app.waitFor("the lines", app.visible("#receipt-lines"))

	app.click(`[data-assign="0:9"]`)
	app.click("#split-toggle")
	assert.False(t, app.flag(app.visible(`[data-assign="0:9"]`)), "separate expenses are not given out line by line")
	assert.Equal(t, "新增 15 筆消費", app.text(`document.getElementById("submit-label").textContent`))
	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("記成 15 筆"))
	assert.Equal(t, 15, app.expenseCount())

	app.requireNoProblems()
}

// The blocks of the form follow one another without overlapping and nothing runs
// off the side, on the narrow phones where they once did.
func TestBrowserFormFitsAPhone(t *testing.T) {
	app := newBrowserApp(t, appOptions{analyzer: browserReceiptAnalyzer{analysis: drugstoreReceipt()}})
	app.run(chromedp.EmulateViewport(360, 740, chromedp.EmulateMobile))
	app.open()
	app.waitReady()

	misplaced := func() []string {
		return evalBrowser[[]string](app, `(() => {
			const shown = (el) => el.getClientRects().length > 0;
			const wrong = [];
			const blocks = [...document.getElementById("expense-form").children]
				.filter((el) => shown(el) && getComputedStyle(el).position === "static");
			blocks.forEach((el, i) => {
				const next = blocks[i + 1];
				if (next && el.getBoundingClientRect().bottom > next.getBoundingClientRect().top + 0.5) wrong.push(el.id + " over " + next.id);
			});
			for (const el of document.querySelectorAll("#expense-form button, #expense-form input, #expense-form select, #expense-form label, #expense-form li span")) {
				const r = el.getBoundingClientRect();
				if (shown(el) && r.width > 1 && (r.left < -0.5 || r.right > innerWidth + 0.5)) wrong.push("off the side: " + el.outerHTML.slice(0, 90));
			}
			for (const el of document.querySelectorAll("#expense-form button")) {
				if (shown(el) && el.scrollWidth > el.clientWidth + 1) wrong.push("words past the button: " + el.outerHTML.slice(0, 90));
			}
			if (document.documentElement.scrollWidth > innerWidth) wrong.push("the page scrolls sideways");
			return wrong;
		})()`)
	}

	app.click("#more-categories-btn")
	app.click("#details-toggle")
	app.waitFor("the details", app.visible("#details"))
	app.click(`#currency-tabs [data-templ-value="JPY"]`)
	app.waitFor("the live exchange rate", `document.getElementById("exchange-rate-input").value === "0.22"`)
	app.waitFor("the rate to unfold", `document.getElementById("exchange-rate-section").getAnimations().length === 0`)
	assert.Empty(t, misplaced(), "typing an expense in, everything open")

	app.scanReceipt()
	app.waitFor("the lines", app.visible("#receipt-lines"))
	assert.Empty(t, misplaced(), "a scanned receipt")
	app.click(`[data-assign="1:edit"]`)
	app.waitFor("the line's fields", app.visible("#line-price"))
	assert.Empty(t, misplaced(), "a line being corrected")
	app.click(`[data-assign="done"]`)
	app.waitFor("the line to close", `!document.getElementById("line-price")`)
	app.click("#details-toggle")
	app.waitFor("the details", app.visible("#details"))
	assert.Empty(t, misplaced(), "a scanned receipt, everything open")

	app.requireNoProblems()
}

// Telegram for Android's file picker offers only the gallery, so the Mini App
// runs the camera itself there.
func TestBrowserAndroidCameraScansAReceipt(t *testing.T) {
	analyzer := browserReceiptAnalyzer{
		analysis: &domain.ReceiptAnalysis{Summary: "LAWSON 超商", Total: 860, Currency: domain.CurrencyJPY},
	}
	app := newBrowserApp(t, appOptions{telegram: true, platform: "android", analyzer: analyzer})
	app.open()
	app.waitReady()

	require.True(t, app.flag(app.visible("#receipt-camera-btn")))
	assert.Equal(t, "從相簿選", app.text(`document.querySelector('label[for="receipt-file-input"] [data-gallery-label]').textContent`))

	app.click("#receipt-camera-btn")
	app.waitFor("the running camera", `!document.getElementById("camera-shutter").disabled`)
	assert.False(t, app.flag(`window.__tg.mainButton.isVisible`), "the MainButton cannot file the form from under the camera")
	app.click("#camera-cancel")
	assert.False(t, app.flag(app.visible("#camera-sheet")))
	assert.True(t, app.flag(`window.__tg.mainButton.isVisible`))
	assert.True(t, app.flag(`document.getElementById("camera-video").srcObject === null`), "the camera is let go")

	app.click("#receipt-camera-btn")
	app.waitFor("the running camera", `!document.getElementById("camera-shutter").disabled`)
	app.click("#camera-shutter")
	app.waitFor("the scanned summary", `document.getElementById("name").value === "LAWSON 超商"`)
	assert.False(t, app.flag(app.visible("#camera-sheet")))
	assert.NotEmpty(t, app.text(`document.getElementById("receipt-token").value`), "the picture is scanned like a chosen one")
	app.waitFor("the photo beside the amount", app.visible("#scan-photo"))

	app.requireNoProblems()
}

func TestBrowserOtherClientsKeepTheFilePicker(t *testing.T) {
	app := newBrowserApp(t, appOptions{telegram: true, platform: "ios"})
	app.open()
	app.waitReady()

	assert.False(t, app.flag(app.visible("#receipt-camera-btn")))
	assert.Equal(t, "拍照 / 上傳收據辨識", app.text(`document.querySelector('label[for="receipt-file-input"] [data-gallery-label]').textContent`))
	app.requireNoProblems()
}

func TestBrowserForeignCurrencyAndNumpadMath(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()

	app.click(`#currency-tabs [data-templ-value="JPY"]`)
	app.waitFor("the live exchange rate", `document.getElementById("exchange-rate-input").value === "0.22"`)
	assert.Equal(t, "(即時)", app.text(`document.getElementById("rate-status").textContent`))
	assert.Contains(t, app.text(`document.getElementById("rate-hint").textContent`), "1 JPY = NT$0.2200")

	app.click("#price")
	app.waitFor("the numpad", app.visible("#numpad-sheet"))
	app.click(`[data-numpad-key="1"]`)
	app.click(`[data-numpad-key="00"]`)
	app.click(`[data-numpad-key="+"]`)
	app.click(`[data-numpad-key="9"]`)
	app.click(`[data-numpad-key="00"]`)
	assert.Equal(t, "100+900 = 1,000", app.text(`document.getElementById("numpad-display").textContent`))
	assert.Equal(t, "≈ NT$220", app.text(`document.getElementById("numpad-convert").textContent`))
	assert.Equal(t, "1000", app.text(`document.getElementById("price").value`))
	app.click("#numpad-confirm")

	app.click(`#category-tabs [data-templ-value="transport"]`)
	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("交通"))

	require.Equal(t, 1, app.expenseCount())
	filed := app.expenseAt(0)
	assert.Equal(t, "交通", filed.Name)
	assert.Equal(t, uint64(1000), filed.Price)
	assert.Equal(t, domain.CurrencyJPY, filed.Currency)
	assert.Equal(t, "0.22", filed.ExchangeRate.String())

	app.failRates.Store(true)
	app.run(chromedp.Evaluate[chromedp.Void](`document.getElementById("exchange-rate-input").value = ""`))
	app.click("#fetch-rate-btn")
	app.waitFor("the cached rate fallback", `document.getElementById("rate-status").textContent.includes("快取")`)
	assert.Equal(t, "0.22", app.text(`document.getElementById("exchange-rate-input").value`))
}

func TestBrowserMultiTripSwitchAndScopedDefaults(t *testing.T) {
	app := newBrowserApp(t, appOptions{
		extraTrips: []domain.Trip{{ID: 20, Title: "2026 Osaka Food", Currency: domain.CurrencyJPY}},
	})
	app.open()
	app.waitReady()

	assert.Equal(t, "10", app.text(`document.body.dataset.tripId`))
	assert.Equal(t, "TWD", app.text(`document.getElementById("currency-input").value`))
	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		const sel = document.getElementById("paid-by-select");
		sel.value = "67890";
	})()`))
	app.fillExpense("台北計程車", "250")
	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("台北計程車"))

	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		const sel = document.getElementById("trip-select");
		sel.value = "20";
		sel.dispatchEvent(new Event("change", { bubbles: true }));
	})()`))
	app.waitFor("trip 20 to load", `document.body.dataset.tripId === "20" && document.body.dataset.appReady === "true"`)
	assert.Equal(t, "JPY", app.text(`document.getElementById("currency-input").value`), "trip 20 uses its own currency")
	assert.Equal(t, "12345", app.text(`document.getElementById("paid-by-select").value`), "trip 10's saved payer does not leak to trip 20")

	app.requireNoProblems()
}

// The receipt is under the wrong trip: switching brings it along, on the day it
// has there.
func TestBrowserSwitchingTheTripKeepsTheReceipt(t *testing.T) {
	today := time.Now().UTC().Truncate(24 * time.Hour)
	receipt := drugstoreReceipt()
	receipt.Date = today.AddDate(0, 0, -30)
	app := newBrowserApp(t, appOptions{
		analyzer: browserReceiptAnalyzer{analysis: receipt},
		// The trip under way is the one the page opens on.
		extraTrips: []domain.Trip{
			{ID: 30, Title: "溪頭", Currency: domain.CurrencyTWD, StartDate: today.AddDate(0, 0, -2), EndDate: today.AddDate(0, 0, 2)},
			{ID: 20, Title: "大阪", Currency: domain.CurrencyJPY, StartDate: receipt.Date.AddDate(0, 0, -1), EndDate: receipt.Date.AddDate(0, 0, 1)},
		},
	})
	app.open()
	app.waitReady()
	assert.Equal(t, "30", app.text(`document.body.dataset.tripId`))
	// A picture the browser can draw, for the small one beside the amount.
	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		const canvas = document.createElement("canvas");
		canvas.width = 60;
		canvas.height = 90;
		canvas.getContext("2d").fillRect(0, 0, 60, 90);
		canvas.toBlob((blob) => {
			const dt = new DataTransfer();
			dt.items.add(new File([blob], "receipt.png", { type: "image/png" }));
			const input = document.getElementById("receipt-file-input");
			input.files = dt.files;
			input.dispatchEvent(new Event("change", { bubbles: true }));
		});
	})()`))
	app.waitFor("word that the day does not fit", app.visible("#day-note"))
	app.waitFor("the photo", app.visible("#scan-photo"))
	app.click(`[data-assign="0:8"]`)

	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		const sel = document.getElementById("trip-select");
		sel.value = "20";
		sel.dispatchEvent(new Event("change", { bubbles: true }));
	})()`))
	app.waitFor("trip 20 to load", `document.body.dataset.tripId === "20" && document.body.dataset.appReady === "true"`)
	app.waitFor("the receipt again", app.visible("#receipt-lines"))
	app.waitFor("the receipt's own day", `document.getElementById("date-input").value === `+strconv.Quote(receipt.Date.Format(time.DateOnly)))
	assert.False(t, app.flag(app.visible("#day-note")))
	assert.Equal(t, "16500", app.text(`document.getElementById("price").value`))
	assert.Equal(t, "true false", app.text(`["0:8", "0:9"].map((key) => document.querySelector('[data-assign="' + key + '"]').getAttribute("aria-pressed")).join(" ")`))
	app.waitFor("the photo", app.visible("#scan-photo"))

	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("藥妝店"))
	require.Equal(t, 1, app.expenseCount())
	assert.True(t, app.expenseAt(0).ShoppedAt.Equal(receipt.Date))
	assert.NotEmpty(t, app.expenseAt(0).ReceiptURL)
	app.requireNoProblems()
}

func TestBrowserParticipantsValidationAndSplit(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.open()
	app.waitReady()

	app.fillExpense("個人咖啡", "150")

	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		for (const box of document.querySelectorAll('#participants input[name="participants"]')) {
			box.checked = false;
		}
	})()`))
	app.click("#submit-btn")
	app.waitFor("the participants error", app.visible("#participants-error"))
	assert.Equal(t, 0, app.expenseCount(), "no expense is filed with zero participants")

	app.run(chromedp.Evaluate[chromedp.Void](`(() => {
		const bob = document.querySelector('#participants input[value="9"]');
		if (bob) bob.checked = true;
	})()`))
	app.click("#submit-btn")
	app.waitFor("the success toast", toastSaying("個人咖啡"))
	assert.False(t, app.flag(app.visible("#participants-error")))

	require.Equal(t, 1, app.expenseCount())
	assert.Equal(t, []string{"9"}, app.expenseAt(0).ParticipantIDs)

	app.requireNoProblems()
}

func TestBrowserStatisticsDrillDowns(t *testing.T) {
	app := newBrowserApp(t, appOptions{})
	app.repo.expenses = []domain.Expense{
		{
			ID: "exp-1", Name: "新幹線", Price: 3000, Currency: domain.CurrencyTWD,
			Category: domain.CategoryTransport, Method: domain.PaymentMethodCreditCard, PaidByID: "8",
			ShoppedAt: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			ID: "exp-2", Name: "抹茶冰淇淋", Price: 200, Currency: domain.CurrencyTWD,
			Category: domain.CategoryFood, Method: domain.PaymentMethodIcCard, PaidByID: "9",
			ShoppedAt: time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC),
		},
	}
	app.open()
	app.waitReady()

	app.click("#nav-stats")
	app.waitFor("the statistics", app.visible(`button[data-list-method="credit_card"]`))
	app.click(`button[data-list-method="credit_card"]`)
	app.waitFor("the list filtered by method", `document.getElementById("list-content")?.innerText.includes("新幹線")`)
	assert.Equal(t, "credit_card", app.text(`document.getElementById("list-method").value`))
	assert.NotContains(t, app.text(`document.getElementById("list-content").innerText`), "抹茶冰淇淋")

	app.click("#nav-stats")
	app.waitFor("the statistics", app.visible(`button[data-list-payer="9"]`))
	app.click(`button[data-list-payer="9"]`)
	app.waitFor("the list filtered by payer", `document.getElementById("list-content")?.innerText.includes("抹茶冰淇淋")`)
	assert.Equal(t, "9", app.text(`document.getElementById("list-payer").value`))
	assert.NotContains(t, app.text(`document.getElementById("list-content").innerText`), "新幹線")

	app.click("#nav-stats")
	app.waitFor("the statistics", app.visible(`button[data-list-date="2026-10-01"]`))
	app.click(`button[data-list-date="2026-10-01"]`)
	app.waitFor("the list filtered by date", `document.getElementById("list-content")?.innerText.includes("新幹線")`)
	assert.Equal(t, "2026-10-01", app.text(`document.getElementById("list-date").value`))
	assert.NotContains(t, app.text(`document.getElementById("list-content").innerText`), "抹茶冰淇淋")

	app.requireNoProblems()
}
