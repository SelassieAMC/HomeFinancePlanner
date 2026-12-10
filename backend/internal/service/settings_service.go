package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"home-finance-planner/backend/internal/crypto"
	"home-finance-planner/backend/internal/domain"
)

// SettingsStore is the persistence contract for app settings.
type SettingsStore interface {
	Get(ctx context.Context, key string) (string, error)
	Put(ctx context.Context, key, value string) error
}

const settingsKeyAIProviders = "ai_providers"

// settingsKeyBaseCurrency stores the user's display/base currency code.
const settingsKeyBaseCurrency = "base_currency"

// settingsKeyRegion stores the household region (city or city + postal code)
// the daily-offers job scopes its store discovery to. Empty = off (fall back
// to the app's stores).
const settingsKeyRegion = "region"

// settingsKeyOfferLastRun / settingsKeyOfferLastError store the daily-offers
// job's run marker: the RFC3339 timestamp of the last successful refresh and
// the last failure message (empty = last run succeeded).
const (
	settingsKeyOfferLastRun   = "offer_last_run"
	settingsKeyOfferLastError = "offer_last_error"
)

// settingsKeyFlyerURL stores the Adapter B flyer PDF URL (the de-risk gate:
// ONE store). Empty = off — the daily run only does the web-search pull.
const settingsKeyFlyerURL = "flyer_url"

// settingsKeyOfferFlyerError stores the Adapter B (flyer) pipeline's last
// failure. It is separate from settingsKeyOfferLastError so a fragile flyer
// read never marks the proven web-search pull as failed.
const settingsKeyOfferFlyerError = "offer_flyer_error"

// DefaultBaseCurrency is the base currency when the user has not set one.
const DefaultBaseCurrency = "USD"

// SecretBox is the abstraction services use to encrypt/decrypt secrets.
type SecretBox interface {
	EncryptString(plaintext string) (string, error)
	DecryptString(encoded string) (string, error)
}

// ProviderTester abstracts AI connectivity checks (implemented by extractor).
type ProviderTester interface {
	TestConnection(ctx context.Context, provider domain.AIProvider) error
}

// SettingsService manages AI connector configuration. API keys are encrypted
// at rest and masked in every API-facing response.
type SettingsService struct {
	settings SettingsStore
	box      SecretBox
	tester   ProviderTester
}

func NewSettingsService(settings SettingsStore, box SecretBox, tester ProviderTester) *SettingsService {
	return &SettingsService{settings: settings, box: box, tester: tester}
}

// ListAIProviders returns configured providers with masked API keys. The
// default flag is normalized in memory so legacy stored lists (saved before
// is_default existed) already show a default without waiting for a save.
func (s *SettingsService) ListAIProviders(ctx context.Context) ([]domain.AIProvider, error) {
	stored, err := s.storedProviders(ctx)
	if err != nil {
		return nil, err
	}
	normalizePurposeDefaults(stored)

	out := make([]domain.AIProvider, 0, len(stored))
	for _, p := range stored {
		masked := p
		if key, err := s.box.DecryptString(p.APIKey); err == nil {
			masked.APIKey = crypto.MaskKey(key)
		} else {
			masked.APIKey = "••••" // decrypt failed; hide entirely
		}
		out = append(out, masked)
	}
	return out, nil
}

// ProviderInput is what the UI sends when saving provider configuration.
type ProviderInput struct {
	ID               string
	Type             domain.AIProviderType
	BaseURL          string
	APIKey           string // plaintext from the user; empty = keep stored key
	Model            string
	DefaultForBills  bool
	DefaultForSearch bool
}

