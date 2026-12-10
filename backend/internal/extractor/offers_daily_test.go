package extractor

import (
	"testing"
)

func TestParseDailyOffersJSON(t *testing.T) {
	raw := `Here is what I found:
{"cannot_search": false, "offers": [
  {"product_id": 3, "product_name": "Ja! H-Vollmilch 3,5% 1L", "store_name": "REWE", "price": 1.29, "regular_price": 1.49, "currency": "EUR", "valid_from": "2026-12-10", "valid_to": "2026-12-16", "source_url": "https://rewe.de/prospekt"},
  {"product_id": 0, "product_name": "Free-range eggs", "store_name": "Lidl", "price": 2.49, "currency": "EUR"},
  {"product_name": "No price here", "store_name": "Edeka", "price": 0, "currency": "EUR"}
]}`
	res, err := ParseDailyOffersJSON(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if res.CannotSearch {
		t.Error("cannot_search should be false")
	}
	if len(res.Offers) != 2 {
		t.Fatalf("offers = %d, want 2 (the zero-price row dropped)", len(res.Offers))
	}
	first := res.Offers[0]
	if first.ProductID != 3 || first.PriceCents != 129 || first.Currency != "EUR" {
		t.Errorf("first offer = %+v", first)
	}
	if first.RegularPriceCents == nil || *first.RegularPriceCents != 149 {
		t.Errorf("regular price = %v, want 149", first.RegularPriceCents)
	}
	if first.SourceURL != "https://rewe.de/prospekt" {
		t.Errorf("source url = %q", first.SourceURL)
	}
	second := res.Offers[1]
	if second.ProductID != 0 || second.ValidTo != "" {
		t.Errorf("second offer = %+v", second)
	}
}

func TestParseDailyOffersJSON_CannotSearch(t *testing.T) {
	res, err := ParseDailyOffersJSON(`{"cannot_search": true, "reason": "no browser"}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !res.CannotSearch || res.Reason != "no browser" {
		t.Errorf("cannot-search flag/reason lost: %+v", res)
	}
}
