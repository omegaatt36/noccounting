package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/omegaatt36/noccounting/domain"
	"github.com/omegaatt36/noccounting/internal/service/expense"
	"github.com/omegaatt36/noccounting/internal/util/imageutil"
)

type Analyzer struct {
	httpClient *http.Client
	baseURL    string
	apiKey     string
	model      string
	retryBase  time.Duration
	// reasoningEffort is sent when set: only some models take it, and an endpoint may refuse the whole request otherwise.
	reasoningEffort string
}

var _ expense.ReceiptAnalyzer = (*Analyzer)(nil)

func NewAnalyzer(baseURL, apiKey, model string) *Analyzer {
	return &Analyzer{
		httpClient: &http.Client{Timeout: 180 * time.Second},
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     apiKey,
		model:      model,
		retryBase:  time.Second,
	}
}

// A receipt is long and narrow, so it is the shorter side that decides whether
// its text can be read.
const (
	receiptShortEdge = 1280
	receiptLongEdge  = 4096
)

const systemPrompt = `You are a receipt OCR parser.
Your ONLY job is to read the receipt image and output a single JSON object.
Do NOT think step by step. Do NOT explain. Do NOT output markdown code blocks.
Output raw, valid JSON and nothing else.`

func (a *Analyzer) WithReasoningEffort(effort string) *Analyzer {
	a.reasoningEffort = effort
	return a
}

const receiptPromptTemplate = `Analyze this receipt image. Extract all items with their prices, categories, payment method, and Traditional Chinese translations.

Respond ONLY with valid JSON in this exact format:
{
  "summary": "店名或簡短描述",
  "category": "food",
  "payment_method": "cash",
  "items": [
    {"name": "ラーメン", "name_zh": "拉麵", "price": 1200, "category": "food"}
  ],
  "currency": "JPY",
  "total": 1200,
  "date": "2026-04-03"
}

Rules:
- "summary" should be a short, readable name for the receipt (e.g. "松屋 午餐", "全家便利商店", "唐吉訶德 伴手禮"). Use the store name if visible, otherwise describe the main purchase.
- "category" is the overall primary category for this expense, must be exactly one of: %s. Use "groceries" for food bought to take away from a supermarket or convenience store, "food" for meals and drinks consumed out, "shopping" for goods and souvenirs, and "other" when nothing fits.
- "payment_method" must be exactly one of: cash, credit_card, ic_card, e_pay. If the receipt indicates credit card (クレジット, VISA, Master, etc.), use "credit_card". If IC card (Suica, PASMO, ICOCA, etc.), use "ic_card". If QR/barcode (PayPay, LINE Pay, etc.), use "e_pay". If cash (現金) or unspecified, default to "cash".
- "name" is the item name as it appears on the receipt (original language).
- "name_zh" is the Traditional Chinese (正體中文) translation of the item name. If the item name is already in Chinese, set "name_zh" to "".
- Each item's "category" must be exactly one of: %s.
- Currency must be either "TWD" or "JPY".
- Price must be a positive integer with no decimals.
- "date" is the purchase date printed on the receipt, as YYYY-MM-DD in the Gregorian calendar. Convert an era year: 令和 N is 2018+N, 平成 N is 1988+N, and 民國 N (Taiwan) is 1911+N. If no date is printed, or it cannot be read, use "".
- Do NOT include discount items, tax adjustments, service fees, or set-deal breakdowns (e.g. セット値引き, discount, tax, etc.). Only list the actual goods or services purchased.
- When a receipt shows a set meal with sub-items and discounts, list the set as a single item with its final set price, or list only the main items with their final prices after discount. Do NOT include negative prices.`

var receiptPrompt = fmt.Sprintf(receiptPromptTemplate, strings.Join(domain.CategoryNames(), ", "), strings.Join(domain.CategoryNames(), ", "))

