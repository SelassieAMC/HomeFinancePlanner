import { apiClient } from './client';
import type { StoreOffer, OfferRunState } from '../types/domain';

const BASE = '/api/v1/offers';

/** Filters for GET /offers; from/to bound the validity overlap (YYYY-MM-DD),
 *  match defaults to "matched" (catalogue-matched rows only). */
export interface OfferFilters {
  from?: string;
  to?: string;
  store?: string;
  category?: number;
  product?: string;
  match?: 'matched' | 'all';
}

export const offersApi = {
  /** The stored snapshot, filtered (default matched, today..today+6 window). */
  list: (filters: OfferFilters = {}) => {
    const qs = new URLSearchParams();
    if (filters.from) qs.set('from', filters.from);
    if (filters.to) qs.set('to', filters.to);
    if (filters.store) qs.set('store', filters.store);
    if (filters.category !== undefined) qs.set('category', String(filters.category));
    if (filters.product) qs.set('product', filters.product);
    if (filters.match) qs.set('match', filters.match);
    const q = qs.toString();
    return apiClient.get<StoreOffer[]>(`${BASE}${q ? `?${q}` : ''}`);
  },
  /** The run marker: last refresh timestamp + last failure. */
  status: () => apiClient.get<OfferRunState>(`${BASE}/status`),
  /** Enqueue one pull now (single-flight; runs in the background). */
  refresh: () => apiClient.post<{ scheduled: boolean }>(`${BASE}/refresh`, {}),
};
