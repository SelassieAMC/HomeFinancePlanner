package repository

import (
	"context"
	"testing"

	"home-finance-planner/backend/internal/domain"
)

func TestOfferRepository_ReplaceAndList(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	repo := NewOfferRepository(db)

	milk := int64(11)
	eggs := int64(12)
	seed := func(query string, args ...any) int64 {
		t.Helper()
		res, err := db.ExecContext(ctx, query, args...)
		if err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	seed(`INSERT INTO stores (id, name, created_at, updated_at) VALUES (1, 'REWE', 100, 100)`)
	seed(`INSERT INTO products (id, name, created_at, updated_at) VALUES (11, 'Milk', 100, 100)`)
	seed(`INSERT INTO products (id, name, created_at, updated_at) VALUES (12, 'Eggs', 100, 100)`)
	seed(`INSERT INTO products (id, name, created_at, updated_at) VALUES (13, 'Cheese', 100, 100)`)
	dairy := seed(`INSERT INTO categories (name, created_at) VALUES ('Dairy Test', 100)`)
	seed(`UPDATE products SET category_id = ? WHERE id IN (11, 12)`, dairy)

	regular := int64(149)
	offers := []domain.StoreOffer{
		{StoreName: "REWE", StoreID: &[]int64{1}[0], ProductID: &milk, MatchedName: "Milk", GenericName: "Fresh Milk", PriceCents: 99, RegularPriceCents: &regular, Currency: "EUR", ValidFrom: "2026-12-10", ValidTo: "2026-12-16", SourceKind: domain.OfferSourceWebSearch},
		{StoreName: "Lidl", ProductID: &eggs, MatchedName: "Eggs", PriceCents: 199, Currency: "EUR", ValidFrom: "2026-12-10", ValidTo: "", SourceKind: domain.OfferSourceWebSearch},
		{StoreName: "Aldi", MatchedName: "Cheese", PriceCents: 299, Currency: "EUR", ValidFrom: "2026-12-10", ValidTo: "2026-12-12", SourceKind: domain.OfferSourceWebSearch}, // unmatched (product_id nil)
	}
	if err := repo.ReplaceKind(ctx, domain.OfferSourceWebSearch, offers); err != nil {
		t.Fatalf("replace: %v", err)
	}

	// Default view is catalogue-matched only.
	matched, err := repo.List(ctx, domain.OfferFilters{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(matched) != 2 {
		t.Fatalf("matched default = %d, want 2 (unmatched row hidden)", len(matched))
	}

	// match=all includes the unmatched row.
	all, err := repo.List(ctx, domain.OfferFilters{Match: "all"})
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("match=all = %d, want 3", len(all))
	}

	// Validity-window overlap: on 12-15 Cheese (valid_to 12-12) has expired, but
	// Milk (12-16) and Eggs (open-ended) are still valid.
	today, err := repo.List(ctx, domain.OfferFilters{From: "2026-12-15", To: "2026-12-15"})
	if err != nil {
		t.Fatalf("list window: %v", err)
	}
	if len(today) != 2 {
		t.Fatalf("window = %+v, want Milk + Eggs (Cheese expired)", today)
	}
	for _, o := range today {
		if o.MatchedName == "Cheese" {
			t.Errorf("expired Cheese must be filtered out: %+v", o)
		}
	}

	// Store substring.
	rewe, err := repo.List(ctx, domain.OfferFilters{Match: "all", Store: "REW"})
	if err != nil {
		t.Fatalf("list store: %v", err)
	}
	if len(rewe) != 1 || rewe[0].StoreName != "REWE" {
		t.Fatalf("store filter = %+v, want REWE", rewe)
	}

	// Category filter via the matched product's category.
	dairyList, err := repo.List(ctx, domain.OfferFilters{Match: "all", CategoryID: &dairy})
	if err != nil {
		t.Fatalf("list category: %v", err)
	}
	if len(dairyList) != 2 {
		t.Fatalf("category filter = %d, want 2 (Milk + Eggs)", len(dairyList))
	}

	// Replace with an empty slice clears the table.
	if err := repo.ReplaceKind(ctx, domain.OfferSourceWebSearch, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	empty, err := repo.List(ctx, domain.OfferFilters{Match: "all"})
	if err != nil {
		t.Fatalf("list after clear: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("after clear = %d, want 0", len(empty))
	}
}

func TestOfferRepository_ReplaceKindIsPerSource(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	repo := NewOfferRepository(db)

	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	seed(`INSERT INTO products (id, name, created_at, updated_at) VALUES (11, 'Milk', 100, 100)`)

	web := domain.StoreOffer{StoreName: "REWE", MatchedName: "Milk", PriceCents: 99, Currency: "EUR", ValidFrom: "2026-12-10", SourceKind: domain.OfferSourceWebSearch}
	flyer := domain.StoreOffer{StoreName: "REWE", MatchedName: "Milk", PriceCents: 89, Currency: "EUR", ValidFrom: "2026-12-10", SourceKind: domain.OfferSourceFlyer}
	if err := repo.ReplaceKind(ctx, domain.OfferSourceWebSearch, []domain.StoreOffer{web}); err != nil {
		t.Fatalf("replace web: %v", err)
	}
	if err := repo.ReplaceKind(ctx, domain.OfferSourceFlyer, []domain.StoreOffer{flyer}); err != nil {
		t.Fatalf("replace flyer: %v", err)
	}

	// Replacing only the flyer partition leaves the web-search row untouched.
	if err := repo.ReplaceKind(ctx, domain.OfferSourceFlyer, nil); err != nil {
		t.Fatalf("clear flyer: %v", err)
	}
	rows, err := repo.List(ctx, domain.OfferFilters{Match: "all"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 || rows[0].SourceKind != domain.OfferSourceWebSearch {
		t.Fatalf("after clearing flyer = %+v, want only the web-search row", rows)
	}
}

func TestOfferRepository_WatchlistProducts(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	repo := NewOfferRepository(db)

	seed := func(query string, args ...any) int64 {
		t.Helper()
		res, err := db.ExecContext(ctx, query, args...)
		if err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	seed(`INSERT INTO accounts (name, type, currency, created_at, updated_at) VALUES ('Wallet', 'cash', 'EUR', 100, 100)`)
	milk := seed(`INSERT INTO products (name, created_at, updated_at) VALUES ('Milk', 100, 100)`)
	eggs := seed(`INSERT INTO products (name, created_at, updated_at) VALUES ('Eggs', 100, 100)`)
	bread := seed(`INSERT INTO products (name, created_at, updated_at) VALUES ('Bread', 100, 100)`)
	seed(`INSERT INTO product_name_mappings (raw_name, standard_name, generic_name, source, created_at, updated_at) VALUES ('Milk', 'Milk 1L', 'Fresh Milk', 'ai', 100, 100)`)

	// Milk bought 3 times (2 bill lines + 1 manual), Eggs 2, Bread 1 (old date).
	bill := seed(`INSERT INTO bills (market_name, date, currency, status, created_at, updated_at) VALUES ('REWE', '2026-12-05', 'EUR', 'accepted', 100, 100)`)
	seed(`INSERT INTO bill_items (bill_id, product_id, name, quantity, unit_price_cents, line_total_cents) VALUES (?, ?, 'Milk', 1, 100, 100)`, bill, milk)
	seed(`INSERT INTO bill_items (bill_id, product_id, name, quantity, unit_price_cents, line_total_cents) VALUES (?, ?, 'Milk', 1, 100, 100)`, bill, milk)
	seed(`INSERT INTO bill_items (bill_id, product_id, name, quantity, unit_price_cents, line_total_cents) VALUES (?, ?, 'Eggs', 1, 200, 200)`, bill, eggs)

	tx := seed(`INSERT INTO transactions (account_id, kind, amount_cents, currency, date, created_at, updated_at) VALUES (1, 'expense', 500, 'EUR', '2026-12-06', 100, 100)`)
	seed(`INSERT INTO transaction_items (transaction_id, product_id, name, quantity, unit_price_cents, line_total_cents, created_at, updated_at) VALUES (?, ?, 'Milk', 1, 100, 100, 100, 100)`, tx, milk)
	seed(`INSERT INTO transaction_items (transaction_id, product_id, name, quantity, unit_price_cents, line_total_cents, created_at, updated_at) VALUES (?, ?, 'Eggs', 1, 200, 200, 100, 100)`, tx, eggs)

	old := seed(`INSERT INTO bills (market_name, date, currency, status, created_at, updated_at) VALUES ('REWE', '2026-06-01', 'EUR', 'accepted', 100, 100)`)
	seed(`INSERT INTO bill_items (bill_id, product_id, name, quantity, unit_price_cents, line_total_cents) VALUES (?, ?, 'Bread', 1, 100, 100)`, old, bread)

	got, err := repo.WatchlistProducts(ctx, "2026-09-01", 10)
	if err != nil {
		t.Fatalf("watchlist: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d products, want 3 (Milk, Eggs + Bread filled in by name)", len(got))
	}
	// Milk (3) ranks before Eggs (2); the mapping family rides along. Bread is
	// outside the 90-day window, so the fallback fills it in by name.
	if got[0].ProductID != milk || got[0].Name != "Milk" || got[0].GenericName != "Fresh Milk" {
		t.Errorf("top product = %+v, want Milk with its family", got[0])
	}
	if got[1].ProductID != eggs {
		t.Errorf("second product = %+v, want Eggs", got[1])
	}
	if got[2].ProductID != bread {
		t.Errorf("third product = %+v, want Bread (fallback fill)", got[2])
	}

	// The limit caps the list (bought products come first, so Milk wins).
	capped, err := repo.WatchlistProducts(ctx, "2026-09-01", 1)
	if err != nil {
		t.Fatalf("watchlist capped: %v", err)
	}
	if len(capped) != 1 || capped[0].ProductID != milk {
		t.Errorf("capped = %+v, want only Milk", capped)
	}
}

// No purchase history at all: the watchlist falls back to the whole catalogue,
// name-ordered, capped at the limit.
func TestOfferRepository_WatchlistProducts_EmptyHistory(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	repo := NewOfferRepository(db)

	seed := func(query string, args ...any) int64 {
		t.Helper()
		res, err := db.ExecContext(ctx, query, args...)
		if err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	seed(`INSERT INTO products (name, created_at, updated_at) VALUES ('Zucchini', 100, 100)`)
	banana := seed(`INSERT INTO products (name, created_at, updated_at) VALUES ('Banana', 100, 100)`)
	seed(`INSERT INTO products (name, created_at, updated_at) VALUES ('Apple', 100, 100)`)

	got, err := repo.WatchlistProducts(ctx, "2026-09-01", 20)
	if err != nil {
		t.Fatalf("watchlist: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d products, want all 3 (no history)", len(got))
	}
	// Name order: Apple, Banana, Zucchini.
	if got[0].Name != "Apple" || got[1].Name != "Banana" || got[2].Name != "Zucchini" {
		t.Errorf("fallback order = %v, want name-ordered", got)
	}
	if got[1].ProductID != banana {
		t.Errorf("Banana id mismatch: %+v", got[1])
	}
}
