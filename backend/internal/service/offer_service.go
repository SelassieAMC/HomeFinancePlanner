package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"home-finance-planner/backend/internal/domain"
)

// DailyOffersSearcher abstracts the AI search of the daily-offers job
// (implemented by internal/extractor): one grounded web-search call over a
// batch of watchlist products.
type DailyOffersSearcher interface {
	SearchDailyOffers(ctx context.Context, provider domain.AIProvider, prompt string, log *slog.Logger) (domain.DailyOffersResult, error)
}

// OfferStore is the persistence contract for the daily-offers snapshot and the
// watchlist read (consumer-side; implemented by the offer repository).
type OfferStore interface {
	Replace(ctx context.Context, offers []domain.StoreOffer) error
	List(ctx context.Context, f domain.OfferFilters) ([]domain.StoreOffer, error)
	WatchlistProducts(ctx context.Context, since string, limit int) ([]domain.WatchlistProduct, error)
}

// Daily-offers tuning. The watchlist is the auto top-N most-bought products of
// the trailing window; one AI call carries a batch of at most that many names.
const (
	offerWatchlistLookbackDays = 90
	offerWatchlistLimit        = 20
	offerDailyBatchSize        = 20
	offerDailyTimeoutFactor    = 2
)

// OfferService runs the daily-offers workflow: a periodic pull over the
// watchlist products, matched to the catalogue and stored as a full-replace
// snapshot. It books nothing — advertised prices never touch the ledger or
// purchase-history analytics.
type OfferService struct {
	offers    OfferStore
	products  ProductStore
	mappings  ProductMappingStore
	stores    StoreStore
	providers *SettingsService
	prompts   PromptResolver
	searcher  DailyOffersSearcher
	timeout   time.Duration
	// jobs enqueues the manual "refresh now" pull onto the River queue. nil
	// means the queue is unavailable — a manual refresh is refused (there is
	// deliberately no goroutine fallback for the recurring trigger).
	jobs JobEnqueuer
	log  *slog.Logger
}

func NewOfferService(
	offers OfferStore,
	products ProductStore,
	mappings ProductMappingStore,
	stores StoreStore,
	providers *SettingsService,
	prompts PromptResolver,
	searcher DailyOffersSearcher,
	llmTimeout time.Duration,
	log *slog.Logger,
) *OfferService {
	if llmTimeout <= 0 {
		llmTimeout = 5 * time.Minute
	}
	if log == nil {
		log = slog.Default()
	}
	return &OfferService{
		offers:    offers,
		products:  products,
		mappings:  mappings,
		stores:    stores,
		providers: providers,
		prompts:   prompts,
		searcher:  searcher,
		timeout:   llmTimeout * offerDailyTimeoutFactor,
		log:       log,
	}
}

// SetJobEnqueuer wires the River queue enqueuer (main does this after the job
// manager is built) so the manual "refresh now" endpoint can trigger a pull.
func (s *OfferService) SetJobEnqueuer(j JobEnqueuer) { s.jobs = j }

// Status returns the run marker: when the snapshot was last refreshed and the
// last failure (empty when the last run succeeded).
func (s *OfferService) Status(ctx context.Context) (domain.OfferRunState, error) {
	return s.providers.OfferRunState(ctx)
}

// Refresh enqueues one daily pull (single-flight via River's unique options).
// It returns an error when the queue is unavailable — the recurring trigger
// has no goroutine fallback by design.
func (s *OfferService) Refresh(ctx context.Context) error {
	if s.jobs == nil {
		return errors.New("background jobs are not available — the daily offer pull cannot be triggered")
	}
	return s.jobs.EnqueueDailyOffers(ctx)
}

// List returns the stored snapshot, newest validity window first (the
// repository orders). Match default ("matched") keeps only catalogue-matched
// rows.
func (s *OfferService) List(ctx context.Context, f domain.OfferFilters) ([]domain.StoreOffer, error) {
	if f.Match != "" && f.Match != "matched" && f.Match != "all" {
		return nil, validationError("unknown match %q — want \"matched\" or \"all\"", f.Match)
	}
	return s.offers.List(ctx, f)
}

