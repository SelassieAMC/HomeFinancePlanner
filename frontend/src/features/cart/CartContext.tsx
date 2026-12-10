import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import type { Product } from '../../types/domain';

/**
 * CartItem is one purchase-cart line, persisted in localStorage so the cart
 * survives reloads. It snapshots the fields the offer search needs — product
 * edits after adding are not picked up (the search re-reads them server-side).
 */
export interface CartItem {
  /** Catalogue product id; 0 = free-text item (the name is typed, no product row). */
  product_id: number;
  name: string;
  brand?: string;
  unit?: string;
  quantity: number;
  currency?: string;
  last_price_cents?: number;
}

/** Stable per-item key: catalogue items key by product id, free-text items by
 *  their lower-cased trimmed name (used for dedup, quantity, removal and React
 *  keys — a free-text item's product_id is always 0). */
export function cartItemKey(item: Pick<CartItem, 'product_id' | 'name'>): string {
  return item.product_id > 0 ? `id:${item.product_id}` : `text:${item.name.trim().toLowerCase()}`;
}

interface CartContextValue {
  items: CartItem[];
  /** Upserts the product (or overrides its quantity when already present). */
  add: (product: Product, quantity?: number) => void;
  /** Adds a free-text item (no catalogue product), deduped by name. */
  addText: (name: string, brand?: string, quantity?: number) => void;
  setQuantity: (key: string, quantity: number) => void;
  remove: (key: string) => void;
  clear: () => void;
  has: (productId: number) => boolean;
  count: number;
}

// Versioned key: a future shape change bumps to .v2 instead of migrating.
const STORAGE_KEY = 'hfp.cart.v1';

const CartContext = createContext<CartContextValue | null>(null);

/** Lazy-loads the cart from localStorage; corrupt JSON starts an empty cart. */
function loadCart(): CartItem[] {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (it): it is CartItem =>
        typeof it === 'object' &&
        it !== null &&
        typeof (it as CartItem).product_id === 'number' &&
        typeof (it as CartItem).name === 'string' &&
        (it as CartItem).name.trim() !== '',
    );
  } catch {
    return []; // private mode / corrupted entry — the cart is non-critical
  }
}

/**
 * Purchase-cart state shared across pages (written from the products page,
 * read and managed on the cart page) with a localStorage write-through.
 * Storage failures (quota, private mode) are ignored — the in-memory cart
 * keeps working for the session.
 */
export function CartProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<CartItem[]>(loadCart);

  useEffect(() => {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(items));
    } catch {
      // Non-critical: keep the in-memory cart without persistence.
    }
  }, [items]);

  const add = useCallback((product: Product, quantity = 1) => {
    setItems((prev) => {
      const existing = prev.find((it) => it.product_id === product.id);
      if (existing) {
        return prev.map((it) =>
          it.product_id === product.id ? { ...it, quantity: it.quantity + quantity } : it,
        );
      }
      return [
        ...prev,
        {
          product_id: product.id,
          name: product.name,
          brand: product.brand,
          unit: product.unit,
          quantity,
          currency: product.price_currency,
          last_price_cents: product.best_price_cents,
        },
      ];
    });
  }, []);

  const addText = useCallback((name: string, brand?: string, quantity = 1) => {
    const trimmed = name.trim();
    if (!trimmed) return;
    const key = trimmed.toLowerCase();
    setItems((prev) => {
      const existing = prev.find(
        (it) => it.product_id === 0 && it.name.trim().toLowerCase() === key,
      );
      if (existing) {
        return prev.map((it) =>
          it.product_id === 0 && it.name.trim().toLowerCase() === key
            ? { ...it, quantity: it.quantity + quantity }
            : it,
        );
      }
      return [...prev, { product_id: 0, name: trimmed, brand, quantity }];
    });
  }, []);

  const setQuantity = useCallback((key: string, quantity: number) => {
    setItems((prev) =>
      quantity > 0
        ? prev.map((it) => (cartItemKey(it) === key ? { ...it, quantity } : it))
        : prev.filter((it) => cartItemKey(it) !== key),
    );
  }, []);

  const remove = useCallback((key: string) => {
    setItems((prev) => prev.filter((it) => cartItemKey(it) !== key));
  }, []);

  const clear = useCallback(() => setItems([]), []);

  const value = useMemo<CartContextValue>(
    () => ({
      items,
      add,
      addText,
      setQuantity,
      remove,
      clear,
      has: (productId: number) => items.some((it) => it.product_id === productId),
      count: items.length,
    }),
    [items, add, addText, setQuantity, remove, clear],
  );

  return <CartContext.Provider value={value}>{children}</CartContext.Provider>;
}

/** Accesses the purchase cart. Must be used below <CartProvider>. */
export function useCart(): CartContextValue {
  const ctx = useContext(CartContext);
  if (!ctx) throw new Error('useCart must be used inside <CartProvider>');
  return ctx;
}