// SaveAIProviders persists the provider list, encrypting API keys. An empty
// APIKey in the input means "keep the previously stored key". IDs are fully
// independent per connector: an empty ID always generates a fresh one that
// cannot collide with a stored connector (so a new connector never inherits
// another one's stored key or config), and duplicate IDs within a request are
// rejected. At most one connector ends up flagged for each purpose default
// (bill reads, web search); a purpose without a flag falls back to any
// configured connector.
func (s *SettingsService) SaveAIProviders(ctx context.Context, inputs []ProviderInput) ([]domain.AIProvider, error) {
	stored, err := s.storedProviders(ctx)
	if err != nil {
		return nil, err
	}
	storedByKey := make(map[string]domain.AIProvider, len(stored))
	maxN := 0
	for _, p := range stored {
		storedByKey[p.ID] = p
		if n, ok := providerNumber(p.ID); ok && n > maxN {
			maxN = n
		}
	}

	used := make(map[string]bool, len(stored)+len(inputs))
	out := make([]domain.AIProvider, 0, len(inputs))
	for _, in := range inputs {
		id := strings.TrimSpace(in.ID)
		if id == "" {
			// Generate past every stored and already-assigned id so a new
			// connector can never merge into an existing one.
			maxN++
			id = fmt.Sprintf("provider-%d", maxN)
		}
		if used[id] {
			return nil, validationError("duplicate provider id %q", id)
		}
		used[id] = true

		if err := s.validateProvider(in, storedByKey[id]); err != nil {
			return nil, err
		}

		apiKey := storedByKey[id].APIKey // keep existing by default
		if strings.TrimSpace(in.APIKey) != "" {
			enc, err := s.box.EncryptString(strings.TrimSpace(in.APIKey))
			if err != nil {
				return nil, fmt.Errorf("encrypt api key: %w", err)
			}
			apiKey = enc
		}

		out = append(out, domain.AIProvider{
			ID:               id,
			Type:             in.Type,
			BaseURL:          strings.TrimSpace(in.BaseURL),
			APIKey:           apiKey,
			Model:            strings.TrimSpace(in.Model),
			DefaultForBills:  in.DefaultForBills,
			DefaultForSearch: in.DefaultForSearch,
		})
	}
	normalizePurposeDefaults(out)

	if err := s.persistProviders(ctx, out); err != nil {
		return nil, err
	}

	masked := make([]domain.AIProvider, 0, len(out))
	for _, p := range out {
		maskedP := p
		if key, err := s.box.DecryptString(p.APIKey); err == nil {
			maskedP.APIKey = crypto.MaskKey(key)
		}
		masked = append(masked, maskedP)
	}
	return masked, nil
}

// GetProvider returns the provider with its decrypted API key. Internal use
// only (extraction); never exposed through the API.
func (s *SettingsService) GetProvider(ctx context.Context, id string) (domain.AIProvider, error) {
	stored, err := s.storedProviders(ctx)
	if err != nil {
		return domain.AIProvider{}, err
	}
	for _, p := range stored {
		if p.ID == id {
			if key, err := s.box.DecryptString(p.APIKey); err == nil {
				p.APIKey = key
			}
			return p, nil
		}
	}
	return domain.AIProvider{}, fmt.Errorf("%w: provider %q", domain.ErrNotFound, id)
}

// DefaultBillProvider returns the connector flagged as the default for bill
// reads, falling back to any configured connector (first in list order) when
// no connector carries the flag. Used when a scan does not pin a provider.
func (s *SettingsService) DefaultBillProvider(ctx context.Context) (domain.AIProvider, error) {
	return s.defaultProviderFor(ctx, func(p domain.AIProvider) bool { return p.DefaultForBills })
}

// DefaultSearchProvider returns the connector flagged as the default for web
// (offer) searches, with the same fallback rule as DefaultBillProvider.
func (s *SettingsService) DefaultSearchProvider(ctx context.Context) (domain.AIProvider, error) {
	return s.defaultProviderFor(ctx, func(p domain.AIProvider) bool { return p.DefaultForSearch })
}

func (s *SettingsService) defaultProviderFor(ctx context.Context, flagged func(domain.AIProvider) bool) (domain.AIProvider, error) {
	stored, err := s.storedProviders(ctx)
	if err != nil {
		return domain.AIProvider{}, err
	}
	if len(stored) == 0 {
		return domain.AIProvider{}, fmt.Errorf("%w: no AI provider configured", domain.ErrNotFound)
	}
	for _, p := range stored {
		if flagged(p) {
			return s.GetProvider(ctx, p.ID)
		}
	}
	return s.GetProvider(ctx, stored[0].ID)
}

