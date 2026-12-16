package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"home-finance-planner/backend/internal/domain"
	"home-finance-planner/backend/internal/imageproc"
)

// DailyOffersSearcher abstracts the AI search of the daily-offers job
// (implemented by internal/extractor): one grounded web-search call over a
// batch of watchlist products.
type DailyOffersSearcher interface {
	SearchDailyOffers(ctx context.Context, provider domain.AIProvider, prompt string, log *slog.Logger) (domain.DailyOffersResult, error)
}

// FlyerExtractor abstracts the Adapter B flyer pipeline's transport
// (implemented by internal/extractor): download one flyer PDF and vision-read
// its pages. It is a separate contract from DailyOffersSearcher because it is
// best-effort — a failure here never fails the daily run.
type FlyerExtractor interface {
	FetchFlyer(ctx context.Context, url string) ([]byte, error)
	ExtractFlyer(ctx context.Context, files []domain.ReceiptFile, provider domain.AIProvider, prompt string) (domain.DailyOffersResult, error)
}

// OfferStore is the persistence contract for the daily-offers snapshot and the
// watchlist read (consumer-side; implemented by the offer repository).
// ReplaceKind replaces one source_kind partition (web-search or flyer) in a
// single transaction.
type OfferStore interface {
	ReplaceKind(ctx context.Context, kind domain.OfferSourceKind, offers []domain.StoreOffer) error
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

// convertFlyerPages turns a flyer PDF into page images (the vision connector's
// input). It is a package-level var so the service tests can stub the
// conversion without a real PDF — the same test seam as the extractor's
// ollamaWebAPI variable.
var convertFlyerPages = func(ctx context.Context, pdf []byte) ([]domain.ReceiptFile, error) {
	processed, err := imageproc.Process(ctx, pdf, "application/pdf", imageproc.FlyerOpts)
	if err != nil {
		return nil, err
	}
	files := make([]domain.ReceiptFile, len(processed))
	for i, p := range processed {
		files[i] = domain.ReceiptFile{Data: p.Data, MimeType: p.MimeType}
	}
	return files, nil
}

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
	flyer     FlyerExtractor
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
	flyer FlyerExtractor,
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
		flyer:     flyer,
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

// RunDaily pulls the current offers and atomically replaces the snapshot per
// source. today is the server date (YYYY-MM-DD) the window anchors to; a
// failed web-search pull leaves its partition untouched (the run returns the
// error and River retries). The Adapter B flyer read is best-effort: its
// failure is logged and recorded under its own marker, never failing the run.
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

	offers, err := s.pullWebSearch(ctx, today)
	if err != nil {
		return err
	}
	if err := s.offers.ReplaceKind(ctx, domain.OfferSourceWebSearch, offers); err != nil {
		return fmt.Errorf("store web-search offers: %w", err)
	}

	if err := s.runFlyer(ctx, today); err != nil {
		s.log.Warn("daily offers: flyer read failed", "error", err)
		if mErr := s.providers.MarkFlyerRunFailure(ctx, err.Error()); mErr != nil {
			s.log.Warn("record flyer run failure", "error", mErr)
		}
	} else if mErr := s.providers.MarkFlyerRunSuccess(ctx); mErr != nil {
		s.log.Warn("record flyer run success", "error", mErr)
	}
	return nil
}

// pullWebSearch runs Adapter A: the grounded web-search pull over the
// watchlist, matched to the catalogue. An empty watchlist returns nil (the
// caller clears the web-search partition) — not an error.
func (s *OfferService) pullWebSearch(ctx context.Context, today string) ([]domain.StoreOffer, error) {
	watchlist, err := s.offers.WatchlistProducts(ctx, lookbackSince(today), offerWatchlistLimit)
	if err != nil {
		return nil, fmt.Errorf("resolve watchlist: %w", err)
	}
	if len(watchlist) == 0 {
		// No products at all in the catalogue — nothing to watch.
		s.log.Info("daily offers: empty watchlist — clearing snapshot")
		return nil, nil
	}

	provider, err := s.providers.DefaultSearchProvider(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, errors.New("no AI provider configured — add a connector and mark it default for web search in Settings")
		}
		return nil, fmt.Errorf("resolve search provider: %w", err)
	}
	head, err := s.resolveDailyHead(ctx)
	if err != nil {
		return nil, err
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
			return nil, fmt.Errorf("daily offers search (batch %d of %d): %s", start/offerDailyBatchSize+1, (len(watchlist)+offerDailyBatchSize-1)/offerDailyBatchSize, describeSearchError(err, provider, s.timeout))
		}
		if res.CannotSearch {
			reason := res.Reason
			if reason == "" {
				reason = "the model reported it cannot browse the web"
			}
			return nil, fmt.Errorf("%w: %s", domain.ErrCannotSearch, reason)
		}
		raw = append(raw, res.Offers...)
	}

	offers := s.match(ctx, raw, watchlist, today, domain.OfferSourceWebSearch)
	s.log.Info("daily offers run", "watchlist", len(watchlist), "found", len(raw), "kept", len(offers))
	return offers, nil
}

