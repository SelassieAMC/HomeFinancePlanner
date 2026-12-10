// Package extractor converts receipt images into structured bill data using
// configured AI vision connectors. One connector family per provider type.
package extractor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"home-finance-planner/backend/internal/domain"
)

// Extractor runs bill extraction against an AI connector.
type Extractor struct {
	client *http.Client
	// numCtx overrides the Ollama context window (num_ctx). 0 = model default.
	// The default window (2048/4096) is consumed by the prompt, the image
	// tokens AND a long receipt's JSON output at once — small receipts fit,
	// big ones truncate mid-JSON.
	numCtx int
}

// New builds an Extractor whose outbound calls honor the given timeout.
func New(timeout time.Duration, numCtx ...int) *Extractor {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	e := &Extractor{client: &http.Client{Timeout: timeout}}
	if len(numCtx) > 0 {
		e.numCtx = numCtx[0]
	}
	return e
}

// chatOptions builds the sampling options shared by the Ollama chat calls.
// numCtx > 0 overrides the model's context window (options.num_ctx).
func (e *Extractor) chatOptions() map[string]any {
	options := map[string]any{"temperature": 0}
	if e.numCtx > 0 {
		options["num_ctx"] = e.numCtx
	}
	return options
}

// visionDiscipline is appended to every bill-read prompt in code — not part
// of the managed ai_prompts row — so the behavior rules apply whatever the
// user customized there. Two problems it fixes, both observed in real reads:
//
//   - reasoning vision models fall into an endless deliberation loop on
//     hard-to-read receipts, narrating and re-checking character by
//     character until the output window fills (Ollama done_reason "length")
//     and no JSON is ever written;
//   - receipts (Lidl/German ones in particular) print discount *markers* as
//     their own lines ("Preisvorteil", "Rabattaktion") — those are
//     annotations of the price-reduced line, not purchases, and counting
//     them as items inflates both the item list and the total.
const visionDiscipline = `

OUTPUT DISCIPLINE — read once, decide once. Do NOT narrate your work, do NOT reason about or deliberate over the receipt, do NOT recheck or second-guess anything. Read the receipt, then immediately write the final JSON with your single best interpretation of every field and character — an uncertain character is written as your best guess, never investigated. Output ONLY the JSON object, nothing before or after it.

DISCOUNT MARKERS — a line that only announces a saving (e.g. "Preisvorteil", "Rabattaktion", "Rabatt", "you save X", "% off") is NOT an item. Attach the saving as the "discount" of the price-reduced item line it belongs to; never list the marker itself as an item.`

// Extract sends the receipt's files to the provider with the given prompt and
// returns the normalized draft. One file is a classic single-photo receipt;
// several files are the parts of one long receipt — the prompt tells the model
// to merge them. The prompt is resolved by the service layer (managed
// ai_prompts row or the built-in default); this package is transport only.
func (e *Extractor) Extract(ctx context.Context, files []domain.ReceiptFile, provider domain.AIProvider, prompt string) (domain.BillDraft, error) {
	if len(files) == 0 {
		return domain.BillDraft{}, fmt.Errorf("no receipt files given")
	}
	raw, err := e.extractRawText(ctx, files, provider, prompt)
	if err != nil {
		return domain.BillDraft{}, err
	}
	draft, err := ParseBillJSON(raw)
	if err != nil {
		return domain.BillDraft{}, fmt.Errorf("provider %s (%s) returned unreadable output: %w", provider.ID, provider.Type, err)
	}
	return draft, nil
}

// ExtractFlyer reads one store flyer's pages (already converted to images by
// imageproc) with a vision connector and returns the advertised offers. The
// result reuses the daily-offers shape, so the offer service attributes flyer
// offers to the catalogue with the same matching as the web-search adapter.
// The prompt is the managed flyer_extraction row, resolved by the service.
func (e *Extractor) ExtractFlyer(ctx context.Context, files []domain.ReceiptFile, provider domain.AIProvider, prompt string) (domain.DailyOffersResult, error) {
	if len(files) == 0 {
		return domain.DailyOffersResult{}, fmt.Errorf("no flyer pages given")
	}
	raw, err := e.extractRawText(ctx, files, provider, prompt)
	if err != nil {
		return domain.DailyOffersResult{}, err
	}
	res, err := ParseDailyOffersJSON(raw)
	if err != nil {
		return domain.DailyOffersResult{}, fmt.Errorf("provider %s (%s) returned unreadable output: %w", provider.ID, provider.Type, err)
	}
	return res, nil
}

