package repository

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"home-finance-planner/backend/internal/domain"
)

// OfferRepository is the SQLite-backed store for the daily-offers snapshot
// (migration 0048): a full-replace table refreshed by the periodic job, plus
// the watchlist read (most-bought products) the job's pull is scoped to.
type OfferRepository struct{ db *sql.DB }

func NewOfferRepository(db *sql.DB) *OfferRepository { return &OfferRepository{db: db} }

const storeOfferColumns = `
	id, store_name, store_id, product_id, matched_name, generic_name, price_cents,
	regular_price_cents, currency, valid_from, valid_to, source_url, source_kind, created_at`

// ReplaceKind clears one source's rows and inserts the given offers in one
// transaction — the daily snapshot's per-adapter replace semantics. The daily
// run has two adapters (web-search and flyer), each owning its own
// source_kind partition, so a failed flyer read never erases the web-search
// rows and vice versa. An empty slice is a clear: it records "no offers of
// this kind" rather than leaving stale rows. Every inserted row is written
// under `kind` (the partition is the caller's contract), not the row's own
// SourceKind field.
func (r *OfferRepository) ReplaceKind(ctx context.Context, kind domain.OfferSourceKind, offers []domain.StoreOffer) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin offer replace: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM store_offers WHERE source_kind = ?`, string(kind)); err != nil {
		return fmt.Errorf("clear store offers (%s): %w", kind, err)
	}
	now := time.Now().Unix()
	for _, o := range offers {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO store_offers
				(store_name, store_id, product_id, matched_name, generic_name,
				 price_cents, regular_price_cents, currency, valid_from, valid_to,
				 source_url, source_kind, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			o.StoreName, o.StoreID, o.ProductID, o.MatchedName, o.GenericName,
			o.PriceCents, o.RegularPriceCents, o.Currency, o.ValidFrom, o.ValidTo,
			o.SourceURL, string(kind), now); err != nil {
			return mapWriteError("insert store offer", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit offer replace: %w", err)
	}
	return nil
}

// List returns offers matching the filters, cheapest first within each
// (valid_from, store) group. Match default ("matched") keeps only
// catalogue-matched rows (product_id non-null); "all" includes unmatched.
func (r *OfferRepository) List(ctx context.Context, f domain.OfferFilters) ([]domain.StoreOffer, error) {
	where := "1 = 1"
	args := []any{}

	if f.Match == "" || f.Match == "matched" {
		where += " AND product_id IS NOT NULL"
	} else if f.Match != "all" {
		return nil, fmt.Errorf("unknown match %q — want \"matched\" or \"all\": %w", f.Match, domain.ErrValidation)
	}
	if f.From != "" {
		// An offer is "valid on or after from" while its end is at/after from;
		// an open-ended row (valid_to empty) is valid indefinitely.
		where += " AND (valid_to = '' OR valid_to >= ?)"
		args = append(args, f.From)
	}
	if f.To != "" {
		where += " AND valid_from <= ?"
		args = append(args, f.To)
	}
	if f.Store != "" {
		where += " AND store_name LIKE ?"
		args = append(args, "%"+f.Store+"%")
	}
	if f.Product != "" {
		where += " AND (matched_name LIKE ? OR generic_name LIKE ?)"
		args = append(args, "%"+f.Product+"%", "%"+f.Product+"%")
	}
	if f.CategoryID != nil {
		where += " AND product_id IN (SELECT id FROM products WHERE category_id = ?)"
		args = append(args, *f.CategoryID)
	}

	rows, err := r.db.QueryContext(ctx,
		`SELECT `+storeOfferColumns+` FROM store_offers WHERE `+where+`
		 ORDER BY valid_from, store_name, price_cents`, args...)
	if err != nil {
		return nil, fmt.Errorf("list store offers: %w", err)
	}
	defer rows.Close()

	out := []domain.StoreOffer{}
	for rows.Next() {
		o, err := scanStoreOffer(rows)
		if err != nil {
			return nil, fmt.Errorf("scan store offer: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// WatchlistProducts returns the daily job's watchlist: the top `limit`
// products by purchase frequency (count of accepted bill lines plus manual
// transaction item lines) since the `since` date (YYYY-MM-DD, inclusive). When
// the purchase history is sparse (fewer than `limit` bought products — or
// none), the list is filled to `limit` with the remaining catalogue products
// (name order), so the daily pull still has something to watch. A product
// bought in both sources has its counts summed; ties order by name.
func (r *OfferRepository) WatchlistProducts(ctx context.Context, since string, limit int) ([]domain.WatchlistProduct, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT bi.product_id, p.name, COALESCE(pnm.standard_name, ''), COALESCE(pnm.generic_name, ''), COUNT(*)
		FROM bill_items bi
		JOIN bills b ON b.id = bi.bill_id
		JOIN products p ON p.id = bi.product_id
		LEFT JOIN product_name_mappings pnm ON pnm.raw_name = p.name COLLATE NOCASE
		WHERE b.status = 'accepted' AND b.date >= ? AND COALESCE(bi.is_return, 0) = 0
		GROUP BY bi.product_id, p.name, pnm.standard_name, pnm.generic_name
		UNION ALL
		SELECT ti.product_id, p.name, COALESCE(pnm.standard_name, ''), COALESCE(pnm.generic_name, ''), COUNT(*)
		FROM transaction_items ti
		JOIN transactions t ON t.id = ti.transaction_id
		JOIN products p ON p.id = ti.product_id
		LEFT JOIN product_name_mappings pnm ON pnm.raw_name = p.name COLLATE NOCASE
		WHERE t.kind = 'expense' AND t.date >= ?
		GROUP BY ti.product_id, p.name, pnm.standard_name, pnm.generic_name`, since, since)
	if err != nil {
		return nil, fmt.Errorf("most-bought products: %w", err)
	}
	defer rows.Close()

	type agg struct {
		w   domain.WatchlistProduct
		cnt int
	}
	byID := map[int64]*agg{}
	order := []int64{}
	for rows.Next() {
		var (
			id       int64
			name     string
			standard string
			generic  string
			cnt      int
		)
		if err := rows.Scan(&id, &name, &standard, &generic, &cnt); err != nil {
			return nil, fmt.Errorf("scan most-bought product: %w", err)
		}
		a, ok := byID[id]
		if !ok {
			a = &agg{w: domain.WatchlistProduct{
				ProductID:    id,
				Name:         name,
				StandardName: standard,
				GenericName:  generic,
			}}
			byID[id] = a
			order = append(order, id)
		}
		a.cnt += cnt
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	entries := make([]*agg, 0, len(order))
	for _, id := range order {
		entries = append(entries, byID[id])
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].cnt != entries[j].cnt {
			return entries[i].cnt > entries[j].cnt
		}
		return strings.ToLower(entries[i].w.Name) < strings.ToLower(entries[j].w.Name)
	})

	out := make([]domain.WatchlistProduct, 0, limit)
	seen := map[int64]bool{}
	for _, e := range entries {
		if len(out) >= limit {
			break
		}
		out = append(out, e.w)
		seen[e.w.ProductID] = true
	}
	// Sparse (or empty) history: fill to limit with the remaining catalogue
	// products so the daily job still has something to watch.
	if len(out) < limit {
		fill, err := r.fillWatchlist(ctx, seen, limit-len(out))
		if err != nil {
			return nil, err
		}
		out = append(out, fill...)
	}
	return out, nil
}

