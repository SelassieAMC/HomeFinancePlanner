package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"home-finance-planner/backend/internal/domain"
)

// processSearchSafe guarantees a panic inside one search never kills the
// River worker: the search is marked failed instead, so the UI shows the
// failure and offers a retry.
func (s *OfferSearchService) processSearchSafe(ctx context.Context, token string, log *slog.Logger) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("offer search panicked", "token", token, "panic", r, "stack", string(debug.Stack()))
			s.markSearchPanicked(token, r, log)
		}
	}()
	s.processSearch(ctx, token, log)
}

// markSearchPanicked best-effort records the panic on the search row. It must
// never panic in turn — that would defeat processSearchSafe's recovery.
func (s *OfferSearchService) markSearchPanicked(token string, r any, log *slog.Logger) {
	defer func() { _ = recover() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.searches.MarkFailed(ctx, token, fmt.Sprintf("internal error during offer search: %v", r)); err != nil {
		log.Warn("mark panicked offer search as failed", "token", token, "error", err)
	}
}

// processSearch runs one offer search and persists the result. All errors land
// in the search row (status failed) — nothing is propagated, because the
// caller is the River worker. A row still searching after a crash is recovered
// by the queue (running jobs are re-run) or by RecoverSearches on boot.
func (s *OfferSearchService) processSearch(ctx context.Context, token string, log *slog.Logger) {
	// Detached from any HTTP request: the cart may be long gone. The job
	// context is the parent so a shutdown (StopAndCancel) aborts the search.
	parent := ctx

	search, err := s.searches.GetByToken(parent, token)
	if err != nil || search.Status != domain.OfferSearchSearching {
		// Deleted or retried meanwhile — nothing to do.
		log.Debug("skip vanished offer search", "token", token)
		return
	}

	searchCtx, cancel := context.WithTimeout(parent, s.searchTimeout)
	defer cancel()

	searchLog := log.With("token", token)
	start := time.Now()
	provider, providerErr := s.providers.GetProvider(searchCtx, search.ProviderID)
	var result domain.OfferResult
	var searchErr error
	if providerErr == nil {
		searchLog.Info("offer search started",
			"provider", provider.Model, "family", provider.Type,
			"products", len(search.Products), "timeout", s.searchTimeout)
		searchErr = s.runSearch(searchCtx, provider, search, &result, searchLog)
	}

	// The result write uses a fresh background context so a finished result
	// survives a shutdown that cancelled the worker pool.
	writeCtx, writeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer writeCancel()

	switch {
	case providerErr != nil:
		searchLog.Error("offer search failed to resolve provider",
			"provider_id", search.ProviderID, "duration", time.Since(start), "err", providerErr)
		s.persistSearchResult(writeCtx, token, log, nil, "AI provider unavailable: "+providerErr.Error())
	case searchErr != nil:
		searchLog.Warn("offer search finished with error",
			"duration", time.Since(start), "err", searchErr)
		s.persistSearchResult(writeCtx, token, log, nil, describeSearchError(searchErr, provider, s.searchTimeout))
	default:
		searchLog.Info("offer search succeeded",
			"duration", time.Since(start), "products", len(result.Products))
		markBestWorst(&result)
		computeStoreTotals(&result, search.Products)
		result.SearchedAt = time.Now().UTC().Format(time.RFC3339)
		s.persistSearchResult(writeCtx, token, log, &result, "")
	}
}

// resolveOffersHead returns the offer-search prompt head: the managed
// ai_prompts row when the resolver is wired, the built-in default otherwise
// (tests). A resolve failure degrades to a failed search row via the
// processSearch error path.
func (s *OfferSearchService) resolveOffersHead(ctx context.Context) (string, error) {
	if s.prompts != nil {
		head, err := s.prompts.ResolvePrompt(ctx, domain.PromptKeyOfferSearch)
		if err != nil {
			return "", fmt.Errorf("resolve offer-search prompt: %w", err)
		}
		return head, nil
	}
	return defaultPrompt(domain.PromptKeyOfferSearch), nil
}

// runSearch builds the prompt from the managed offer-search head plus the
// cart snapshot and the user's own market names and runs the AI search.
func (s *OfferSearchService) runSearch(ctx context.Context, provider domain.AIProvider, search domain.OfferSearch, out *domain.OfferResult, log *slog.Logger) error {
	storeNames := []string{}
	if stores, err := s.stores.List(ctx); err == nil {
		for _, st := range stores {
			if st.Name != "" {
				storeNames = append(storeNames, st.Name)
			}
		}
	}
	head, err := s.resolveOffersHead(ctx)
	if err != nil {
		return err
	}
	prompt := BuildOffersPrompt(head, search.Products, storeNames, search.Stores, search.NameMatch)
	res, err := s.searcher.SearchOffers(ctx, provider, prompt, log)
	// The wire echoes products from the request; keep the snapshot's names (and
	// ids) authoritative so renamed products — and free-text lines — render the
	// result correctly.
	echoSnapshot(&res, search.Products)
	*out = res
	return err
}

// echoSnapshot copies the snapshot's authoritative names, ids and brands back
// onto the model's echoed products, matching by the shared product key (id
// when set, else lower-cased trimmed name). A result product that matches no
// snapshot line keeps the model's own name.
func echoSnapshot(res *domain.OfferResult, snapshot []domain.OfferSearchProduct) {
	for i := range res.Products {
		key := domain.OfferProductKey(res.Products[i].ProductID, res.Products[i].Name)
		for _, line := range snapshot {
			if domain.OfferProductKey(line.ProductID, line.Name) != key {
				continue
			}
			res.Products[i].ProductID = line.ProductID
			res.Products[i].Name = line.Name
			if res.Products[i].Brand == "" {
				res.Products[i].Brand = line.Brand
			}
			break
		}
	}
}

// describeSearchError turns raw search errors into actionable messages. The
// cannot-search case names the configured model and the connector families
// that can search the web; timeouts note that grounded searches are slower.
func describeSearchError(err error, provider domain.AIProvider, timeout time.Duration) string {
	detail := cannotSearchDetail(err)
	if detail != "" {
		return fmt.Sprintf(
			"the configured model %q (type %s) cannot search the web — %s. Configure a connector with native web search in Settings (Gemini with google_search, Anthropic with web_search, an OpenAI search model, or an Ollama web-search connector with an API key) and retry",
			provider.Model, provider.Type, detail,
		)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf(
			"the offer search timed out after %s — grounded web searches are slower than receipt scans; retry, or configure a faster connector",
			timeout,
		)
	}
	return err.Error()
}

// cannotSearchDetail returns the reason text when err wraps
// domain.ErrCannotSearch, else "".
func cannotSearchDetail(err error) string {
	if !errors.Is(err, domain.ErrCannotSearch) {
		return ""
	}
	detail := strings.TrimSpace(strings.TrimPrefix(err.Error(), domain.ErrCannotSearch.Error()+": "))
	if detail == "" {
		detail = "the model reported it cannot browse the web"
	}
	return detail
}

// persistSearchResult writes done/failed to the search row, logging (not
// propagating) a failure — the row stays searching and is re-enqueued by the
// sweeper.
func (s *OfferSearchService) persistSearchResult(ctx context.Context, token string, log *slog.Logger, result *domain.OfferResult, failure string) {
	var err error
	if result != nil {
		err = s.searches.MarkDone(ctx, token, result)
	} else {
		err = s.searches.MarkFailed(ctx, token, failure)
	}
	if err != nil {
		log.Error("persist offer search result", "token", token, "error", err)
	}
}

// markBestWorst flags the cheapest and the most expensive offer per product —
// within one currency group (comparing across currencies would be wrong).
// Only positive prices count; all tied rows are flagged and single-row groups
// get neither flag.
func markBestWorst(res *domain.OfferResult) {
	if res == nil {
		return
	}
	for i := range res.Products {
		product := &res.Products[i]
		byCurrency := map[string][]int{}
		for j, offer := range product.Offers {
			if offer.PriceCents <= 0 || offer.Availability.Unavailable() {
				// Not-available/not-published rows never compete for best/worst
				// even if a stray price slipped through parsing.
				continue
			}
			byCurrency[offer.Currency] = append(byCurrency[offer.Currency], j)
		}
		for _, idx := range byCurrency {
			if len(idx) < 2 {
				continue
			}
			min, max := idx[0], idx[0]
			for _, j := range idx {
				if product.Offers[j].PriceCents < product.Offers[min].PriceCents {
					min = j
				}
				if product.Offers[j].PriceCents > product.Offers[max].PriceCents {
					max = j
				}
			}
			best := product.Offers[min].PriceCents
			worst := product.Offers[max].PriceCents
			for _, j := range idx {
				switch product.Offers[j].PriceCents {
				case best:
					// When all prices are equal (best == worst) every row is a
					// cheapest offer; flag it as best only, never as worst too.
					product.Offers[j].BestPrice = true
				case worst:
					product.Offers[j].WorstPrice = true
				}
			}
		}
	}
}

// computeStoreTotals derives the per-market basket totals (Phase 2) from the
// parsed result. The cart is the snapshot: each line's cheapest priced offer
// at a market+currency pair is summed (a market reporting several currencies
// gets one row each — totals are never summed across currencies). A basket is
// complete only when every cart line has a priced offer there, and only
// complete baskets compete for IsCheapest (ties share the flag); a single
// complete basket in a currency has nothing to be cheaper than, so no flag is
// set (the same convention as markBestWorst's single-row groups).
func computeStoreTotals(res *domain.OfferResult, snapshot []domain.OfferSearchProduct) {
	if res == nil {
		return
	}
	res.StoreTotals = nil

	// Index the result's offers by the stable product key so each cart line
	// joins its offers. echoSnapshot already re-keyed echoed products to the
	// snapshot's ids/names; a result product matching no line (the model
	// invented one) is not part of the cart and never enters a total.
	offersByKey := map[string][]domain.OfferRow{}
	for _, p := range res.Products {
		key := domain.OfferProductKey(p.ProductID, p.Name)
		offersByKey[key] = append(offersByKey[key], p.Offers...)
	}

	type basketKey struct {
		market   string
		currency string
	}
	type basket struct {
		total  int64
		priced int
	}
	baskets := map[basketKey]*basket{}
	cartSize := len(snapshot)
	for _, line := range snapshot {
		// This one product's cheapest priced offer per market+currency — the
		// market's own lowest price, regardless of variety/brand.
		cheapest := map[basketKey]int64{}
		for _, o := range offersByKey[domain.OfferProductKey(line.ProductID, line.Name)] {
			if o.Market == "" || o.PriceCents <= 0 || o.Availability.Unavailable() {
				continue
			}
			bk := basketKey{o.Market, o.Currency}
			if cur, ok := cheapest[bk]; !ok || o.PriceCents < cur {
				cheapest[bk] = o.PriceCents
			}
		}
		for bk, price := range cheapest {
			b := baskets[bk]
			if b == nil {
				b = &basket{}
				baskets[bk] = b
			}
			b.total += price
			b.priced++
		}
	}

	keys := make([]basketKey, 0, len(baskets))
	for bk := range baskets {
		keys = append(keys, bk)
	}
	// Deterministic order: currencies group together, the cheapest leads.
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.currency != b.currency {
			return a.currency < b.currency
		}
		if baskets[a].total != baskets[b].total {
			return baskets[a].total < baskets[b].total
		}
		return a.market < b.market
	})

	// Cheapest complete basket per currency; incomplete baskets never compete.
	cheapestByCurrency := map[string]int64{}
	completeCount := map[string]int{}
	for _, bk := range keys {
		b := baskets[bk]
		if b.priced != cartSize {
			continue
		}
		completeCount[bk.currency]++
		if cur, ok := cheapestByCurrency[bk.currency]; !ok || b.total < cur {
			cheapestByCurrency[bk.currency] = b.total
		}
	}

	out := make([]domain.StoreTotal, 0, len(keys))
	for _, bk := range keys {
		b := baskets[bk]
		row := domain.StoreTotal{
			Market:       bk.market,
			Currency:     bk.currency,
			TotalCents:   b.total,
			ItemCount:    b.priced,
			MissingItems: cartSize - b.priced,
		}
		if b.priced == cartSize && completeCount[bk.currency] >= 2 && b.total == cheapestByCurrency[bk.currency] {
			row.IsCheapest = true
		}
		out = append(out, row)
	}
	res.StoreTotals = out
}