// runFlyer runs Adapter B: fetch the configured flyer PDF, convert its pages
// to images and vision-read them, then replace the flyer partition. An empty
// URL clears the partition (the user removed the flyer, so its offers must
// go). The returned error is recorded under the flyer marker by the caller —
// never under the web-search run marker.
func (s *OfferService) runFlyer(ctx context.Context, today string) error {
	flyerURL, err := s.providers.FlyerURL(ctx)
	if err != nil {
		return fmt.Errorf("resolve flyer URL: %w", err)
	}
	if flyerURL == "" {
		s.log.Info("daily offers: no flyer URL — clearing flyer offers")
		if err := s.offers.ReplaceKind(ctx, domain.OfferSourceFlyer, nil); err != nil {
			return fmt.Errorf("clear flyer offers: %w", err)
		}
		return nil
	}

	provider, err := s.providers.DefaultBillProvider(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return errors.New("no AI provider configured — add a vision connector and mark it default for bill reads in Settings to read flyers")
		}
		return fmt.Errorf("resolve flyer provider: %w", err)
	}
	head, err := s.resolveFlyerHead(ctx)
	if err != nil {
		return err
	}

	fetchCtx, cancel := context.WithTimeout(ctx, s.timeout)
	pdfBytes, err := s.flyer.FetchFlyer(fetchCtx, flyerURL)
	cancel()
	if err != nil {
		return fmt.Errorf("fetch flyer %q: %w", flyerURL, err)
	}

	files, err := convertFlyerPages(ctx, pdfBytes)
	if err != nil {
		return fmt.Errorf("convert flyer: %w", err)
	}

	callCtx, cancel2 := context.WithTimeout(ctx, s.timeout)
	res, err := s.flyer.ExtractFlyer(callCtx, files, provider, head)
	cancel2()
	if err != nil {
		return fmt.Errorf("read flyer: %w", err)
	}
	if res.CannotSearch {
		return fmt.Errorf("flyer read reported it cannot read the pages: %s", res.Reason)
	}

	offers := s.match(ctx, res.Offers, nil, today, domain.OfferSourceFlyer)
	// The flyer URL the service fetched is the authoritative source link — the
	// model never names per-offer URLs for a single PDF.
	for i := range offers {
		offers[i].SourceURL = flyerURL
	}
	s.log.Info("daily offers: flyer read", "found", len(res.Offers), "kept", len(offers))
	if err := s.offers.ReplaceKind(ctx, domain.OfferSourceFlyer, offers); err != nil {
		return fmt.Errorf("store flyer offers: %w", err)
	}
	return nil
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

// resolveFlyerHead returns the flyer-extraction prompt head, mirroring
// resolveDailyHead for the flyer_extraction key.
func (s *OfferService) resolveFlyerHead(ctx context.Context) (string, error) {
	if s.prompts != nil {
		head, err := s.prompts.ResolvePrompt(ctx, domain.PromptKeyFlyerExtraction)
		if err != nil {
			return "", fmt.Errorf("resolve flyer-extraction prompt: %w", err)
		}
		return head, nil
	}
	return defaultPrompt(domain.PromptKeyFlyerExtraction), nil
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
// fails — a look-up error degrades to an unmatched row. kind is the source
// partition the rows belong to (web-search or flyer); a nil watchlist means
// "no echo target" (the flyer read), so every row falls through to the
// catalogue match.
func (s *OfferService) match(ctx context.Context, raw []domain.DailyOffer, watchlist []domain.WatchlistProduct, today string, kind domain.OfferSourceKind) []domain.StoreOffer {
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
			SourceKind:        kind,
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
