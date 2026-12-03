import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { schedulesApi } from '../../api/schedules';
import { useAsync } from '../../hooks/useAsync';
import { todayISO } from '../../lib/date';
import type { ScheduleKind, ScheduleRunView } from '../../types/domain';
import { Button, ConfirmDialog, IconBell } from '../ui';

// The header's due-soon bell: pending scheduled-action occurrences due
// today, tomorrow or overdue — strictly more aggressive than the dashboard's
// "Coming up" card (7-day window) and app-wide rather than dashboard-scoped.
// One click applies (with the same confirm-first nudge), dismiss acknowledges;
// virtual bag kinds apply themselves on the due date and carry no buttons.

const VIRTUAL_KINDS: readonly ScheduleKind[] = ['bag_funding', 'bag_rebalance'];

const KIND_KEYS: Record<ScheduleKind, string> = {
  bag_funding: 'kind.bag_funding',
  bag_rebalance: 'kind.bag_rebalance',
  account_transfer: 'kind.transfer',
  transaction: 'kind.transaction',
  purchase: 'kind.purchase',
};

/** Virtual = applies itself, EXCEPT a cross-account funding (which also writes
 *  a real transfer and waits for a click), mirroring the Schedules register. */
function isVirtual(run: ScheduleRunView): boolean {
  return (
    VIRTUAL_KINDS.includes(run.kind) &&
    !(run.kind === 'bag_funding' && run.schedule.account_id !== undefined)
  );
}

/** The day after `today`, YYYY-MM-DD — the far edge of the due window. */
function tomorrow(today: string): string {
  const d = new Date(`${today}T00:00:00`);
  d.setDate(d.getDate() + 1);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(
    d.getDate(),
  ).padStart(2, '0')}`;
}

function dueLabelKey(due: string, today: string): string {
  if (due < today) return 'due.overdue';
  if (due === today) return 'due.today';
  return 'due.tomorrow';
}

export function NotificationBell() {
  const { t } = useTranslation('notifications');
  const today = todayISO();
  const runs = useAsync(
    () => schedulesApi.runs({ status: ['pending'], due_to: tomorrow(today), limit: 50 }),
    [],
  );
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [confirmApply, setConfirmApply] = useState<ScheduleRunView | null>(null);
  const [error, setError] = useState<string | null>(null);
  const ref = useRef<HTMLDivElement>(null);

  // Silent refresh so the badge stays honest over a long-lived session (the
  // scheduler materializes lazily on reads — no server push).
  const reload = runs.reload;
  useEffect(() => {
    const id = setInterval(() => void reload(), 60_000);
    return () => clearInterval(id);
  }, [reload]);

  // Close on outside click / Escape, like the avatar menu.
  useEffect(() => {
    if (!open) return;
    const onClick = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false);
    };
    document.addEventListener('mousedown', onClick);
    window.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onClick);
      window.removeEventListener('keydown', onKey);
    };
  }, [open]);

  const rows = useMemo(() => {
    return (runs.data ?? [])
      .filter((r) => r.due_date <= tomorrow(today))
      .sort((a, b) => a.due_date.localeCompare(b.due_date));
  }, [runs.data, today]);

  function toggle() {
    setOpen((o) => {
      // Opening refetches so the badge and list are fresh on sight.
      if (!o) void runs.reload();
      return !o;
    });
  }

  async function dismiss(run: ScheduleRunView) {
    setBusy(true);
    setError(null);
    try {
      await schedulesApi.dismissRun(run.id);
      await runs.reload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('error'));
    } finally {
      setBusy(false);
    }
  }

  async function handleApplyConfirm() {
    if (!confirmApply) return;
    setBusy(true);
    setError(null);
    try {
      await schedulesApi.applyRun(confirmApply.id);
      setConfirmApply(null);
      await runs.reload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('error'));
    } finally {
      setBusy(false);
    }
  }

  const count = rows.length;
  const ariaLabel = count > 0 ? t('bellCount', { count }) : t('bell');

  return (
    <div className="notif-slot" ref={ref}>
      <button
        type="button"
        className="notif-btn"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={ariaLabel}
        onClick={toggle}
      >
        <IconBell />
        {count > 0 && (
          <span className="notif-badge" aria-hidden="true">
            {count > 99 ? '99+' : count}
          </span>
        )}
      </button>

      {open && (
        <div className="notif-menu" role="menu" aria-label={t('title')}>
          <div className="notif-head">{t('title')}</div>
          {runs.error ? (
            <p className="hint-text">{runs.error.message}</p>
          ) : rows.length === 0 ? (
            <p className="notif-empty">{t('empty')}</p>
          ) : (
            <ul className="notif-list">
              {rows.map((run) => {
                const danger = run.due_date < today;
                return (
                  <li key={run.id} className="notif-row">
                    <span className={danger ? 'notif-dot danger' : 'notif-dot'} aria-hidden="true" />
                    <div className="notif-body">
                      <span className="notif-name">{run.action_name}</span>
                      <span className="notif-sub">
                        {t(dueLabelKey(run.due_date, today))} · {t(KIND_KEYS[run.kind])}
                      </span>
                    </div>
                    {isVirtual(run) ? (
                      <span className="notif-auto">{t('applies_itself')}</span>
                    ) : (
                      <div className="notif-actions">
                        <Button
                          variant="primary"
                          role="menuitem"
                          className="btn-sm"
                          disabled={busy}
                          onClick={() => {
                            setError(null);
                            setConfirmApply(run);
                          }}
                        >
                          {run.kind === 'purchase' ? t('done') : t('apply')}
                        </Button>
                        <Button
                          variant="ghost"
                          role="menuitem"
                          className="btn-sm"
                          disabled={busy}
                          onClick={() => void dismiss(run)}
                        >
                          {t('dismiss')}
                        </Button>
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
          <div className="notif-foot">
            <Link to="/planning?tab=schedules" onClick={() => setOpen(false)}>
              {t('viewAll')}
            </Link>
          </div>
        </div>
      )}

      {confirmApply && (
        <ConfirmDialog
          title={t('confirmTitle')}
          message={
            confirmApply.kind === 'purchase'
              ? t('confirmDone', { name: confirmApply.action_name })
              : t('confirmApply', { name: confirmApply.action_name })
          }
          confirmLabel={t('confirmOk')}
          cancelLabel={t('confirmCancel')}
          busy={busy}
          danger={false}
          error={error}
          onCancel={() => {
            setConfirmApply(null);
            setError(null);
          }}
          onConfirm={handleApplyConfirm}
        />
      )}
    </div>
  );
}
