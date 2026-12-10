package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"home-finance-planner/backend/internal/domain"
)

func TestBuildDailyOffersPrompt_IncludesRegionAndWatchlist(t *testing.T) {
	watchlist := []domain.WatchlistProduct{
		{ProductID: 3, Name: "Milk 1L", GenericName: "Fresh Milk"},
		{ProductID: 7, Name: "Tomatoes"},
	}
	prompt := BuildDailyOffersPrompt(defaultDailyOffersPrompt, watchlist, "Berlin", nil)
	for _, want := range []string{
		"Region: Berlin",
		`{"product_id": 3, "name": "Milk 1L", "generic_name": "Fresh Milk"}`,
		`{"product_id": 7, "name": "Tomatoes"}`,
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q\n---\n%s", want, prompt)
		}
	}

	// Empty region falls back to the app's store names.
	noRegion := BuildDailyOffersPrompt(defaultDailyOffersPrompt, watchlist, "", []string{"REWE", "Lidl"})
	if !strings.Contains(noRegion, "search near these stores: REWE, Lidl") {
		t.Errorf("empty region should name the app stores\n---\n%s", noRegion)
	}
}

type fakeOfferStore struct {
	OfferStore
	watchlist []domain.WatchlistProduct
	replaced  []domain.StoreOffer // last web-search partition
	flyer     []domain.StoreOffer // last flyer partition
	replacedN bool
}

func (f *fakeOfferStore) WatchlistProducts(context.Context, string, int) ([]domain.WatchlistProduct, error) {
	return f.watchlist, nil
}

func (f *fakeOfferStore) ReplaceKind(_ context.Context, kind domain.OfferSourceKind, offers []domain.StoreOffer) error {
	if kind == domain.OfferSourceFlyer {
		f.flyer = offers
		return nil
	}
	f.replaced = offers
	f.replacedN = true
	return nil
}

type fakeOfferProductStore struct {
	ProductStore
}

func (f fakeOfferProductStore) FindByName(_ context.Context, name string) (domain.Product, error) {
	if name == "Tomatoes" {
		return domain.Product{ID: 7, Name: "Tomatoes"}, nil
	}
	return domain.Product{}, domain.ErrNotFound
}

type fakeOfferMappingStore struct {
	ProductMappingStore
}

func (f fakeOfferMappingStore) FindByRawName(_ context.Context, raw string) (domain.ProductNameMapping, error) {
	if raw == "Fresh Milk" {
		pid := int64(3)
		return domain.ProductNameMapping{ProductID: &pid, GenericName: "Fresh Milk"}, nil
	}
	return domain.ProductNameMapping{}, domain.ErrNotFound
}

type fakeOfferStoreStore struct {
	StoreStore
}

func (f fakeOfferStoreStore) List(context.Context) ([]domain.Store, error) {
	return []domain.Store{{ID: 1, Name: "REWE"}, {ID: 2, Name: "Lidl"}}, nil
}

func (f fakeOfferStoreStore) FindByName(_ context.Context, name string) (domain.Store, error) {
	if name == "REWE" {
		return domain.Store{ID: 1, Name: "REWE"}, nil
	}
	return domain.Store{}, domain.ErrNotFound
}

type fakeOfferPromptResolver struct {
	PromptResolver
}

func (fakeOfferPromptResolver) ResolvePrompt(context.Context, string) (string, error) {
	return defaultDailyOffersPrompt, nil
}

type fakeDailySearcher struct {
	DailyOffersSearcher
	res domain.DailyOffersResult
	err error
}

func (f fakeDailySearcher) SearchDailyOffers(context.Context, domain.AIProvider, string, *slog.Logger) (domain.DailyOffersResult, error) {
	return f.res, f.err
}

// fakeFlyerExtractor stubs the Adapter B pipeline: FetchFlyer records the URL
// and returns a canned PDF, ExtractFlyer returns a canned result (or error).
type fakeFlyerExtractor struct {
	FlyerExtractor
	pdf     []byte
	res     domain.DailyOffersResult
	err     error
	fetched string
}

func (f *fakeFlyerExtractor) FetchFlyer(_ context.Context, url string) ([]byte, error) {
	f.fetched = url
	if f.err != nil {
		return nil, f.err
	}
	return f.pdf, nil
}

