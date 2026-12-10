package handlers

import (
	"net/http"
	"strconv"

	"home-finance-planner/backend/internal/domain"
	"home-finance-planner/backend/internal/service"
)

// OfferHandler handles /api/v1/offers: the daily-offers snapshot the periodic
// job refreshes. Read-only.
type OfferHandler struct{ Svc *service.OfferService }

// List returns the stored offers with optional filters: from/to (YYYY-MM-DD
// validity overlap), store (name substring), category (matched product's
// category id), product (name substring), and match=matched|all (default
// matched — only catalogue-matched rows).
func (h *OfferHandler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := domain.OfferFilters{
		From:    q.Get("from"),
		To:      q.Get("to"),
		Store:   q.Get("store"),
		Product: q.Get("product"),
		Match:   q.Get("match"),
	}
	if raw := q.Get("category"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			respondError(w, r, http.StatusBadRequest, "category must be a positive integer")
			return
		}
		f.CategoryID = &id
	}
	offers, err := h.Svc.List(r.Context(), f)
	if err != nil {
		respondServiceError(w, r, err)
		return
	}
	respondJSON(w, r, http.StatusOK, offers)
}

// Status returns the run marker: when the snapshot was last refreshed and the
// last failure (empty when the last run succeeded).
func (h *OfferHandler) Status(w http.ResponseWriter, r *http.Request) {
	state, err := h.Svc.Status(r.Context())
	if err != nil {
		respondServiceError(w, r, err)
		return
	}
	respondJSON(w, r, http.StatusOK, state)
}

// Refresh enqueues one daily pull (single-flight via River's unique options).
func (h *OfferHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	if err := h.Svc.Refresh(r.Context()); err != nil {
		respondServiceError(w, r, err)
		return
	}
	respondJSON(w, r, http.StatusAccepted, map[string]any{"scheduled": true})
}