// fillWatchlist returns catalogue products not already in the watchlist,
// name-ordered, up to `limit` — the fallback when purchase history is sparse.
func (r *OfferRepository) fillWatchlist(ctx context.Context, exclude map[int64]bool, limit int) ([]domain.WatchlistProduct, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT p.id, p.name, COALESCE(pnm.standard_name, ''), COALESCE(pnm.generic_name, '')
		FROM products p
		LEFT JOIN product_name_mappings pnm ON pnm.raw_name = p.name COLLATE NOCASE
		ORDER BY p.name COLLATE NOCASE`)
	if err != nil {
		return nil, fmt.Errorf("fill watchlist: %w", err)
	}
	defer rows.Close()

	out := []domain.WatchlistProduct{}
	for rows.Next() {
		var w domain.WatchlistProduct
		if err := rows.Scan(&w.ProductID, &w.Name, &w.StandardName, &w.GenericName); err != nil {
			return nil, fmt.Errorf("scan fill watchlist: %w", err)
		}
		if exclude[w.ProductID] {
			continue
		}
		out = append(out, w)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

func scanStoreOffer(row interface{ Scan(...any) error }) (domain.StoreOffer, error) {
	var (
		o        domain.StoreOffer
		storeID  sql.NullInt64
		prodID   sql.NullInt64
		regular  sql.NullInt64
		kind     string
		created  int64
	)
	if err := row.Scan(&o.ID, &o.StoreName, &storeID, &prodID, &o.MatchedName, &o.GenericName,
		&o.PriceCents, &regular, &o.Currency, &o.ValidFrom, &o.ValidTo, &o.SourceURL,
		&kind, &created); err != nil {
		return domain.StoreOffer{}, err
	}
	if storeID.Valid {
		o.StoreID = &storeID.Int64
	}
	if prodID.Valid {
		o.ProductID = &prodID.Int64
	}
	if regular.Valid {
		o.RegularPriceCents = &regular.Int64
	}
	o.SourceKind = domain.OfferSourceKind(kind)
	o.CreatedAt = time.Unix(created, 0).UTC()
	return o, nil
}