func (f *fakeFlyerExtractor) ExtractFlyer(context.Context, []domain.ReceiptFile, domain.AIProvider, string) (domain.DailyOffersResult, error) {
	if f.err != nil {
		return domain.DailyOffersResult{}, f.err
	}
	return f.res, nil
}

// offerRegionSettingsFake supplies a search provider, an empty region, and a
// write-through put map so the run-marker assertions can inspect what the
// service recorded.
type offerRegionSettingsFake struct {
	SettingsStore
	puts     map[string]string
	flyerURL string
}

func (f *offerRegionSettingsFake) Get(_ context.Context, key string) (string, error) {
	if key == "ai_providers" {
		return `[{"id":"p1","type":"gemini","model":"gemini-2"}]`, nil
	}
	if key == "flyer_url" && f.flyerURL != "" {
		return f.flyerURL, nil
	}
	if v, ok := f.puts[key]; ok {
		return v, nil
	}
	return "", domain.ErrNotFound
}

func (f *offerRegionSettingsFake) Put(_ context.Context, key, value string) error {
	if f.puts == nil {
		f.puts = map[string]string{}
	}
	f.puts[key] = value
	return nil
}

func newOfferTestService(store *fakeOfferStore, searcher DailyOffersSearcher, flyer FlyerExtractor) (*OfferService, *offerRegionSettingsFake) {
	settingsStore := &offerRegionSettingsFake{}
	settings := NewSettingsService(settingsStore, wrapBox{}, nil)
	return &OfferService{
		offers:    store,
		products:  fakeOfferProductStore{},
		mappings:  fakeOfferMappingStore{},
		stores:    fakeOfferStoreStore{},
		providers: settings,
		prompts:   fakeOfferPromptResolver{},
		searcher:  searcher,
		flyer:     flyer,
		timeout:   time.Minute,
		log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, settingsStore
}

func TestOfferService_RunDaily_EmptyWatchlistClears(t *testing.T) {
	store := &fakeOfferStore{}
	s, _ := newOfferTestService(store, fakeDailySearcher{}, &fakeFlyerExtractor{})
	if err := s.RunDaily(context.Background(), "2026-12-10"); err != nil {
		t.Fatalf("empty watchlist must not error: %v", err)
	}
	if !store.replacedN || store.replaced != nil {
		t.Fatalf("empty watchlist must replace with nil (clear), got %+v", store.replaced)
	}
}

func TestOfferService_RunDaily_MatchesEchoedProduct(t *testing.T) {
	store := &fakeOfferStore{
		watchlist: []domain.WatchlistProduct{{ProductID: 3, Name: "Milk 1L", GenericName: "Fresh Milk"}},
	}
	searcher := fakeDailySearcher{res: domain.DailyOffersResult{
		Offers: []domain.DailyOffer{
			{ProductID: 3, ProductName: "Ja! H-Vollmilch 3,5% 1L", StoreName: "REWE", PriceCents: 99, Currency: "EUR", ValidFrom: "2026-12-10", ValidTo: "2026-12-16"},
			{ProductID: 0, ProductName: "Something unlisted", StoreName: "Lidl", PriceCents: 50, Currency: "EUR"},
		},
	}}
	s, _ := newOfferTestService(store, searcher, &fakeFlyerExtractor{})
	if err := s.RunDaily(context.Background(), "2026-12-10"); err != nil {
		t.Fatalf("run daily: %v", err)
	}
	if len(store.replaced) != 2 {
		t.Fatalf("want 2 kept offers, got %d: %+v", len(store.replaced), store.replaced)
	}
	first := store.replaced[0]
	if first.ProductID == nil || *first.ProductID != 3 {
		t.Errorf("echoed product_id 3 must match the watchlist product, got %v", first.ProductID)
	}
	if first.GenericName != "Fresh Milk" {
		t.Errorf("matched offer should carry the watchlist family, got %q", first.GenericName)
	}
	if first.StoreID == nil || *first.StoreID != 1 {
		t.Errorf("REWE should link to the app store id 1, got %v", first.StoreID)
	}
	if first.SourceKind != domain.OfferSourceWebSearch {
		t.Errorf("source kind must be web_search, got %q", first.SourceKind)
	}
}

func TestOfferService_RunDaily_UnmatchedFallsBackToCatalogue(t *testing.T) {
	store := &fakeOfferStore{
		watchlist: []domain.WatchlistProduct{{ProductID: 3, Name: "Milk 1L", GenericName: "Fresh Milk"}},
	}
	// The model echoes product_id 0 but names a catalogue product by its raw
	// name — the fallback links it.
	searcher := fakeDailySearcher{res: domain.DailyOffersResult{
		Offers: []domain.DailyOffer{
			{ProductID: 0, ProductName: "Tomatoes", StoreName: "REWE", PriceCents: 199, Currency: "EUR"},
		},
	}}
	s, _ := newOfferTestService(store, searcher, &fakeFlyerExtractor{})
	if err := s.RunDaily(context.Background(), "2026-12-10"); err != nil {
		t.Fatalf("run daily: %v", err)
	}
	if len(store.replaced) != 1 {
		t.Fatalf("want 1 kept offer, got %d", len(store.replaced))
	}
	if store.replaced[0].ProductID == nil || *store.replaced[0].ProductID != 7 {
		t.Errorf("catalogue fallback should link Tomatoes → product 7, got %v", store.replaced[0].ProductID)
	}
}

func TestOfferService_RunDaily_CannotSearch(t *testing.T) {
	store := &fakeOfferStore{
		watchlist: []domain.WatchlistProduct{{ProductID: 3, Name: "Milk 1L"}},
	}
	searcher := fakeDailySearcher{res: domain.DailyOffersResult{CannotSearch: true, Reason: "no browser"}}
	s, _ := newOfferTestService(store, searcher, &fakeFlyerExtractor{})
	err := s.RunDaily(context.Background(), "2026-12-10")
	if !errors.Is(err, domain.ErrCannotSearch) {
		t.Fatalf("want ErrCannotSearch, got %v", err)
	}
	if store.replacedN {
		t.Fatal("a failed run must leave the previous snapshot untouched")
	}
}

func TestOfferService_List_RejectsBadMatch(t *testing.T) {
	s, _ := newOfferTestService(&fakeOfferStore{}, fakeDailySearcher{}, &fakeFlyerExtractor{})
	_, err := s.List(context.Background(), domain.OfferFilters{Match: "nope"})
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("want validation error, got %v", err)
	}
}