// RunDaily pulls the current offers for the watchlist and atomically replaces
// the snapshot. today is the server date (YYYY-MM-DD) the window anchors to;
// a failed pull leaves the previous snapshot untouched. An empty watchlist is
// not an error — it replaces the snapshot with "no offers" so stale rows never
// linger after the user's history changed.
func (s *OfferService) RunDaily(ctx context.Context, today string) (err error) {
	// Record the run marker on every outcome (success timestamp + cleared
	// error, or the last failure) so the UI can show staleness. The worker
	// retries failures, so the marker reflects the latest attempt.
	defer func() {
		if err == nil {
			if mErr := s.providers.MarkOfferRunSuccess(ctx, time.Now()); mErr != nil {
				s.log.Warn("record offer run success", "error", mErr)
			}
			return
		}
		if mErr := s.providers.MarkOfferRunFailure(ctx, err.Error()); mErr != nil {
			s.log.Warn("record offer run failure", "error", mErr)
		}
	}()

	watchlist, err := s.offers.WatchlistProducts(ctx, lookbackSince(today), offerWatchlistLimit)
	if err != nil {
		return fmt.Errorf("resolve watchlist: %w", err)
	}
	if len(watchlist) == 0 {
		// No products at all in the catalogue — nothing to watch.
		s.log.Info("daily offers: empty watchlist — clearing snapshot")
		return s.offers.Replace(ctx, nil)
	}

	provider, err := s.providers.DefaultSearchProvider(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return errors.New("no AI provider configured — add a connector and mark it default for web search in Settings")
		}
		return fmt.Errorf("resolve search provider: %w", err)
	}
	head, err := s.resolveDailyHead(ctx)
	if err != nil {
		return err
	}
	region, _ := s.providers.Region(ctx) // empty = not set
	storeNames := s.storeNames(ctx)

	var raw []domain.DailyOffer
	for start := 0; start < len(watchlist); start += offerDailyBatchSize {
		end := start + offerDailyBatchSize
		if end > len(watchlist) {
			end = len(watchlist)
		}
		batch := watchlist[start:end]
		prompt := BuildDailyOffersPrompt(head, batch, region, storeNames)
		callCtx, cancel := context.WithTimeout(ctx, s.timeout)
		res, err := s.searcher.SearchDailyOffers(callCtx, provider, prompt, s.log)
		cancel()
		if err != nil {
			return fmt.Errorf("daily offers search (batch %d of %d): %w", start/offerDailyBatchSize+1, (len(watchlist)+offerDailyBatchSize-1)/offerDailyBatchSize, err)
		}
		if res.CannotSearch {
			reason := res.Reason
			if reason == "" {
				reason = "the model reported it cannot browse the web"
			}
			return fmt.Errorf("%w: %s", domain.ErrCannotSearch, reason)
		}
		raw = append(raw, res.Offers...)
	}

	offers := s.match(ctx, raw, watchlist, today)
	s.log.Info("daily offers run", "watchlist", len(watchlist), "found", len(raw), "kept", len(offers))
	return s.offers.Replace(ctx, offers)
}

// resolveDailyHead returns the daily-offers prompt head: the managed ai_prompts
// row when the resolver is wired, the built-in default otherwise.
func (s *OfferService) resolveDailyHead(ctx context.Context) (string, error) {
	if s.prompts != nil {
		head, err := s.prompts.ResolvePrompt(ctx, domain.PromptKeyDailyOffers)
		if err != nil {
			return "", fmt.Errorf("resolve daily-offers prompt: %w", err)
		}
		return head, nil
	}
	return defaultPrompt(domain.PromptKeyDailyOffers), nil
}

// storeNames collects the app's market names — the fallback scope when no
// region is set.
func (s *OfferService) storeNames(ctx context.Context) []string {
	out := []string{}
	if stores, err := s.stores.List(ctx); err == nil {
		for _, st := range stores {
			if st.Name != "" {
				out = append(out, st.Name)
			}
		}
	}
	return out
}

