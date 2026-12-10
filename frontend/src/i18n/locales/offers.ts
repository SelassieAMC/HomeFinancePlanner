// Namespace: offers. The dashboard "Today's offers" card + modal (the daily
// offers job's snapshot). Keys must exist in all three languages (parity is
// checked by tools/check-i18n.mjs).
import type { LocaleBundle } from '../core';

export const offers: LocaleBundle = {
  en: {
    card: {
      title: "Today's offers",
      loading: 'Looking for offers…',
      updated: 'Updated {{when}}',
      neverRun: 'Not refreshed yet',
      lastFailed: 'Last refresh failed: {{error}}',
      refresh: 'Refresh now',
      refreshing: 'Scheduling…',
      refreshScheduled: 'Refresh scheduled — it runs in the background and appears here when done.',
      refreshFailed: 'Could not start the refresh.',
      empty: 'No offers valid today yet.',
      count_one: '{{count}} offer is valid today',
      count_other: '{{count}} offers are valid today',
      viewAll: 'View all ({{total}})',
    },
    row: {
      until: 'until {{date}}',
      untilOpen: 'open-ended',
      flyer: 'View flyer',
    },
    dialog: {
      title: 'Offers this week',
      storePlaceholder: 'Filter by store…',
      productPlaceholder: 'Filter by product…',
      matchedOnly: 'Only my products',
      empty: 'No offers match the filters.',
      close: 'Close',
    },
  },
  de: {
    card: {
      title: 'Angebote heute',
      loading: 'Suche nach Angeboten…',
      updated: 'Aktualisiert {{when}}',
      neverRun: 'Noch nicht aktualisiert',
      lastFailed: 'Letzte Aktualisierung fehlgeschlagen: {{error}}',
      refresh: 'Jetzt aktualisieren',
      refreshing: 'Wird eingeplant…',
      refreshScheduled: 'Aktualisierung eingeplant — sie läuft im Hintergrund und erscheint hier, wenn sie fertig ist.',
      refreshFailed: 'Aktualisierung konnte nicht gestartet werden.',
      empty: 'Heute noch keine gültigen Angebote.',
      count_one: '{{count}} Angebot ist heute gültig',
      count_other: '{{count}} Angebote sind heute gültig',
      viewAll: 'Alle anzeigen ({{total}})',
    },
    row: {
      until: 'bis {{date}}',
      untilOpen: 'ohne Ende',
      flyer: 'Prospekt ansehen',
    },
    dialog: {
      title: 'Angebote diese Woche',
      storePlaceholder: 'Nach Markt filtern…',
      productPlaceholder: 'Nach Produkt filtern…',
      matchedOnly: 'Nur meine Produkte',
      empty: 'Keine Angebote entsprechen den Filtern.',
      close: 'Schließen',
    },
  },
  es: {
    card: {
      title: 'Ofertas de hoy',
      loading: 'Buscando ofertas…',
      updated: 'Actualizado {{when}}',
      neverRun: 'Aún no actualizado',
      lastFailed: 'La última actualización falló: {{error}}',
      refresh: 'Actualizar ahora',
      refreshing: 'Programando…',
      refreshScheduled: 'Actualización programada — se ejecuta en segundo plano y aparecerá aquí al terminar.',
      refreshFailed: 'No se pudo iniciar la actualización.',
      empty: 'Aún no hay ofertas válidas hoy.',
      count_one: '{{count}} oferta es válida hoy',
      count_other: '{{count}} ofertas son válidas hoy',
      viewAll: 'Ver todas ({{total}})',
    },
    row: {
      until: 'hasta {{date}}',
      untilOpen: 'sin fecha límite',
      flyer: 'Ver folleto',
    },
    dialog: {
      title: 'Ofertas esta semana',
      storePlaceholder: 'Filtrar por tienda…',
      productPlaceholder: 'Filtrar por producto…',
      matchedOnly: 'Solo mis productos',
      empty: 'Ninguna oferta coincide con los filtros.',
      close: 'Cerrar',
    },
  },
};
