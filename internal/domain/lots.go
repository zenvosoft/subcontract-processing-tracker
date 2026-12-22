package domain

import (
	"fmt"
	"sort"
	"time"

	"zenvosoft.com/subcontract-processing-tracker/internal/platform/audit"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/fault"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/store"
)

// LotRow is a lot with its process.
type LotRow struct {
	Lot
	Process Process
	SendBy  time.Time // latest day to send; zero when no processor is approved
	Free    int64     // new pieces that are on no draft
	FreeRe  int64     // rework pieces that are on no draft
	Options []string  // codes of the processors that may take it today
}

// TooLate reports whether the pieces can no longer be back in time.
func (r LotRow) TooLate() bool { return !r.SendBy.IsZero() && r.SendBy.Before(Today()) }

// drafted counts the pieces of a lot on draft shipments.
func (s *Service) drafted(tx *store.Tx, lotID int64, rework bool) int64 {
	n := int64(0)
	for _, l := range s.lines.List(tx, func(l Line) bool { return l.LotID == lotID && l.Rework == rework }) {
		if x, err := s.shipments.Get(tx, l.ShipmentID); err == nil && x.Status == ShipDraft {
			n += l.Qty
		}
	}
	return n
}

// lotRow adds the latest day to send: needed-by minus transit back, processing
// and transit out, in working days, for the quickest approved processor.
func (s *Service) lotRow(tx *store.Tx, l Lot) LotRow {
	r := LotRow{Lot: l}
	r.Process, _ = s.processes.Get(tx, l.ProcessID)
	if l.ToSend+l.ToRework == 0 || l.Cancelled {
		return r
	}
	r.Free, r.FreeRe = l.ToSend-s.drafted(tx, l.ID, false), l.ToRework-s.drafted(tx, l.ID, true)
	cfg := s.config(tx)
	for _, a := range s.approvals.List(tx, func(a Approval) bool { return a.ProcessID == l.ProcessID && a.Valid(Today()) }) {
		p, err := s.processors.Get(tx, a.ProcessorID)
		if err != nil || !p.Active {
			continue
		}
		r.Options = append(r.Options, p.Code)
		if by := cfg.AddWorkdays(l.NeedBy, -(2*p.Transit + a.LeadDays)); by.After(r.SendBy) {
			r.SendBy = by
		}
	}
	return r
}

// LotFilter narrows the list of lots.
type LotFilter struct {
	Q       string
	State   string // "", open, send, out, inspect, hold, late, done
	Process int64
	Job     string // exact
}

func (f LotFilter) keep(l Lot) bool {
	if f.Process != 0 && l.ProcessID != f.Process || f.Job != "" && code(l.Job) != code(f.Job) {
		return false
	}
	if !has(l.Number()+" "+l.Job+" "+l.Part+" "+l.Description+" "+l.Ref, f.Q) {
		return false
	}
	switch f.State {
	case "open":
		return l.Open()
	case "send":
		return !l.Cancelled && l.ToSend+l.ToRework > 0
	case "out":
		return l.Out > 0
	case "inspect":
		return l.Inspect > 0
	case "hold":
		return l.Hold > 0
	case "late":
		return l.Late()
	case "done":
		return !l.Open()
	}
	return true
}

// Lots lists lots, the earliest needed first.
func (s *Service) Lots(f LotFilter) ([]LotRow, error) {
	var out []LotRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, l := range s.lots.List(tx, f.keep) {
			out = append(out, s.lotRow(tx, l))
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].NeedBy.Before(out[b].NeedBy) })
	return out, err
}

// Ready lists lots with pieces to send that are on no draft yet, most urgent first.
func (s *Service) Ready(process int64) ([]LotRow, error) {
	rows, err := s.Lots(LotFilter{State: "send", Process: process})
	out := rows[:0]
	for _, r := range rows {
		if r.Free+r.FreeRe > 0 {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].SendBy.Before(out[b].SendBy) })
	return out, err
}

// ReceiptRow is a receipt with what it belongs to.
type ReceiptRow struct {
	Receipt
	Lot       Lot
	Process   Process
	Shipment  Shipment
	Processor Processor
	Rework    bool
}

func (s *Service) receiptRows(tx *store.Tx, keep func(Receipt) bool) []ReceiptRow {
	var out []ReceiptRow
	for _, r := range s.receipts.List(tx, keep) {
		v := ReceiptRow{Receipt: r}
		v.Lot, _ = s.lots.Get(tx, r.LotID)
		v.Process, _ = s.processes.Get(tx, v.Lot.ProcessID)
		v.Shipment, _ = s.shipments.Get(tx, r.ShipmentID)
		v.Processor, _ = s.processors.Get(tx, v.Shipment.ProcessorID)
		if l, err := s.lines.Get(tx, r.LineID); err == nil {
			v.Rework = l.Rework
		}
		out = append(out, v)
	}
	return out
}

// LotLine is a shipment line seen from the lot.
type LotLine struct {
	Line
	Shipment  Shipment
	Processor Processor
}

// LotPage is everything on a lot's page.
type LotPage struct {
	LotRow
	Lines     []LotLine
	Receipts  []ReceiptRow
	Decisions []Decision
	History   []audit.Entry
}