// match turns the model's raw offers into snapshot rows: unpriced rows drop,
// each offer attributes to the watchlist product the model echoed (product_id
// > 0), else falls back to the mapping-first / catalogue-name match. It never
// fails — a look-up error degrades to an unmatched row.
func (s *OfferService) match(ctx context.Context, raw []domain.DailyOffer, watchlist []domain.WatchlistProduct, today string) []domain.StoreOffer {
	byID := map[int64]domain.WatchlistProduct{}
	for _, w := range watchlist {
		byID[w.ProductID] = w
	}

	out := make([]domain.StoreOffer, 0, len(raw))
	for _, r := range raw {
		name := strings.TrimSpace(r.ProductName)
		store := strings.TrimSpace(r.StoreName)
		if name == "" || r.PriceCents <= 0 || r.Currency == "" {
			continue
		}
		o := domain.StoreOffer{
			StoreName:         store,
			MatchedName:       name,
			PriceCents:        r.PriceCents,
			RegularPriceCents: r.RegularPriceCents,
			Currency:          strings.ToUpper(strings.TrimSpace(r.Currency)),
			ValidFrom:         normalizeOfferDate(r.ValidFrom, today),
			ValidTo:           normalizeOfferDate(r.ValidTo, ""),
			SourceURL:         strings.TrimSpace(r.SourceURL),
			SourceKind:        domain.OfferSourceWebSearch,
		}
		if w, ok := byID[r.ProductID]; ok {
			pid := w.ProductID
			o.ProductID = &pid
			if g := strings.TrimSpace(w.GenericName); g != "" {
				o.GenericName = g
			}
		} else {
			s.matchCatalogue(ctx, &o, name)
		}
		if store != "" {
			if st, err := s.stores.FindByName(ctx, store); err == nil {
				o.StoreID = &st.ID
			}
		}
		out = append(out, o)
	}
	return out
}

// matchCatalogue attributes a found name to a catalogue product by the
// mapping-first rule (the remembered raw→product decision), then by an exact
// catalogue raw-name match. It is best-effort: no match leaves product_id nil
// (the "show all" filter shows the row).
func (s *OfferService) matchCatalogue(ctx context.Context, o *domain.StoreOffer, name string) {
	if m, err := s.mappings.FindByRawName(ctx, name); err == nil {
		if m.ProductID != nil {
			o.ProductID = m.ProductID
		}
		if g := strings.TrimSpace(m.GenericName); g != "" {
			o.GenericName = g
		}
		return
	}
	if p, err := s.products.FindByName(ctx, name); err == nil {
		o.ProductID = &p.ID
		if m, err := s.mappings.FindByRawName(ctx, p.Name); err == nil {
			if g := strings.TrimSpace(m.GenericName); g != "" {
				o.GenericName = g
			}
		}
	}
}

// BuildDailyOffersPrompt assembles the daily-offers prompt: the managed head
// (task framing + pinned JSON schema) plus the region/scope line and the
// watchlist product lines the model echoes product_id back from.
func BuildDailyOffersPrompt(head string, watchlist []domain.WatchlistProduct, region string, storeNames []string) string {
	p := head
	switch {
	case region != "":
		p += "\n\nRegion: " + region
	case len(storeNames) > 0:
		p += "\n\nRegion: not set — search near these stores: " + strings.Join(storeNames, ", ")
	default:
		p += "\n\nRegion: not set"
	}
	p += "\nWatchlist (echo each offer's product_id from this list):"
	for _, w := range watchlist {
		p += fmt.Sprintf("\n{\"product_id\": %d, \"name\": %q", w.ProductID, w.Name)
		if w.GenericName != "" {
			p += fmt.Sprintf(", \"generic_name\": %q", w.GenericName)
		}
		p += "}"
	}
	return p
}

// lookbackSince returns the watchlist window start: today minus the lookback
// days. An unparseable today falls back to the server clock.
func lookbackSince(today string) string {
	t, err := time.Parse("2006-01-02", today)
	if err != nil {
		t = time.Now()
	}
	return t.AddDate(0, 0, -offerWatchlistLookbackDays).Format("2006-01-02")
}

// normalizeOfferDate keeps a valid YYYY-MM-DD (or "") and falls back to the
// given default otherwise, so a malformed model date never breaks rendering.
func normalizeOfferDate(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	if _, err := time.Parse("2006-01-02", raw); err != nil {
		return fallback
	}
	return raw
}