func (a *Analyzer) Analyze(ctx context.Context, imageData []byte) (*domain.ReceiptAnalysis, error) {
	resized, err := imageutil.ResizeAndCompress(imageData, receiptShortEdge, receiptLongEdge, 85)
	contentType := "image/jpeg"
	if err != nil {
		// A format Go cannot decode, such as an iPhone's HEIC sent as a file, or a
		// photo too large to decode here goes as it is, labelled as what it is: a
		// vision model that reads it (Gemini reads HEIC) would be misled by a JPEG label.
		contentType = imageutil.ContentType(imageData)
		slog.WarnContext(ctx, "Failed to resize image, using original", "error", err, "content_type", contentType)
		resized = imageData
	}
	body, err := a.requestBody(contentType, resized)
	if err != nil {
		return nil, fmt.Errorf("failed to build the request: %w", err)
	}
	slog.DebugContext(ctx, "Prepared image for LLM", "original_bytes", len(imageData), "resized_bytes", len(resized))

	const maxRetries = 2
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			sleepDuration := a.retryBase << attempt
			slog.InfoContext(ctx, "Retrying LLM request", "attempt", attempt, "sleep", sleepDuration)
			select {
			case <-time.After(sleepDuration):
			case <-ctx.Done():
				return nil, fmt.Errorf("context cancelled during retry backoff: %w", ctx.Err())
			}
		}

		analysis, err := a.doAnalyze(ctx, body)
		if err == nil {
			return analysis, nil
		}
		lastErr = err

		// Asking again cannot fix a request the endpoint refused, or a receipt
		// noccounting cannot account for.
		if errors.As(err, new(permanentError)) {
			return nil, err
		}
	}

	return nil, fmt.Errorf("failed to call LLM API after %d retries: %w", maxRetries, lastErr)
}

type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

var jsonBlockRE = regexp.MustCompile(`(?s)\{.*\}`)

// imagePlaceholder stands for the image while the request around it is encoded.
const imagePlaceholder = "BASE64-IMAGE"

// requestBody writes the image straight into a body of the right size. Left to
// json.Marshal, a 20 MB file sent as it is would be copied into a data URL,
// again into the encoder's growing buffer and once more out of it.
func (a *Analyzer) requestBody(contentType string, image []byte) ([]byte, error) {
	encoded, err := json.Marshal(chatRequest{
		Model: a.model,
		Messages: []message{
			{Role: "system", Content: []contentPart{{Type: "text", Text: systemPrompt}}},
			{
				Role: "user",
				Content: []contentPart{
					{Type: "text", Text: receiptPrompt},
					{Type: "image_url", ImageURL: &imageURL{URL: "data:" + contentType + ";base64," + imagePlaceholder}},
				},
			},
		},
		ResponseFormat:  &responseFormat{Type: "json_object"},
		MaxTokens:       16384,
		Temperature:     new(0.0),
		ReasoningEffort: a.reasoningEffort,
	})
	if err != nil {
		return nil, err
	}

	before, after, _ := bytes.Cut(encoded, []byte(imagePlaceholder))
	body := slices.Grow(bytes.Clone(before), base64.StdEncoding.EncodedLen(len(image))+len(after))
	body = base64.StdEncoding.AppendEncode(body, image)
	return append(body, after...), nil
}

func (a *Analyzer) doAnalyze(ctx context.Context, body []byte) (*domain.ReceiptAnalysis, error) {
	reqID := uuid.New().String()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("X-Request-ID", reqID)

	slog.DebugContext(ctx, "Calling LLM API", "request_id", reqID, "url", a.baseURL+"/chat/completions")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to call LLM API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		err := fmt.Errorf("LLM API error (status %d): %s", resp.StatusCode, string(body))
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			return nil, permanentError{err}
		}
		return nil, err
	}

	var chatResp chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	if len(chatResp.Choices) == 0 {
		return nil, fmt.Errorf("no response from LLM")
	}

	content := chatResp.Choices[0].Message.Content
	var analysis receiptResponse
	parseErr := json.Unmarshal([]byte(content), &analysis)
	if parseErr != nil {
		if block := jsonBlockRE.FindString(content); block != "" {
			analysis = receiptResponse{}
			parseErr = json.Unmarshal([]byte(block), &analysis)
		}
		if parseErr != nil {
			return nil, fmt.Errorf("failed to parse LLM response as receipt data: %w\nRaw Content: %s", parseErr, content)
		}
	}

	return analysis.toDomain()
}

