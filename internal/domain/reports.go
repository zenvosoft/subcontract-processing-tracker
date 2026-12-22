package domain

import (
	"sort"
	"time"

	"zenvosoft.com/subcontract-processing-tracker/internal/platform/store"
)

// Dashboard is what needs attention now.
type Dashboard struct {
	Ready, ReadyLate  int
	Away, AwayValue   float64 // pieces and their cost
	Late              []ShipmentRow
	Queue             []ReceiptRow
	QueueLate         int
	Hold              []LotRow
	Approvals         []ApprovalRow // expired or about to expire, with lots or shipments open
	Queries           []InvoiceRow
	Unbalanced        []Lot
	AtProcessor       []AtProcessor
	InspectionMaxDays int64
}

// AtProcessor is what one processor holds.
type AtProcessor struct {
	Processor Processor
	Pieces    int64
	Value     float64
	Shipments int
	Oldest    time.Time
}

// InvoiceRow is an invoice with its shipment and processor.
type InvoiceRow struct {
	Invoice
	Shipment  Shipment
	Processor Processor
}

func (s *Service) invoiceRows(tx *store.Tx, keep func(Invoice) bool) []InvoiceRow {
	var out []InvoiceRow
	for _, i := range s.invoices.List(tx, keep) {
		r := InvoiceRow{Invoice: i}
		r.Shipment, _ = s.shipments.Get(tx, i.ShipmentID)
		r.Processor, _ = s.processors.Get(tx, i.ProcessorID)
		out = append(out, r)
	}
	return out
}