// extractRawText is the shared vision transport: the per-file support gate,
// the context-deadline timer alignment, the output-discipline suffix and the
// per-provider dispatch. Callers parse the raw text into their own shape.
func (e *Extractor) extractRawText(ctx context.Context, files []domain.ReceiptFile, provider domain.AIProvider, prompt string) (string, error) {
	for i, f := range files {
		if err := checkFileTypeSupport(provider, f.MimeType); err != nil {
			return "", fmt.Errorf("file %d of %d: %w", i+1, len(files), err)
		}
	}

	// The request context carries the attempt's budget (the scan worker
	// retries a timeout with a escalated budget — LLM_TIMEOUT ×2, ×4). The
	// client's total-request timer is baked in at LLM_TIMEOUT, so a widened
	// context alone would still kill the retry: align the timer with the
	// context deadline instead. Call sites without a deadline keep the
	// unmodified client.
	if deadline, ok := ctx.Deadline(); ok && e.client.Timeout > 0 {
		if budget := time.Until(deadline); budget > e.client.Timeout {
			client := *e.client
			client.Timeout = budget
			local := *e
			local.client = &client
			e = &local
		}
	}

	prompt += visionDiscipline

	var raw string
	var err error
	switch provider.Type {
	case domain.AIProviderOllama, domain.AIProviderOllamaWebSearch:
		raw, err = e.ollamaChat(ctx, provider, files, prompt)
	case domain.AIProviderOpenAI, domain.AIProviderOpenAICompatible:
		raw, err = e.openAIChat(ctx, provider, files, prompt)
	case domain.AIProviderGemini:
		raw, err = e.geminiGenerate(ctx, provider, files, prompt)
	case domain.AIProviderAnthropic:
		raw, err = e.anthropicMessages(ctx, provider, files, prompt)
	default:
		err = fmt.Errorf("unsupported provider type %q", provider.Type)
	}
	if err != nil {
		return "", fmt.Errorf("extract via %s: %w", provider.Type, err)
	}
	return raw, nil
}

// maxFlyerBytes bounds one flyer PDF download (a weekly flyer is rarely over
// 30 MB; anything larger is a misconfigured URL or a non-PDF payload).
const maxFlyerBytes = 30 << 20

// FetchFlyer downloads one flyer PDF and returns its bytes. The URL is
// user-supplied (the de-risk-gated Adapter B: one store, validated end-to-end
// before any multi-store URL discovery), so the only guards are the size cap
// and the PDF magic bytes — a non-PDF or an oversize response is an error,
// never a silent partial read.
func (e *Extractor) FetchFlyer(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build flyer request: %w", err)
	}
	req.Header.Set("User-Agent", "home-finance-planner/1.0")
	res, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch flyer: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("flyer fetch returned status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxFlyerBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read flyer: %w", err)
	}
	if len(body) > maxFlyerBytes {
		return nil, fmt.Errorf("flyer is larger than %d MB", maxFlyerBytes>>20)
	}
	if !isPDF(body) {
		return nil, fmt.Errorf("flyer URL did not return a PDF")
	}
	return body, nil
}

// isPDF reports whether the bytes start with the PDF magic header.
func isPDF(data []byte) bool {
	return len(data) >= 5 && string(data[:5]) == "%PDF-"
}

