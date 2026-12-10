package domain

import "time"

// OfferSourceKind distinguishes the two sources of daily offers: the web-search
// pull (Adapter A, implemented) and the future flyer-PDF vision read (Adapter
// B, validated later).
type OfferSourceKind string

const (
	OfferSourceWebSearch OfferSourceKind = "web_search"
	OfferSourceFlyer     OfferSourceKind = "flyer"
)

func (k OfferSourceKind) Valid() bool {
	return k == OfferSourceWebSearch || k == OfferSourceFlyer
}

// StoreOffer is one advertised offer/discount row of the daily offers
// snapshot. It is ephemeral: each daily run replaces the whole table, and
// advertised prices never enter purchase-history or price-per-unit analytics
// (the same rule as the purchase-cart offers). StoreID/ProductID are set only
// when the found name matches an app store / catalogue product.
type StoreOffer struct {
	ID                int64           `json:"id"`
	StoreName         string          `json:"store_name"`
	StoreID           *int64          `json:"store_id,omitempty"`   // set when store_name matches an app store
	ProductID         *int64          `json:"product_id,omitempty"` // set when matched to a catalogue product
	MatchedName       string          `json:"matched_name"`         // raw product text as found
	GenericName       string          `json:"generic_name,omitempty"` // matched family snapshot (rename-proof)
	PriceCents        int64           `json:"price_cents"`
	RegularPriceCents *int64          `json:"regular_price_cents,omitempty"`
	Currency          string          `json:"currency"`
	ValidFrom         string          `json:"valid_from"` // YYYY-MM-DD
	ValidTo           string          `json:"valid_to"`   // YYYY-MM-DD, "" = open-ended
	SourceURL         string          `json:"source_url,omitempty"`
	SourceKind        OfferSourceKind `json:"source_kind"`
	CreatedAt         time.Time       `json:"created_at"`
}

// OfferFilters narrows the daily-offers list. Zero values mean "no filter";
// Match default ("matched") keeps only catalogue-matched rows (product_id
// non-null), "all" includes unmatched rows.
type OfferFilters struct {
	From       string // YYYY-MM-DD inclusive: keep offers valid on or after it
	To         string // YYYY-MM-DD inclusive: keep offers valid on or before it
	Store      string // store-name substring
	CategoryID *int64 // matched product's category
	Product    string // matched-name / generic-name substring
	Match      string // "matched" (default) | "all"
}

// WatchlistProduct is one most-bought product the daily job watches. The
// generic family (when known) is the matching target: an offer found under any
// store-brand spelling of the same family attributes to the family's most
// representative product.
type WatchlistProduct struct {
	ProductID    int64  `json:"product_id"`
	Name         string `json:"name"`
	StandardName string `json:"standard_name,omitempty"`
	GenericName  string `json:"generic_name,omitempty"`
}

// DailyOffersResult is the normalized model output of one daily-offers call
// (the daily_offers prompt), before catalogue matching.
type DailyOffersResult struct {
	Offers       []DailyOffer `json:"offers"`
	CannotSearch bool         `json:"cannot_search,omitempty"`
	Reason       string       `json:"reason,omitempty"`
}

// DailyOffer is one raw offer the model reported. ProductID echoes the
// watchlist product the offer is about (0 = matched none of the watchlist),
// so the service attributes the offer to the catalogue without string-matching
// the store's spelling back to the user's product.
type DailyOffer struct {
	ProductID         int64  `json:"product_id"`
	ProductName       string `json:"product_name"`
	StoreName         string `json:"store_name"`
	PriceCents        int64  `json:"price_cents"`
	RegularPriceCents *int64 `json:"regular_price_cents,omitempty"`
	Currency          string `json:"currency"`
	ValidFrom         string `json:"valid_from"`
	ValidTo           string `json:"valid_to"`
	SourceURL         string `json:"source_url,omitempty"`
}

// OfferRunState is the daily-offers job's run marker: when the snapshot was
// last refreshed and the last failure (empty when the last run succeeded). It
// is stored as settings keys (offer_last_run / offer_last_error, plus
// offer_flyer_error for the Adapter B flyer pipeline) so the UI can show
// staleness and a failed run without blocking the list read.
type OfferRunState struct {
	LastRun    string `json:"last_run"` // RFC3339, "" = never succeeded
	LastError  string `json:"last_error,omitempty"`
	FlyerError string `json:"flyer_error,omitempty"` // Adapter B (flyer) last failure; the web-search run can still succeed
}