// TestProvider runs a lightweight connectivity check against the provider.
func (s *SettingsService) TestProvider(ctx context.Context, id string) error {
	p, err := s.GetProvider(ctx, id)
	if err != nil {
		return err
	}
	return s.tester.TestConnection(ctx, p)
}

func (s *SettingsService) validateProvider(in ProviderInput, stored domain.AIProvider) error {
	if !in.Type.Valid() {
		return validationError("type %q must be one of ollama, ollama_web_search, openai, gemini, anthropic, openai_compatible", in.Type)
	}
	if strings.TrimSpace(in.Model) == "" {
		return validationError("model is required")
	}
	// Plain Ollama is local and needs no key; every other family — including
	// ollama_web_search, whose web tools call ollama.com — needs one (either
	// newly supplied or already stored).
	if in.Type != domain.AIProviderOllama &&
		strings.TrimSpace(in.APIKey) == "" && stored.APIKey == "" {
		return validationError("api_key is required for %s providers", in.Type)
	}
	return nil
}

// BaseCurrency returns the user's display/base currency — the currency all
// aggregated totals are converted into. Falls back to DefaultBaseCurrency
// when unset; a corrupt stored value is treated as unset.
func (s *SettingsService) BaseCurrency(ctx context.Context) (string, error) {
	raw, err := s.settings.Get(ctx, settingsKeyBaseCurrency)
	if errors.Is(err, domain.ErrNotFound) {
		return DefaultBaseCurrency, nil
	}
	if err != nil {
		return "", err
	}
	cur, err := normalizeCurrency(raw)
	if err != nil {
		return DefaultBaseCurrency, nil
	}
	return cur, nil
}

// SaveBaseCurrency validates and persists the display/base currency.
func (s *SettingsService) SaveBaseCurrency(ctx context.Context, currency string) (string, error) {
	cur, err := normalizeCurrency(currency)
	if err != nil {
		return "", err
	}
	if err := s.settings.Put(ctx, settingsKeyBaseCurrency, cur); err != nil {
		return "", fmt.Errorf("save base currency: %w", err)
	}
	return cur, nil
}

// Region returns the household region the daily-offers job scopes store
// discovery to (city, or city + postal code). Empty means "not set" — the job
// falls back to the app's stores. A missing key is not an error.
func (s *SettingsService) Region(ctx context.Context) (string, error) {
	raw, err := s.settings.Get(ctx, settingsKeyRegion)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(raw), nil
}

// SaveRegion persists (or clears, when empty) the household region.
func (s *SettingsService) SaveRegion(ctx context.Context, region string) (string, error) {
	region = strings.TrimSpace(region)
	if len(region) > 100 {
		return "", validationError("region must be at most 100 characters")
	}
	if err := s.settings.Put(ctx, settingsKeyRegion, region); err != nil {
		return "", fmt.Errorf("save region: %w", err)
	}
	return region, nil
}

// FlyerURL returns the Adapter B flyer PDF URL (the de-risk gate: one store).
// Empty means "off" — the daily run only does the web-search pull. A missing
// key is not an error.
func (s *SettingsService) FlyerURL(ctx context.Context) (string, error) {
	raw, err := s.settings.Get(ctx, settingsKeyFlyerURL)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(raw), nil
}

// SaveFlyerURL persists (or clears, when empty) the Adapter B flyer URL.
func (s *SettingsService) SaveFlyerURL(ctx context.Context, url string) (string, error) {
	url = strings.TrimSpace(url)
	if len(url) > 500 {
		return "", validationError("flyer URL must be at most 500 characters")
	}
	if err := s.settings.Put(ctx, settingsKeyFlyerURL, url); err != nil {
		return "", fmt.Errorf("save flyer URL: %w", err)
	}
	return url, nil
}