func TestOfferService_RunDaily_RecordsSuccessMarker(t *testing.T) {
	store := &fakeOfferStore{
		watchlist: []domain.WatchlistProduct{{ProductID: 3, Name: "Milk 1L"}},
	}
	searcher := fakeDailySearcher{res: domain.DailyOffersResult{
		Offers: []domain.DailyOffer{{ProductID: 3, ProductName: "Milk", StoreName: "REWE", PriceCents: 99, Currency: "EUR"}},
	}}
	s, settings := newOfferTestService(store, searcher, &fakeFlyerExtractor{})
	if err := s.RunDaily(context.Background(), "2026-12-10"); err != nil {
		t.Fatalf("run daily: %v", err)
	}
	if settings.puts["offer_last_run"] == "" {
		t.Error("successful run must record offer_last_run")
	}
	if settings.puts["offer_last_error"] != "" {
		t.Errorf("successful run must clear offer_last_error, got %q", settings.puts["offer_last_error"])
	}
}

func TestOfferService_RunDaily_RecordsFailureMarker(t *testing.T) {
	store := &fakeOfferStore{
		watchlist: []domain.WatchlistProduct{{ProductID: 3, Name: "Milk 1L"}},
	}
	searcher := fakeDailySearcher{res: domain.DailyOffersResult{CannotSearch: true, Reason: "no browser"}}
	s, settings := newOfferTestService(store, searcher, &fakeFlyerExtractor{})
	if err := s.RunDaily(context.Background(), "2026-12-10"); err == nil {
		t.Fatal("want error")
	}
	if settings.puts["offer_last_error"] == "" {
		t.Error("failed run must record offer_last_error")
	}
	if _, ok := settings.puts["offer_last_run"]; ok {
		t.Error("failed run must not touch offer_last_run")
	}
}

func TestOfferService_Refresh_NoQueue(t *testing.T) {
	s, _ := newOfferTestService(&fakeOfferStore{}, fakeDailySearcher{}, &fakeFlyerExtractor{})
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("refresh without a queue must error")
	}
}