// toDomain: the model is free text, so an unknown category or method falls back and an unsupported currency is refused.
func (r receiptResponse) toDomain() (*domain.ReceiptAnalysis, error) {
	currency, err := parseCurrency(r.Currency)
	if err != nil {
		return nil, permanentError{err}
	}

	items := make([]domain.ReceiptItem, 0, len(r.Items))
	for _, item := range r.Items {
		items = append(items, domain.ReceiptItem{
			Name:     item.Name,
			NameZH:   item.NameZH,
			Price:    linePrice(item.Price),
			Category: parseCategory(item.Category),
		})
	}

	category := parseCategory(r.Category)
	if !category.IsValid() {
		if len(items) > 0 && items[0].Category.IsValid() {
			category = items[0].Category
		} else {
			category = domain.CategoryFood
		}
	}

	paymentMethod, err := domain.ParsePaymentMethod(slug(r.PaymentMethod))
	if err != nil {
		paymentMethod = domain.PaymentMethodCash
	}

	analysis := &domain.ReceiptAnalysis{
		Summary:       r.Summary,
		Items:         items,
		Currency:      currency,
		Total:         amount(r.Total),
		Category:      category,
		PaymentMethod: paymentMethod,
		Date:          receiptDate(r.Date),
	}
	// A total the model left out is the sum of its lines, the closest reading of
	// what was paid; one it did give is kept even when the lines disagree.
	if analysis.Total == 0 {
		analysis.Total = analysis.ItemsTotal()
	}
	return analysis, nil
}

// receiptDate is the day the model read, or zero for an answer that is not a
// day: whether the day is a plausible one is the caller's to judge.
func receiptDate(raw string) time.Time {
	day, err := time.Parse(time.DateOnly, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}
	}
	return day
}

func slug(raw string) string {
	return strings.NewReplacer(" ", "_", "-", "_").Replace(strings.ToLower(strings.TrimSpace(raw)))
}

func parseCategory(raw string) domain.Category {
	category, err := domain.ParseCategory(slug(raw))
	if err != nil {
		return ""
	}
	return category
}

var currencyAliases = map[string]domain.Currency{
	"NTD": domain.CurrencyTWD,
	"NT$": domain.CurrencyTWD,
	"YEN": domain.CurrencyJPY,
	"円":   domain.CurrencyJPY,
}

func parseCurrency(raw string) (domain.Currency, error) {
	spelled := strings.ToUpper(strings.TrimSpace(raw))
	if alias, ok := currencyAliases[spelled]; ok {
		return alias, nil
	}
	currency, err := domain.ParseCurrency(spelled)
	if err != nil {
		return "", fmt.Errorf("%w: the receipt is in %q", domain.ErrUnsupportedCurrency, raw)
	}
	return currency, nil
}

// maxAmount keeps a nonsense total from overflowing the conversion.
const maxAmount = 1e12

// amount is a whole number of currency units, or zero for what is not one: the
// model may write 1280.0 where a whole number was asked for.
func amount(raw float64) uint64 {
	if raw <= 0 || raw > maxAmount {
		return 0
	}
	return uint64(math.Round(raw))
}

// linePrice is a line's price in whole currency units, negative for a discount,
// or zero for what is not one.
func linePrice(raw float64) int64 {
	if raw < 0 {
		return -int64(amount(-raw))
	}
	return int64(amount(raw))
}

type receiptResponse struct {
	Summary       string                `json:"summary"`
	Category      string                `json:"category"`
	PaymentMethod string                `json:"payment_method"`
	Items         []receiptItemResponse `json:"items"`
	Currency      string                `json:"currency"`
	Total         float64               `json:"total"`
	Date          string                `json:"date"`
}

type receiptItemResponse struct {
	Name     string  `json:"name"`
	NameZH   string  `json:"name_zh"`
	Price    float64 `json:"price"`
	Category string  `json:"category"`
}

type chatRequest struct {
	Model           string          `json:"model"`
	Messages        []message       `json:"messages"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
	ResponseFormat  *responseFormat `json:"response_format,omitempty"`
	Temperature     *float64        `json:"temperature,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
}

type responseFormat struct {
	Type string `json:"type"`
}

type message struct {
	Role    string        `json:"role"`
	Content []contentPart `json:"content"`
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type chatResponse struct {
	Choices []choice `json:"choices"`
}

type choice struct {
	Message choiceMessage `json:"message"`
}

type choiceMessage struct {
	Content string `json:"content"`
}
