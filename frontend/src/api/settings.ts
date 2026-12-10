import { apiClient } from './client';
import type { AIProvider, AIProviderType } from '../types/domain';

const BASE = '/api/v1/settings';

export interface AIProviderInput {
  id?: string;
  type: AIProviderType;
  base_url?: string;
  api_key?: string; // empty keeps the stored key
  model: string;
  default_for_bills?: boolean;
  default_for_search?: boolean;
}

export interface ConnectionTestResult {
  ok: boolean;
  error?: string;
}

export const settingsApi = {
  listAIProviders: () => apiClient.get<AIProvider[]>(`${BASE}/ai`),
  saveAIProviders: (providers: AIProviderInput[]) =>
    apiClient.put<AIProvider[]>(`${BASE}/ai`, providers),
  testAIProvider: (id: string) =>
    apiClient.post<ConnectionTestResult>(`${BASE}/ai/test/${encodeURIComponent(id)}`, {}),
  getBaseCurrency: () => apiClient.get<{ currency: string }>(`${BASE}/currency`),
  saveBaseCurrency: (currency: string) =>
    apiClient.put<{ currency: string }>(`${BASE}/currency`, { currency }),
  getRegion: () => apiClient.get<{ region: string }>(`${BASE}/region`),
  saveRegion: (region: string) =>
    apiClient.put<{ region: string }>(`${BASE}/region`, { region }),
  getFlyerUrl: () => apiClient.get<{ url: string }>(`${BASE}/flyer-url`),
  saveFlyerUrl: (url: string) =>
    apiClient.put<{ url: string }>(`${BASE}/flyer-url`, { url }),
};