// TestConnection verifies a provider is reachable and authorized with a
// cheap metadata request (no image, no generation).
func (e *Extractor) TestConnection(ctx context.Context, provider domain.AIProvider) error {
	base := strings.TrimRight(defaultBaseURL(provider.Type), "/")
	if provider.BaseURL != "" {
		base = strings.TrimRight(provider.BaseURL, "/")
	}
	auth := func(req *http.Request) {}

	var url string
	switch provider.Type {
	case domain.AIProviderOllama:
		url = base + "/api/tags"
	case domain.AIProviderOllamaWebSearch:
		// Two checks: the chat endpoint must answer, and — the point of this
		// connector family — the ollama.com key must be accepted for search.
		if err := e.testOllamaChat(ctx, base, provider); err != nil {
			return err
		}
		return e.testOllamaWebSearch(ctx, provider)
	case domain.AIProviderOpenAI, domain.AIProviderOpenAICompatible:
		url = base + "/models"
		auth = func(req *http.Request) { req.Header.Set("Authorization", "Bearer "+provider.APIKey) }
	case domain.AIProviderGemini:
		url = base + "/models?key=" + provider.APIKey
	case domain.AIProviderAnthropic:
		url = base + "/models"
		auth = func(req *http.Request) {
			req.Header.Set("x-api-key", provider.APIKey)
			req.Header.Set("anthropic-version", anthropicVersion)
		}
	default:
		return fmt.Errorf("unsupported provider type %q", provider.Type)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	auth(req)

	res, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("connection failed: %w", err)
	}
	defer res.Body.Close()

	if res.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("provider returned status %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// --- shared HTTP helpers -----------------------------------------------------

// checkFileTypeSupport verifies the provider family can read the uploaded
// file type before an API call is wasted. PDF receipts are supported by
// Gemini and Anthropic (document block); HEIC/HEIF photos by Gemini only.
// With server-side conversion (internal/imageproc) in front of this pipeline
// the gate is effectively legacy-only: rows written after that change are
// image/jpeg, so it stays for the pre-conversion files already on disk (and
// for stored PDFs that pass through unconverted, e.g. vector-only pages).
// The error names the configured model so the message is actionable.
func checkFileTypeSupport(provider domain.AIProvider, mimeType string) error {
	switch mimeType {
	case "application/pdf":
		switch provider.Type {
		case domain.AIProviderGemini, domain.AIProviderAnthropic:
			return nil
		default:
			return fmt.Errorf("the configured model %q (type %s) cannot read PDF receipts — convert the receipt to a photo (JPEG/PNG), or configure a Gemini or Anthropic connector", provider.Model, provider.Type)
		}
	case "image/heic", "image/heif":
		if provider.Type != domain.AIProviderGemini {
			return fmt.Errorf("the configured model %q (type %s) does not support HEIC/HEIF photos — convert the photo to JPEG before uploading, or configure a Gemini connector which reads iPhone photos directly", provider.Model, provider.Type)
		}
		return nil
	default:
		return nil
	}
}

func (e *Extractor) postJSON(ctx context.Context, url string, headers map[string]string, payload, dest any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	res, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("provider returned status %d: %s", res.StatusCode, truncate(string(raw), 300))
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func defaultBaseURL(t domain.AIProviderType) string {
	switch t {
	case domain.AIProviderOllama, domain.AIProviderOllamaWebSearch:
		return "http://localhost:11434"
	case domain.AIProviderOpenAI, domain.AIProviderOpenAICompatible:
		return "https://api.openai.com/v1"
	case domain.AIProviderGemini:
		return "https://generativelanguage.googleapis.com/v1beta"
	case domain.AIProviderAnthropic:
		return "https://api.anthropic.com/v1"
	default:
		return ""
	}
}

// baseURL resolves a provider's endpoint, falling back to the family default.
func baseURL(provider domain.AIProvider) string {
	if provider.BaseURL != "" {
		return strings.TrimRight(provider.BaseURL, "/")
	}
	return strings.TrimRight(defaultBaseURL(provider.Type), "/")
}

// defaultHeaders returns auth headers per provider family.
func authHeaders(provider domain.AIProvider) map[string]string {
	switch provider.Type {
	case domain.AIProviderOpenAI, domain.AIProviderOpenAICompatible:
		return map[string]string{"Authorization": "Bearer " + provider.APIKey}
	case domain.AIProviderAnthropic:
		return map[string]string{
			"x-api-key":         provider.APIKey,
			"anthropic-version": anthropicVersion,
		}
	default:
		return nil // gemini uses key-as-query-param, ollama needs none
	}
}