func TestOfferService_RunDaily_EmptyFlyerURLClears(t *testing.T) {
	store := &fakeOfferStore{
		watchlist: []domain.WatchlistProduct{{ProductID: 3, Name: "Milk 1L"}},
	}
	searcher := fakeDailySearcher{res: domain.DailyOffersResult{
		Offers: []domain.DailyOffer{{ProductID: 3, ProductName: "Milk", StoreName: "REWE", PriceCents: 99, Currency: "EUR"}},
	}}
	s, _ := newOfferTestService(store, searcher, &fakeFlyerExtractor{})
	if err := s.RunDaily(context.Background(), "2026-12-10"); err != nil {
		t.Fatalf("run daily: %v", err)
	}
	if store.flyer != nil {
		t.Fatalf("empty flyer URL must clear the flyer partition with nil, got %+v", store.flyer)
	}
	if len(store.replaced) != 1 {
		t.Errorf("web-search partition = %d, want 1", len(store.replaced))
	}
}

func TestOfferService_RunDaily_FlyerReadMerges(t *testing.T) {
	store := &fakeOfferStore{
		watchlist: []domain.WatchlistProduct{{ProductID: 3, Name: "Milk 1L"}},
	}
	searcher := fakeDailySearcher{res: domain.DailyOffersResult{
		Offers: []domain.DailyOffer{{ProductID: 3, ProductName: "Milk", StoreName: "REWE", PriceCents: 99, Currency: "EUR"}},
	}}
	flyer := &fakeFlyerExtractor{
		pdf: []byte("pdf"),
		res: domain.DailyOffersResult{Offers: []domain.DailyOffer{
			{ProductName: "Tomatoes", StoreName: "REWE", PriceCents: 199, Currency: "EUR"},
		}},
	}
	// Stub the PDF→page conversion so the test needs no real PDF.
	old := convertFlyerPages
	convertFlyerPages = func(context.Context, []byte) ([]domain.ReceiptFile, error) {
		return []domain.ReceiptFile{{Data: []byte{1}, MimeType: "image/jpeg"}}, nil
	}
	defer func() { convertFlyerPages = old }()

	s, settings := newOfferTestService(store, searcher, flyer)
	settings.flyerURL = "https://example.com/flyer.pdf"
	if err := s.RunDaily(context.Background(), "2026-12-10"); err != nil {
		t.Fatalf("run daily: %v", err)
	}
	if flyer.fetched != "https://example.com/flyer.pdf" {
		t.Errorf("flyer fetch URL = %q, want the configured URL", flyer.fetched)
	}
	if len(store.flyer) != 1 {
		t.Fatalf("want 1 flyer offer, got %d: %+v", len(store.flyer), store.flyer)
	}
	f := store.flyer[0]
	if f.SourceKind != domain.OfferSourceFlyer {
		t.Errorf("source kind = %q, want flyer", f.SourceKind)
	}
	if f.SourceURL != "https://example.com/flyer.pdf" {
		t.Errorf("source URL = %q, want the configured flyer URL", f.SourceURL)
	}
	if f.ProductID == nil || *f.ProductID != 7 {
		t.Errorf("flyer Tomatoes should match product 7, got %v", f.ProductID)
	}
	if len(store.replaced) != 1 {
		t.Errorf("web-search partition = %d, want 1", len(store.replaced))
	}
}

func TestOfferService_RunDaily_FlyerFailureIsBestEffort(t *testing.T) {
	store := &fakeOfferStore{
		watchlist: []domain.WatchlistProduct{{ProductID: 3, Name: "Milk 1L"}},
	}
	searcher := fakeDailySearcher{res: domain.DailyOffersResult{
		Offers: []domain.DailyOffer{{ProductID: 3, ProductName: "Milk", StoreName: "REWE", PriceCents: 99, Currency: "EUR"}},
	}}
	flyer := &fakeFlyerExtractor{err: errors.New("flyer down")}
	s, settings := newOfferTestService(store, searcher, flyer)
	settings.flyerURL = "https://example.com/flyer.pdf"
	if err := s.RunDaily(context.Background(), "2026-12-10"); err != nil {
		t.Fatalf("a flyer failure must not fail the daily run: %v", err)
	}
	if settings.puts["offer_last_run"] == "" {
		t.Error("web-search success must still record offer_last_run")
	}
	if settings.puts["offer_flyer_error"] == "" {
		t.Error("flyer failure must record offer_flyer_error")
	}
}
