package service

import (
	"context"
	"time"

	"github.com/riverqueue/river"
)

// DailyOffersArgs is the periodic daily-offers pull (no payload — the job is
// single-flight via River's unique options).
type DailyOffersArgs struct{}

func (DailyOffersArgs) Kind() string { return "daily_offers" }

// DailyOffersWorker runs one daily pull. It returns the service error so a
// failed run retries with River's LLM-aware backoff; the previous snapshot
// stays untouched until a run succeeds (Replace runs only on success).
type DailyOffersWorker struct {
	river.WorkerDefaults[DailyOffersArgs]
	svc *OfferService
}

func NewDailyOffersWorker(svc *OfferService) *DailyOffersWorker {
	return &DailyOffersWorker{svc: svc}
}

func (w *DailyOffersWorker) Work(ctx context.Context, job *river.Job[DailyOffersArgs]) error {
	today := time.Now().Format("2006-01-02")
	return w.svc.RunDaily(ctx, today)
}

// DailyOffersSchedule is the daily trigger: the next run is hour:minute local
// on the current day when that time is still ahead, else the next day — so a
// boot at any hour lands on the next 06:00 rather than firing immediately.
type DailyOffersSchedule struct {
	Hour   int
	Minute int
}

func (s DailyOffersSchedule) Next(t time.Time) time.Time {
	next := time.Date(t.Year(), t.Month(), t.Day(), s.Hour, s.Minute, 0, 0, t.Location())
	if !next.After(t) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