// OfferRunState returns the daily-offers run marker (last success + last
// failure, plus the Adapter B flyer pipeline's own failure). Missing keys read
// as empty — never an error.
func (s *SettingsService) OfferRunState(ctx context.Context) (domain.OfferRunState, error) {
	lastRun, err := s.settings.Get(ctx, settingsKeyOfferLastRun)
	if errors.Is(err, domain.ErrNotFound) {
		lastRun = ""
	} else if err != nil {
		return domain.OfferRunState{}, err
	}
	lastError, err := s.settings.Get(ctx, settingsKeyOfferLastError)
	if errors.Is(err, domain.ErrNotFound) {
		lastError = ""
	} else if err != nil {
		return domain.OfferRunState{}, err
	}
	flyerError, err := s.settings.Get(ctx, settingsKeyOfferFlyerError)
	if errors.Is(err, domain.ErrNotFound) {
		flyerError = ""
	} else if err != nil {
		return domain.OfferRunState{}, err
	}
	return domain.OfferRunState{LastRun: lastRun, LastError: lastError, FlyerError: flyerError}, nil
}

// MarkOfferRunSuccess records a successful daily pull: the timestamp plus a
// cleared error.
func (s *SettingsService) MarkOfferRunSuccess(ctx context.Context, when time.Time) error {
	if err := s.settings.Put(ctx, settingsKeyOfferLastRun, when.UTC().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("save offer last run: %w", err)
	}
	return s.settings.Put(ctx, settingsKeyOfferLastError, "")
}

// MarkOfferRunFailure records the last failure message, leaving the previous
// success timestamp untouched (the UI still shows when the snapshot is from).
func (s *SettingsService) MarkOfferRunFailure(ctx context.Context, msg string) error {
	return s.settings.Put(ctx, settingsKeyOfferLastError, msg)
}

// MarkFlyerRunSuccess clears the Adapter B (flyer) failure marker — a flyer
// read that fetched and read the PDF without error.
func (s *SettingsService) MarkFlyerRunSuccess(ctx context.Context) error {
	return s.settings.Put(ctx, settingsKeyOfferFlyerError, "")
}

// MarkFlyerRunFailure records the Adapter B (flyer) pipeline's last failure.
// It is separate from the web-search marker so a fragile flyer read never
// marks the proven pull as failed.
func (s *SettingsService) MarkFlyerRunFailure(ctx context.Context, msg string) error {
	return s.settings.Put(ctx, settingsKeyOfferFlyerError, msg)
}

func (s *SettingsService) storedProviders(ctx context.Context) ([]domain.AIProvider, error) {
	raw, err := s.settings.Get(ctx, settingsKeyAIProviders)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeStoredProviders(raw)
}

func (s *SettingsService) persistProviders(ctx context.Context, providers []domain.AIProvider) error {
	raw, err := json.Marshal(providers)
	if err != nil {
		return fmt.Errorf("encode providers: %w", err)
	}
	return s.settings.Put(ctx, settingsKeyAIProviders, string(raw))
}

func decodeStoredProviders(raw string) ([]domain.AIProvider, error) {
	// Legacy stored lists carried a single is_default flag used for both
	// purposes; map it onto both purpose defaults until the next save, which
	// persists the new field names.
	var legacy []struct {
		domain.AIProvider
		IsDefault bool `json:"is_default"`
	}
	if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
		return nil, fmt.Errorf("decode stored providers: %w", err)
	}
	stored := make([]domain.AIProvider, 0, len(legacy))
	for _, p := range legacy {
		if p.IsDefault && !p.DefaultForBills && !p.DefaultForSearch {
			p.DefaultForBills = true
			p.DefaultForSearch = true
		}
		stored = append(stored, p.AIProvider)
	}
	return stored, nil
}

// normalizePurposeDefaults enforces the per-purpose invariant in place: for
// each purpose flag, the first flagged provider in list order wins and later
// duplicates are cleared. No flag is ever added: a purpose without any flagged
// connector falls back to any configured connector at resolution time.
// Deterministic so the read path and the write path agree even for legacy
// stored lists.
func normalizePurposeDefaults(providers []domain.AIProvider) {
	bills, search := false, false
	for i := range providers {
		if providers[i].DefaultForBills {
			if bills {
				providers[i].DefaultForBills = false
			} else {
				bills = true
			}
		}
		if providers[i].DefaultForSearch {
			if search {
				providers[i].DefaultForSearch = false
			} else {
				search = true
			}
		}
	}
}

// providerNumber extracts the numeric suffix of a generated "provider-N" id.
func providerNumber(id string) (int, bool) {
	rest, ok := strings.CutPrefix(id, "provider-")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
