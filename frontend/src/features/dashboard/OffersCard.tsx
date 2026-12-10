import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Card, Dialog, ErrorMessage } from '../../components/ui';
import { offersApi } from '../../api/offers';
import { useAsync } from '../../hooks/useAsync';
import { todayISO } from '../../lib/date';
import { formatCents } from '../../lib/money';
import i18n from '../../i18n';
import { intlLocale } from '../../i18n/core';
import type { StoreOffer } from '../../types/domain';

/** ISO YYYY-MM-DD plus a whole number of days. */
function plusDays(iso: string, days: number): string {
  const d = new Date(`${iso}T00:00:00`);
  d.setDate(d.getDate() + days);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

/** Whether an offer is valid on the given day (an empty valid_to is open-ended). */
function validOn(offer: StoreOffer, day: string): boolean {
  return offer.valid_from <= day && (offer.valid_to === '' || offer.valid_to >= day);
}

/** "−20%" when a regular price makes the offer a real discount, else "". */
function discountLabel(offer: StoreOffer): string {
  if (!offer.regular_price_cents || offer.regular_price_cents <= offer.price_cents) return '';
  const pct = Math.round(((offer.regular_price_cents - offer.price_cents) / offer.regular_price_cents) * 100);
  return `−${pct}%`;
}

/** A locale-aware relative age for the run marker ("3 hours ago"), null when
 *  the timestamp is unparseable. */
const rtf = () => new Intl.RelativeTimeFormat(intlLocale(i18n.language), { numeric: 'auto' });
function relativeAge(iso: string): string | null {
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return null;
  const diffSec = Math.round((t - Date.now()) / 1000);
  const abs = Math.abs(diffSec);
  if (abs < 60) return rtf().format(Math.round(diffSec), 'second');
  if (abs < 3600) return rtf().format(Math.round(diffSec / 60), 'minute');
  if (abs < 86400) return rtf().format(Math.round(diffSec / 3600), 'hour');
  return rtf().format(Math.round(diffSec / 86400), 'day');
}

/**
 * The dashboard's "Today's offers" card: the periodic job's advertised-offer
 * snapshot, matched to the catalogue. It stays visible while the snapshot has
 * never been refreshed (so a fresh install can trigger the first pull), when a
 * refresh is due, or when offers are valid today; otherwise it hides. Opens a
 * modal listing the week's offers with a store/product filter, a matched-only
 * toggle, and a "View flyer" link per row.
 */
export function OffersCard() {
  const { t } = useTranslation('offers');
  const today = todayISO();
  // The wider window is fetched once (cheap — a snapshot of ≤ a few hundred
  // rows); the card and the modal both read from it.
  const window = useAsync(
    () => offersApi.list({ from: today, to: plusDays(today, 6), match: 'all' }),
    [today],
  );
  const status = useAsync(() => offersApi.status(), []);
  const [open, setOpen] = useState(false);
  const [storeFilter, setStoreFilter] = useState('');
  const [productFilter, setProductFilter] = useState('');
  const [matchedOnly, setMatchedOnly] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const [refreshScheduled, setRefreshScheduled] = useState(false);

  const all = useMemo(() => window.data ?? [], [window.data]);
  const todayRows = useMemo(() => all.filter((o) => validOn(o, today)), [all, today]);
  const matchedToday = todayRows.filter((o) => o.product_id != null);

  const visible = useMemo(() => {
    const store = storeFilter.trim().toLowerCase();
    const product = productFilter.trim().toLowerCase();
    return all.filter((o) => {
      if (matchedOnly && o.product_id == null) return false;
      if (store && !o.store_name.toLowerCase().includes(store)) return false;
      if (product) {
        const hay = `${o.matched_name} ${o.generic_name ?? ''}`.toLowerCase();
        if (!hay.includes(product)) return false;
      }
      return true;
    });
  }, [all, storeFilter, productFilter, matchedOnly]);

  async function handleRefresh() {
    setRefreshing(true);
    setRefreshError(null);
    setRefreshScheduled(false);
    try {
      await offersApi.refresh();
      setRefreshScheduled(true);
      window.reload();
      status.reload();
    } catch (err) {
      setRefreshError(err instanceof Error ? err.message : t('card.refreshFailed'));
    } finally {
      setRefreshing(false);
    }
  }

  if (window.loading) {
    return (
      <Card title={t('card.title')} className="insights-card">
        <p className="hint-text">{t('card.loading')}</p>
      </Card>
    );
  }
  if (window.error) {
    return (
      <Card title={t('card.title')} className="insights-card">
        <ErrorMessage message={window.error.message} />
      </Card>
    );
  }

  const runState = status.data;
  const neverRun = runState == null || runState.last_run === '';
  const lastFailed = runState != null && !!runState.last_error;
  // Visible when there is something to show today, or the snapshot has never
  // been refreshed (a fresh install needs the button), or the last pull failed.
  if (matchedToday.length === 0 && !neverRun && !lastFailed) return null;

  const updatedLabel = runState?.last_run
    ? t('card.updated', { when: relativeAge(runState.last_run) ?? '' })
    : t('card.neverRun');

  const rowEl = (offer: StoreOffer) => {
    const discount = discountLabel(offer);
    const name = offer.generic_name || offer.matched_name;
    return (
      <div key={offer.id} className="insight-row">
        <span className="badge">{offer.store_name}</span>
        <div className="insight-body">
          <span className="insight-message">{name}</span>
          <span className="hint-inline">
            {formatCents(offer.price_cents, offer.currency)}
            {discount && (
              <>
                {' · '}
                <s>{formatCents(offer.regular_price_cents ?? 0, offer.currency)}</s>
                {` ${discount}`}
              </>
            )}
            {' · '}
            {offer.valid_to === '' ? t('row.untilOpen') : t('row.until', { date: offer.valid_to })}
          </span>
        </div>
        {offer.source_url && (
          <a className="flyer-link" href={offer.source_url} target="_blank" rel="noreferrer">
            {t('row.flyer')}
          </a>
        )}
      </div>
    );
  };

  return (
    <>
      <Card title={t('card.title')} className="insights-card">
        <p className="hint-text">{updatedLabel}</p>
        {lastFailed && (
          <div className="bill-warning">{t('card.lastFailed', { error: runState?.last_error ?? '' })}</div>
        )}
        {runState?.flyer_error && (
          <div className="bill-warning">{t('card.flyerFailed', { error: runState.flyer_error })}</div>
        )}
        {refreshScheduled && <div className="hint-banner">{t('card.refreshScheduled')}</div>}
        {refreshError && <ErrorMessage message={refreshError} />}

        {matchedToday.length === 0 ? (
          <p className="hint-text">{t('card.empty')}</p>
        ) : (
          <>
            <p className="hint-text">{t('card.count', { count: matchedToday.length })}</p>
            <div className="insight-list">{matchedToday.slice(0, 5).map(rowEl)}</div>
          </>
        )}

        <div className="camera-row">
          <Button variant="secondary" disabled={refreshing} onClick={() => void handleRefresh()}>
            {refreshing ? t('card.refreshing') : t('card.refresh')}
          </Button>
          {matchedToday.length > 0 && (
            <Button variant="ghost" onClick={() => setOpen(true)}>
              {t('card.viewAll', { total: todayRows.length })}
            </Button>
          )}
        </div>
      </Card>

      {open && (
      <Dialog title={t('dialog.title')} wide onClose={() => setOpen(false)}>
        <div className="form-row offers-filters">
          <input
            value={storeFilter}
            placeholder={t('dialog.storePlaceholder')}
            onChange={(e) => setStoreFilter(e.target.value)}
            aria-label={t('dialog.storePlaceholder')}
          />
          <input
            value={productFilter}
            placeholder={t('dialog.productPlaceholder')}
            onChange={(e) => setProductFilter(e.target.value)}
            aria-label={t('dialog.productPlaceholder')}
          />
          <label className="default-radio">
            {t('dialog.matchedOnly')}
            <input
              type="checkbox"
              checked={matchedOnly}
              onChange={(e) => setMatchedOnly(e.target.checked)}
            />
          </label>
        </div>

        {visible.length === 0 ? (
          <p className="hint-text">{t('dialog.empty')}</p>
        ) : (
          <div className="insight-list">{visible.map(rowEl)}</div>
        )}

        <div className="dialog-actions">
          <Button variant="secondary" onClick={() => setOpen(false)}>
            {t('dialog.close')}
          </Button>
        </div>
      </Dialog>
      )}
    </>
  );
}