// Invoices lists invoices, newest first. state "" means all.
func (s *Service) Invoices(state string) ([]InvoiceRow, error) {
	var out []InvoiceRow
	err := s.db.View(func(tx *store.Tx) error {
		out = s.invoiceRows(tx, func(i Invoice) bool { return state == "" || i.Status == state })
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	return out, err
}

// DashboardData collects the figures of the dashboard.
func (s *Service) DashboardData() (Dashboard, error) {
	var d Dashboard
	err := s.db.View(func(tx *store.Tx) error {
		cfg := s.config(tx)
		d.InspectionMaxDays = cfg.InspectionMax
		for _, l := range s.lots.List(tx, nil) {
			if !l.Balanced() {
				d.Unbalanced = append(d.Unbalanced, l)
			}
			if l.Hold > 0 {
				d.Hold = append(d.Hold, s.lotRow(tx, l))
			}
			if !l.Cancelled && l.ToSend+l.ToRework > 0 {
				d.Ready++
				if s.lotRow(tx, l).TooLate() {
					d.ReadyLate++
				}
			}
		}
		at := map[int64]*AtProcessor{}
		for _, x := range s.shipmentRows(tx, Shipment.Away) {
			if x.Late() {
				d.Late = append(d.Late, x)
			}
			a := at[x.ProcessorID]
			if a == nil {
				a = &AtProcessor{Processor: x.Processor, Oldest: x.SentOn}
				at[x.ProcessorID] = a
			}
			a.Pieces += x.Missing
			a.Value += x.Value
			a.Shipments++
			if x.SentOn.Before(a.Oldest) {
				a.Oldest = x.SentOn
			}
			d.Away += float64(x.Missing)
			d.AwayValue += x.Value
		}
		for _, a := range at {
			d.AtProcessor = append(d.AtProcessor, *a)
		}
		d.Queue = s.receiptRows(tx, func(r Receipt) bool { return !r.Inspected })
		for _, r := range d.Queue {
			if int64(r.Waiting()) > cfg.InspectionMax {
				d.QueueLate++
			}
		}
		limit := Today().AddDate(0, 0, int(cfg.ApprovalWarn))
		for _, a := range s.approvalRows(tx, func(a Approval) bool { return !a.Withdrawn && !a.ValidUntil.After(limit) }) {
			if a.Processor.Active && a.Process.Active {
				d.Approvals = append(d.Approvals, a)
			}
		}
		d.Queries = s.invoiceRows(tx, func(i Invoice) bool { return i.Status == InvoiceQuery })
		return nil
	})
	sort.SliceStable(d.Late, func(a, b int) bool { return d.Late[a].Due.Before(d.Late[b].Due) })
	sort.SliceStable(d.Queue, func(a, b int) bool { return d.Queue[a].On.Before(d.Queue[b].On) })
	sort.SliceStable(d.AtProcessor, func(a, b int) bool { return d.AtProcessor[a].Value > d.AtProcessor[b].Value })
	return d, err
}

// Score rates one processor over a period.
type Score struct {
	Processor  Processor
	Due        int     // lines whose first due date is in the period and settled or passed
	OnTime     int     // of these, completely back on or before the first due date
	Back       int     // of these, completely back
	turn       int     // calendar days of the lines that are back
	Inspected  int64   // pieces inspected in the period
	Rejected   int64   // of these, rejected
	Lost       int64   // pieces lost on the lines due in the period
	CountDiffs int     // receipts in the period where our count differs from the delivery note
	Spend      float64 // invoices dated in the period, rejected ones excluded
}

func share(part, whole float64) float64 {
	if whole == 0 {
		return 0
	}
	return part / whole * 100
}

// OnTimePct is on time / due x 100.
func (r Score) OnTimePct() float64 { return share(float64(r.OnTime), float64(r.Due)) }

// RejectPct is rejected / inspected x 100.
func (r Score) RejectPct() float64 { return share(float64(r.Rejected), float64(r.Inspected)) }

// Turnaround is the average number of calendar days from sending to the last piece back.
func (r Score) Turnaround() float64 {
	if r.Back == 0 {
		return 0
	}
	return float64(r.turn) / float64(r.Back)
}

// ReasonCount is the pieces rejected for one reason.
type ReasonCount struct {
	Reason string
	Pieces int64
}

// Scorecard rates all processors with activity between from and to (exclusive).
// A line that is still out after its due date counts as late, so a processor
// cannot look better by not delivering.
func (s *Service) Scorecard(from, to time.Time) ([]Score, []ReasonCount, error) {
	rows, reasons := map[int64]*Score{}, map[string]int64{}
	in := func(t time.Time) bool { return !t.Before(from) && t.Before(to) }
	err := s.db.View(func(tx *store.Tx) error {
		get := func(id int64) *Score {
			if rows[id] == nil {
				p, _ := s.processors.Get(tx, id)
				rows[id] = &Score{Processor: p}
			}
			return rows[id]
		}
		sent := map[int64]Shipment{}
		for _, x := range s.shipments.List(tx, func(x Shipment) bool { return !x.SentOn.IsZero() }) {
			sent[x.ID] = x
		}
		for _, l := range s.lines.List(tx, nil) {
			x, ok := sent[l.ShipmentID]
			if !ok || !in(x.FirstDue) {
				continue
			}
			back := l.Received == l.Qty
			if !back && l.Lost == 0 && !x.FirstDue.Before(Today()) {
				continue // still in time
			}
			r := get(x.ProcessorID)
			r.Due++
			r.Lost += l.Lost
			if back {
				r.Back++
				r.turn += days(x.SentOn, l.BackOn)
				if !midnight(l.BackOn).After(midnight(x.FirstDue)) {
					r.OnTime++
				}
			}
		}
		for _, v := range s.receipts.List(tx, nil) {
			id := sent[v.ShipmentID].ProcessorID
			if in(v.On) && v.CountDiff() != 0 {
				get(id).CountDiffs++
			}
			if v.Inspected && in(v.InspectedAt) {
				r := get(id)
				r.Inspected += v.Qty
				r.Rejected += v.Rejected
				if v.Rejected > 0 {
					reasons[v.Reason] += v.Rejected
				}
			}
		}
		for _, i := range s.invoices.List(tx, func(i Invoice) bool { return i.Status != InvoiceRejected && in(i.On) }) {
			get(i.ProcessorID).Spend += i.Amount
		}
		return nil
	})
	out := make([]Score, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Processor.Code < out[b].Processor.Code })
	why := make([]ReasonCount, 0, len(reasons))
	for k, n := range reasons {
		why = append(why, ReasonCount{k, n})
	}
	sort.Slice(why, func(a, b int) bool {
		return why[a].Pieces > why[b].Pieces || why[a].Pieces == why[b].Pieces && why[a].Reason < why[b].Reason
	})
	return out, why, err
}