// LotByID returns one lot with its whole journey.
func (s *Service) LotByID(id int64) (LotPage, error) {
	var v LotPage
	err := s.db.View(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		v.LotRow = s.lotRow(tx, l)
		for _, x := range s.lines.List(tx, func(x Line) bool { return x.LotID == id }) {
			r := LotLine{Line: x}
			r.Shipment, _ = s.shipments.Get(tx, x.ShipmentID)
			r.Processor, _ = s.processors.Get(tx, r.Shipment.ProcessorID)
			v.Lines = append(v.Lines, r)
		}
		v.Receipts = s.receiptRows(tx, func(r Receipt) bool { return r.LotID == id })
		v.Decisions = s.decisions.List(tx, func(d Decision) bool { return d.LotID == id })
		v.History = s.audit.For(tx, "lot", id)
		return nil
	})
	return v, err
}

// AddLot announces parts for an outside process. A repeated ref returns the
// first lot instead of adding a second one.
func (s *Service) AddLot(actor string, in Lot) (id int64, repeated bool, err error) {
	in.Part, in.Job = code(in.Part), code(in.Job)
	err = s.db.Update(func(tx *store.Tx) error {
		if in.Ref != "" {
			if old, ok := s.lots.First(tx, func(l Lot) bool { return l.Ref == in.Ref }); ok {
				id, repeated = old.ID, true
				return nil
			}
		}
		p, err := s.processes.Get(tx, in.ProcessID)
		if err != nil {
			return err
		}
		if !p.Active {
			return fault.Invalid("process_id", "%s is not in use.", p.Code)
		}
		in.ToSend = in.Qty
		if err := s.lots.Insert(tx, &in); err != nil {
			return err
		}
		id = in.ID
		return s.audit.Add(tx, actor, "created", "lot", id, fmt.Sprintf("%d x %s, job %s, %s", in.Qty, in.Part, in.Job, p.Code))
	})
	return id, repeated, err
}

// ProcessByCode finds a process in use by its code.
func (s *Service) ProcessByCode(c string) (Process, error) {
	var p Process
	err := s.db.View(func(tx *store.Tx) error {
		var ok bool
		if p, ok = s.processes.First(tx, func(p Process) bool { return p.Code == code(c) && p.Active }); !ok {
			return fault.Invalid("process", "There is no process in use with the code %s.", code(c))
		}
		return nil
	})
	return p, err
}

// EditLot changes the data of a lot. The quantity may change as long as enough
// unsent pieces remain; the process only before anything was sent.
func (s *Service) EditLot(actor string, id int64, in Lot) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		if l.Cancelled {
			return fault.Invalid("", "%s is cancelled.", l.Number())
		}
		used := l.Qty - l.ToSend + s.drafted(tx, id, false)
		if in.Qty < used {
			return fault.Invalid("qty", "%d pieces were already sent or are on a draft, so the lot cannot be smaller.", used)
		}
		if in.ProcessID != l.ProcessID {
			if used > 0 {
				return fault.Invalid("process_id", "The process cannot change after pieces were sent or put on a draft.")
			}
			p, err := s.processes.Get(tx, in.ProcessID)
			if err != nil {
				return err
			}
			if !p.Active {
				return fault.Invalid("process_id", "%s is not in use.", p.Code)
			}
		}
		l.ToSend += in.Qty - l.Qty
		l.Qty, l.ProcessID, l.Part, l.Job = in.Qty, in.ProcessID, code(in.Part), code(in.Job)
		l.Revision, l.Description, l.Grams, l.Value, l.NeedBy, l.Note = in.Revision, in.Description, in.Grams, in.Value, in.NeedBy, in.Note
		if err := s.lots.Update(tx, &l); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "lot", id, fmt.Sprintf("%d x %s rev %s, needed %s", l.Qty, l.Part, l.Revision, day(l.NeedBy)))
	})
}

// CancelLot takes back a lot of which nothing has been sent.
func (s *Service) CancelLot(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		if l.Cancelled || l.ToSend != l.Qty || s.drafted(tx, id, false) > 0 {
			return fault.Invalid("", "Only a lot that is not on any shipment can be cancelled.")
		}
		l.Cancelled = true
		if err := s.lots.Update(tx, &l); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "cancelled", "lot", id, reason)
	})
}

// Decide settles rejected pieces: back to a processor, scrap or use as they are.
func (s *Service) Decide(actor string, id int64, kind string, qty int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		if qty > l.Hold {
			return fault.Invalid("qty", "Only %d rejected pieces wait for a decision.", l.Hold)
		}
		l.Hold -= qty
		switch kind {
		case DoRework:
			l.ToRework += qty
		case DoScrap:
			l.Scrapped += qty
		case DoUse:
			l.Good += qty
		default:
			return fault.Invalid("kind", "Choose what happens to the pieces.")
		}
		d := Decision{LotID: id, Kind: kind, Qty: qty, Reason: reason, By: actor}
		if err := s.decisions.Insert(tx, &d); err != nil {
			return err
		}
		if err := s.lots.Update(tx, &l); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "decided", "lot", id, fmt.Sprintf("%d pieces: %s. %s", qty, d.KindText(), reason))
	})
}
