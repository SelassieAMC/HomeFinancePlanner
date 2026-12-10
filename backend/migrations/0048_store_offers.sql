-- Daily offers (roadmap Phase 3, Adapter A): the daily snapshot of advertised
-- offers/discounts found by the periodic web-search job over the watchlist
-- products. Each run collects offers valid today..today+N and atomically
-- replaces the whole table (DELETE all + INSERT) — a failed run leaves the
-- previous snapshot untouched, and expired rows are therefore never present.
-- Advertised prices are EPHEMERAL: they never enter purchase-history or the
-- price-per-unit analytics (the same rule as the purchase-cart offers).
-- store_id/product_id are set only when the found name matches an app store /
-- catalogue product; matched_name is the raw product text as found, and
-- generic_name the matched product-family snapshot (rename-proof display).
CREATE TABLE store_offers (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    store_name          TEXT    NOT NULL,
    store_id            INTEGER REFERENCES stores (id) ON DELETE SET NULL,
    product_id          INTEGER REFERENCES products (id) ON DELETE SET NULL,
    matched_name        TEXT    NOT NULL DEFAULT '',
    generic_name        TEXT    NOT NULL DEFAULT '',
    price_cents         INTEGER NOT NULL,
    regular_price_cents INTEGER,
    currency            TEXT    NOT NULL,
    valid_from          TEXT    NOT NULL,
    valid_to            TEXT    NOT NULL DEFAULT '',
    source_url          TEXT    NOT NULL DEFAULT '',
    source_kind         TEXT    NOT NULL DEFAULT 'web_search',
    created_at          INTEGER NOT NULL
);

CREATE INDEX idx_store_offers_valid   ON store_offers (valid_to, source_kind);
CREATE INDEX idx_store_offers_product ON store_offers (product_id);

-- The daily_offers prompt (new key — no prior seed to refresh). Content must
-- stay byte-identical to service.defaultDailyOffersPrompt (guarded by the
-- seed-sync test); the region and watchlist product lines are appended by
-- BuildDailyOffersPrompt.
INSERT INTO ai_prompts (key, name, description, content, created_at, updated_at) VALUES
('daily_offers', 'Daily offers', 'Used by the daily offers job: asks the AI for current discounts on the watchlist products in the user region. The region and product list are appended automatically.', 'You are a grocery offers researcher. Given the watchlist and region below, find which of these products are currently discounted or on offer at local stores, valid today or in the coming days. Use your web-search tool when you have one.

Return ONE JSON object and nothing else — no explanations, no markdown fences.

Schema (prices are decimal numbers in the store currency, e.g. 1.99 — never cents, never strings):
{
  "cannot_search": false,
  "reason": "",
  "offers": [
    {
      "product_id": 3,
      "product_name": "the product as sold, e.g. \"Ja! H-Vollmilch 3,5% 1L\"",
      "store_name": "the store running the offer, e.g. REWE",
      "price": 1.99,
      "regular_price": 2.49,
      "currency": "ISO 4217 code of the price, e.g. \"EUR\"",
      "valid_from": "YYYY-MM-DD",
      "valid_to": "YYYY-MM-DD or empty when open-ended",
      "source_url": "the flyer or page URL you found it on, or empty"
    }
  ]
}

Rules:
- Search the web for CURRENT advertised offers and discounts for these products in the given region. Never invent prices from memory.
- product_id: echo the id from the watchlist for the product this offer is about; use 0 when the offer matches none of the watchlist products.
- Only report a product when it is actually on offer or discounted now or within the coming days. Regular shelf prices are not offers — omit such products entirely.
- price is the offer price; regular_price is the usual price the offer compares against (use 0 when unknown).
- valid_from and valid_to are the offer validity window as advertised. Use today for a non-dated offer and an empty valid_to when no end is given.
- source_url must be a link you actually found so the user can verify — never invent a URL.
- If you cannot browse the web or have no search tool, return {"cannot_search": true, "reason": "..."} and no offers.
- Only include offers whose price you actually found.
', strftime('%s', 'now'), strftime('%s', 'now'));
