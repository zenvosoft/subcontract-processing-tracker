package domain

import (
	"fmt"
	"math"
	"sort"
	"time"

	"zenvosoft.com/subcontract-processing-tracker/internal/platform/audit"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/fault"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/store"
)

// ShipmentRow is a shipment with the figures a list needs.
type ShipmentRow struct {
	Shipment
	Processor Processor
	Lines     int
	Pieces    int64
	Missing   int64   // pieces still at the processor
	Value     float64 // missing x cost of one piece
	Kilos     float64
}

func (s *Service) shipmentRows(tx *store.Tx, keep func(Shipment) bool) []ShipmentRow {
	list := s.shipments.List(tx, keep)
	at := make(map[int64]int, len(list))
	out := make([]ShipmentRow, len(list))
	for i, x := range list { // newest first
		n := len(list) - 1 - i
		at[x.ID] = n
		out[n].Shipment = x
		out[n].Processor, _ = s.processors.Get(tx, x.ProcessorID)
	}
	for _, l := range s.lines.List(tx, nil) {
		n, ok := at[l.ShipmentID]
		if !ok {
			continue
		}
		r := &out[n]
		r.Lines++
		r.Pieces += l.Qty
		r.Kilos += l.Kilos(l.Qty)
		if r.Away() {
			r.Missing += l.Missing()
			if lot, err := s.lots.Get(tx, l.LotID); err == nil {
				r.Value += float64(l.Missing()) * lot.Value
			}
		}
	}
	return out
}

// Shipments lists shipments, newest first. state may be a status, "away" or
// "late"; the last two are sorted by due date.
func (s *Service) Shipments(state string, processor int64) ([]ShipmentRow, error) {
	var out []ShipmentRow
	err := s.db.View(func(tx *store.Tx) error {
		out = s.shipmentRows(tx, func(x Shipment) bool {
			if processor != 0 && x.ProcessorID != processor {
				return false
			}
			return state == "" || x.Status == state || state == "away" && x.Away() || state == "late" && x.Late()
		})
		return nil
	})
	if state == "away" || state == "late" {
		sort.SliceStable(out, func(a, b int) bool { return out[a].Due.Before(out[b].Due) })
	}
	return out, err
}

// LineRow is a shipment line with its lot and process.
type LineRow struct {
	Line
	Lot     Lot
	Process Process
}

// ShipmentPage is everything on a shipment's page.
type ShipmentPage struct {
	ShipmentRow
	Items    []LineRow
	Receipts []ReceiptRow
	Invoices []Invoice
	Expected float64 // charge for the pieces that came back
	Billed   float64 // invoices that were not rejected
	Planned  time.Time
	After    []string // lots that will be back after they are needed
	Company  Settings
	History  []audit.Entry
}

// ShipmentByID returns one shipment.
func (s *Service) ShipmentByID(id int64) (ShipmentPage, error) {
	var v ShipmentPage
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.shipments.Get(tx, id); err != nil {
			return err
		}
		v.ShipmentRow = s.shipmentRows(tx, func(x Shipment) bool { return x.ID == id })[0]
		v.Company = s.config(tx)
		back := v.Due
		if v.Status == ShipDraft {
			v.Planned, _ = s.dueDate(tx, v.Shipment, Today())
			back = v.Planned
		}
		for _, l := range s.lines.List(tx, func(l Line) bool { return l.ShipmentID == id }) {
			r := LineRow{Line: l}
			r.Lot, _ = s.lots.Get(tx, l.LotID)
			r.Process, _ = s.processes.Get(tx, r.Lot.ProcessID)
			v.Items = append(v.Items, r)
			v.Expected += l.Charge(l.Received)
			if (v.Status == ShipDraft || l.Missing() > 0) && back.After(r.Lot.NeedBy) {
				v.After = append(v.After, r.Lot.Number())
			}
		}
		v.Receipts = s.receiptRows(tx, func(r Receipt) bool { return r.ShipmentID == id })
		v.Invoices = s.invoices.List(tx, func(i Invoice) bool { return i.ShipmentID == id })
		v.Billed = billed(v.Invoices)
		v.History = s.audit.For(tx, "shipment", id)
		return nil
	})
	return v, err
}

func billed(list []Invoice) float64 {
	sum := 0.0
	for _, i := range list {
		if i.Status != InvoiceRejected {
			sum += i.Amount
		}
	}
	return round2(sum)
}

// dueDate is the send date plus transit out, the longest processing time of the
// lines and transit back, all in working days. It fails when a process is not
// approved on that day.
func (s *Service) dueDate(tx *store.Tx, x Shipment, on time.Time) (time.Time, error) {
	p, err := s.processors.Get(tx, x.ProcessorID)
	if err != nil {
		return time.Time{}, err
	}
	lead := int64(0)
	for _, l := range s.lines.List(tx, func(l Line) bool { return l.ShipmentID == x.ID }) {
		a, err := s.approvalFor(tx, p, l.LotID, on)
		if err != nil {
			return time.Time{}, err
		}
		lead = max(lead, a.LeadDays)
	}
	return s.config(tx).AddWorkdays(on, 2*p.Transit+lead), nil
}

// approvalFor finds the approval that lets a processor treat a lot on a day.
func (s *Service) approvalFor(tx *store.Tx, p Processor, lotID int64, on time.Time) (Approval, error) {
	lot, err := s.lots.Get(tx, lotID)
	if err != nil {
		return Approval{}, err
	}
	a, ok := s.approvals.First(tx, func(a Approval) bool { return a.ProcessorID == p.ID && a.ProcessID == lot.ProcessID })
	if !ok || !a.Valid(on) {
		pr, err := s.processes.Get(tx, lot.ProcessID)
		if err != nil {
			return a, err
		}
		return a, fault.Invalid("", "%s is not approved for %s on %s, so %s cannot go there.", p.Code, pr.Code, day(on), lot.Number())
	}
	return a, nil
}

func (s *Service) draft(tx *store.Tx, id int64) (Shipment, Processor, error) {
	x, err := s.shipments.Get(tx, id)
	if err != nil {
		return x, Processor{}, err
	}
	if x.Status != ShipDraft {
		return x, Processor{}, fault.Invalid("", "%s was already sent or cancelled and cannot be changed.", x.Number())
	}
	p, err := s.processors.Get(tx, x.ProcessorID)
	return x, p, err
}

// StartShipment opens a draft for a processor with all free pieces of the
// chosen lots. New and rework pieces of a lot become separate lines.
func (s *Service) StartShipment(actor string, processorID int64, lotIDs []int64) (int64, error) {
	if len(lotIDs) == 0 {
		return 0, fault.Invalid("", "Tick at least one lot.")
	}
	x := Shipment{ProcessorID: processorID, Status: ShipDraft}
	err := s.db.Update(func(tx *store.Tx) error {
		p, err := s.processors.Get(tx, processorID)
		if err != nil {
			return err
		}
		if !p.Active {
			return fault.Invalid("processor_id", "%s is not in use.", p.Code)
		}
		if err := s.shipments.Insert(tx, &x); err != nil {
			return err
		}
		if err := s.audit.Add(tx, actor, "created", "shipment", x.ID, x.Number()+" for "+p.Label()); err != nil {
			return err
		}
		for _, id := range lotIDs {
			lot, err := s.lots.Get(tx, id)
			if err != nil {
				return err
			}
			r := s.lotRow(tx, lot)
			if r.Free+r.FreeRe == 0 {
				return fault.Invalid("", "%s has no pieces left to send. Reload the page.", lot.Number())
			}
			for _, part := range []struct {
				qty    int64
				rework bool
			}{{r.Free, false}, {r.FreeRe, true}} {
				if part.qty > 0 {
					if err := s.setLine(tx, actor, x, p, lot, part.qty, part.rework); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	return x.ID, err
}

// setLine writes the line of a lot on a draft with today's terms.
func (s *Service) setLine(tx *store.Tx, actor string, x Shipment, p Processor, lot Lot, qty int64, rework bool) error {
	a, err := s.approvalFor(tx, p, lot.ID, Today())
	if err != nil {
		return err
	}
	l, found := s.lines.First(tx, func(l Line) bool { return l.ShipmentID == x.ID && l.LotID == lot.ID && l.Rework == rework })
	stock := lot.ToSend
	if rework {
		stock = lot.ToRework
	}
	if free := stock - s.drafted(tx, lot.ID, rework) + l.Qty; qty > free || lot.Cancelled {
		return fault.Invalid("qty", "%s has %d pieces left for this shipment.", lot.Number(), free)
	}
	l.ShipmentID, l.LotID, l.Rework, l.Qty = x.ID, lot.ID, rework, qty
	l.Grams, l.Basis, l.Price, l.MinCharge = lot.Grams, a.Basis, a.Price, a.MinCharge
	if found {
		err = s.lines.Update(tx, &l)
	} else {
		err = s.lines.Insert(tx, &l)
	}
	if err != nil {
		return err
	}
	kind := ""
	if rework {
		kind = " for rework"
	}
	return s.audit.Add(tx, actor, "line set", "shipment", x.ID, fmt.Sprintf("%d x %s of %s%s", qty, lot.Part, lot.Number(), kind))
}

// SetQty changes the pieces of a draft line; 0 removes the line.
func (s *Service) SetQty(actor string, id, lineID, qty int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, p, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		l, err := s.lines.Get(tx, lineID)
		if err != nil {
			return err
		}
		if l.ShipmentID != id {
			return store.ErrNotFound
		}
		lot, err := s.lots.Get(tx, l.LotID)
		if err != nil {
			return err
		}
		if qty > 0 {
			return s.setLine(tx, actor, x, p, lot, qty, l.Rework)
		}
		if err := s.lines.Delete(tx, lineID); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "line removed", "shipment", id, lot.Number())
	})
}

// SendInput is what the shipping clerk enters at the truck.
type SendInput struct {
	On       time.Time
	Carrier  string
	Packages int64
	OrderNo  string
	Note     string
}

// Send books a draft out of the plant and works out when it is due back.
func (s *Service) Send(actor string, id int64, in SendInput) error {
	if in.On.After(Today()) {
		return fault.Invalid("on", "The send date is in the future.")
	}
	if days(in.On, Today()) > 60 {
		return fault.Invalid("on", "The send date is more than 60 days ago.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		x, p, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		if !p.Active {
			return fault.Invalid("", "%s is not in use.", p.Code)
		}
		lines := s.lines.List(tx, func(l Line) bool { return l.ShipmentID == id })
		if len(lines) == 0 {
			return fault.Invalid("", "The shipment is empty.")
		}
		due, err := s.dueDate(tx, x, in.On)
		if err != nil {
			return err
		}
		pieces := int64(0)
		for _, l := range lines {
			lot, err := s.lots.Get(tx, l.LotID)
			if err != nil {
				return err
			}
			a, err := s.approvalFor(tx, p, l.LotID, in.On)
			if err != nil {
				return err
			}
			if l.Rework {
				lot.ToRework -= l.Qty
			} else {
				lot.ToSend -= l.Qty
			}
			lot.Out += l.Qty
			if lot.ToSend < 0 || lot.ToRework < 0 {
				return fault.Invalid("", "%s no longer has %d pieces to send.", lot.Number(), l.Qty)
			}
			if err := s.lots.Update(tx, &lot); err != nil {
				return err
			}
			l.Grams, l.Basis, l.Price, l.MinCharge = lot.Grams, a.Basis, a.Price, a.MinCharge
			if err := s.lines.Update(tx, &l); err != nil {
				return err
			}
			pieces += l.Qty
			if err := s.audit.Add(tx, actor, "sent", "lot", lot.ID, fmt.Sprintf("%d pieces to %s on %s", l.Qty, p.Code, x.Number())); err != nil {
				return err
			}
		}
		x.Status, x.SentOn, x.FirstDue, x.Due, x.SentBy = ShipSent, in.On, due, due, actor
		x.Carrier, x.Packages, x.OrderNo, x.Note = in.Carrier, in.Packages, in.OrderNo, in.Note
		if err := s.shipments.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "sent", "shipment", id, fmt.Sprintf("%d pieces with %s, due back %s", pieces, in.Carrier, day(due)))
	})
}

// CancelShipment drops a draft. Its pieces are free again.
func (s *Service) CancelShipment(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, _, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		x.Status = ShipCancelled
		if err := s.shipments.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "cancelled", "shipment", id, "")
	})
}

// Promise records a new date from the processor. The first date stays for the
// scorecard.
func (s *Service) Promise(actor string, id int64, due time.Time, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.shipments.Get(tx, id)
		if err != nil {
			return err
		}
		if !x.Away() {
			return fault.Invalid("", "Nothing of %s is at the processor.", x.Number())
		}
		if due.Before(Today()) {
			return fault.Invalid("due", "The new date is in the past.")
		}
		old := x.Due
		x.Due = due
		if err := s.shipments.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "new promise", "shipment", id, fmt.Sprintf("%s instead of %s: %s", day(due), day(old), reason))
	})
}

// Count is what came back of one line.
type Count struct {
	Qty    int64 // counted here
	Stated int64 // on the processor's delivery note; 0 = same as counted
}

// Receive books returned pieces, keyed by line, into the inspection area.
// Pieces that were written off as lost can still come back.
func (s *Service) Receive(actor string, id int64, on time.Time, theirNote, certificate string, counts map[int64]Count) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.shipments.Get(tx, id)
		if err != nil {
			return err
		}
		if !x.Away() && x.Status != ShipShort {
			return fault.Invalid("", "Nothing of %s is at the processor.", x.Number())
		}
		if on.Before(midnight(x.SentOn)) || on.After(Today()) {
			return fault.Invalid("on", "The date must be between the send date and today.")
		}
		total, missing := int64(0), int64(0)
		for _, l := range s.lines.List(tx, func(l Line) bool { return l.ShipmentID == id }) {
			c := counts[l.ID]
			lot, err := s.lots.Get(tx, l.LotID)
			if err != nil {
				return err
			}
			if c.Qty == 0 && c.Stated > 0 {
				return fault.Invalid("", "%s: enter what you counted, not only what the delivery note says. If nothing arrived, leave both empty.", lot.Number())
			}
			if x.Status == ShipShort { // found again
				if c.Qty > l.Lost {
					return fault.Invalid("", "%s: only %d pieces are written off as lost.", lot.Number(), l.Lost)
				}
				l.Lost -= c.Qty
				lot.Lost -= c.Qty
			} else {
				if c.Qty > l.Missing() {
					return fault.Invalid("", "%s: %d pieces are missing, but you counted %d. Count again and check for mixed parts.", lot.Number(), l.Missing(), c.Qty)
				}
				lot.Out -= c.Qty
			}
			if c.Qty > 0 {
				if c.Stated == 0 {
					c.Stated = c.Qty
				}
				l.Received += c.Qty
				lot.Inspect += c.Qty
				if l.Received == l.Qty {
					l.BackOn = on
				}
				if err := s.lines.Update(tx, &l); err != nil {
					return err
				}
				if err := s.lots.Update(tx, &lot); err != nil {
					return err
				}
				r := Receipt{ShipmentID: id, LineID: l.ID, LotID: lot.ID, On: on, Qty: c.Qty, Stated: c.Stated, TheirNote: theirNote, Certificate: certificate, By: actor}
				if err := s.receipts.Insert(tx, &r); err != nil {
					return err
				}
				detail := fmt.Sprintf("%d pieces from %s, delivery note %s", c.Qty, x.Number(), theirNote)
				if r.CountDiff() != 0 {
					detail += fmt.Sprintf(", which says %d", c.Stated)
				}
				if err := s.audit.Add(tx, actor, "received", "lot", lot.ID, detail); err != nil {
					return err
				}
			}
			total += c.Qty
			missing += l.Missing() + l.Lost
		}
		if total == 0 {
			return fault.Invalid("", "Enter the counted pieces of at least one line.")
		}
		if x.Status != ShipShort {
			x.Status = ShipPartial
		}
		if missing == 0 {
			x.Status = ShipComplete
		}
		if err := s.shipments.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "received", "shipment", id, fmt.Sprintf("%d pieces, delivery note %s", total, theirNote))
	})
}

// CloseShort gives up on the missing pieces and writes them off as lost.
func (s *Service) CloseShort(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.shipments.Get(tx, id)
		if err != nil {
			return err
		}
		if !x.Away() {
			return fault.Invalid("", "Nothing of %s is at the processor.", x.Number())
		}
		lost := int64(0)
		for _, l := range s.lines.List(tx, func(l Line) bool { return l.ShipmentID == id && l.Missing() > 0 }) {
			lot, err := s.lots.Get(tx, l.LotID)
			if err != nil {
				return err
			}
			n := l.Missing()
			l.Lost += n
			lot.Out -= n
			lot.Lost += n
			lost += n
			if err := s.lines.Update(tx, &l); err != nil {
				return err
			}
			if err := s.lots.Update(tx, &lot); err != nil {
				return err
			}
			if err := s.audit.Add(tx, actor, "written off", "lot", lot.ID, fmt.Sprintf("%d pieces lost on %s: %s", n, x.Number(), reason)); err != nil {
				return err
			}
		}
		x.Status, x.EndReason = ShipShort, reason
		if err := s.shipments.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "closed short", "shipment", id, fmt.Sprintf("%d pieces lost: %s", lost, reason))
	})
}

// Queue lists receipts that wait for inspection, the longest wait first.
func (s *Service) Queue() ([]ReceiptRow, error) {
	var out []ReceiptRow
	err := s.db.View(func(tx *store.Tx) error {
		out = s.receiptRows(tx, func(r Receipt) bool { return !r.Inspected })
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].On.Before(out[b].On) })
	return out, err
}

// ReceiptByID returns one receipt.
func (s *Service) ReceiptByID(id int64) (ReceiptRow, error) {
	var v ReceiptRow
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.receipts.Get(tx, id); err != nil {
			return err
		}
		v = s.receiptRows(tx, func(r Receipt) bool { return r.ID == id })[0]
		return nil
	})
	return v, err
}

// Result is the outcome of an incoming inspection.
type Result struct {
	Accepted, Rejected int64
	Certificate        string
	Reason             string // of the rejection
	Readings           []float64
	Concession         string // why pieces are accepted although a reading or the certificate is wrong
	Remark             string
}

// Inspect releases or rejects a receipt. Pieces are accepted only with a
// certificate, if the process needs one, and with enough readings that are all
// within the limits, unless a concession says why they are used anyway.
func (s *Service) Inspect(actor string, mayConcede bool, id int64, in Result) (int64, error) {
	var lotID int64
	err := s.db.Update(func(tx *store.Tx) error {
		r, err := s.receipts.Get(tx, id)
		if err != nil {
			return err
		}
		lot, err := s.lots.Get(tx, r.LotID)
		if err != nil {
			return err
		}
		p, err := s.processes.Get(tx, lot.ProcessID)
		if err != nil {
			return err
		}
		if r.Inspected {
			return fault.Invalid("", "This receipt was already inspected by %s.", r.InspectedBy)
		}
		if in.Accepted < 0 || in.Rejected < 0 || in.Accepted+in.Rejected != r.Qty {
			return fault.Invalid("accepted", "Accepted and rejected must add up to the %d pieces received.", r.Qty)
		}
		if in.Rejected > 0 && in.Reason == "" {
			return fault.Invalid("reason", "Give the reason for the rejection.")
		}
		if in.Accepted > 0 && p.Measured() && int64(len(in.Readings)) < p.Readings {
			return fault.Invalid("readings", "%s needs at least %d readings before pieces are accepted.", p.Code, p.Readings)
		}
		var why error
		if in.Accepted > 0 && p.NeedsCert && in.Certificate == "" {
			why = fault.Invalid("certificate", "%s needs a certificate. Keep the parts in inspection until it arrives.", p.Code)
		}
		if in.Accepted > 0 && p.Measured() {
			for _, v := range in.Readings {
				if v < p.Low || v > p.High {
					why = fault.Invalid("readings", "%g is outside %s. Reject the pieces, or accept them with a concession.", v, p.Limits())
				}
			}
		}
		if in.Concession != "" && !mayConcede {
			return fault.Invalid("concession", "Only a supervisor can give a concession.")
		}
		if why != nil && in.Concession == "" {
			return why
		}
		if why == nil {
			in.Concession = "" // nothing to concede
		}
		r.Inspected, r.InspectedAt, r.InspectedBy = true, time.Now().UTC(), actor
		r.Accepted, r.Rejected, r.Certificate, r.Reason = in.Accepted, in.Rejected, in.Certificate, in.Reason
		r.Readings, r.Concession, r.Remark = in.Readings, in.Concession, in.Remark
		lot.Inspect -= r.Qty
		lot.Good += in.Accepted
		lot.Hold += in.Rejected
		lotID = lot.ID
		if err := s.receipts.Update(tx, &r); err != nil {
			return err
		}
		if err := s.lots.Update(tx, &lot); err != nil {
			return err
		}
		detail := fmt.Sprintf("%d accepted, %d rejected", in.Accepted, in.Rejected)
		if in.Rejected > 0 {
			detail += ": " + in.Reason
		}
		if in.Concession != "" {
			detail += ", concession: " + in.Concession
		}
		return s.audit.Add(tx, actor, "inspected", "lot", lot.ID, detail)
	})
	return lotID, err
}

// Bill enters an invoice and compares it with what is still to be billed. It
// matches when the difference is within the tolerance of the settings.
func (s *Service) Bill(actor string, id int64, number string, on time.Time, amount float64) (Invoice, error) {
	inv := Invoice{ShipmentID: id, Number: number, On: on, Amount: round2(amount)}
	err := s.db.Update(func(tx *store.Tx) error {
		x, err := s.shipments.Get(tx, id)
		if err != nil {
			return err
		}
		if x.Status == ShipDraft || x.Status == ShipCancelled {
			return fault.Invalid("", "%s was never sent.", x.Number())
		}
		if on.After(Today()) {
			return fault.Invalid("on", "The invoice date is in the future.")
		}
		if _, dup := s.invoices.First(tx, func(i Invoice) bool {
			return i.ProcessorID == x.ProcessorID && code(i.Number) == code(number) && i.Status != InvoiceRejected
		}); dup {
			return fault.Invalid("number", "Invoice %s of this processor was already entered.", number)
		}
		expected := 0.0
		for _, l := range s.lines.List(tx, func(l Line) bool { return l.ShipmentID == id }) {
			expected += l.Charge(l.Received)
		}
		inv.ProcessorID = x.ProcessorID
		inv.Expected = round2(expected - billed(s.invoices.List(tx, func(i Invoice) bool { return i.ShipmentID == id })))
		inv.Status = InvoiceMatched
		if math.Abs(inv.Difference()) > math.Max(0.01, math.Abs(inv.Expected)*s.config(tx).InvoiceTol/100)+1e-9 {
			inv.Status = InvoiceQuery
		}
		if err := s.invoices.Insert(tx, &inv); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "invoice", "shipment", id, fmt.Sprintf("%s over %.2f, expected %.2f: %s", number, inv.Amount, inv.Expected, inv.StatusText()))
	})
	return inv, err
}

// SettleInvoice approves or rejects an invoice that differs.
func (s *Service) SettleInvoice(actor string, id int64, approve bool, note string) (int64, error) {
	var shipment int64
	err := s.db.Update(func(tx *store.Tx) error {
		i, err := s.invoices.Get(tx, id)
		if err != nil {
			return err
		}
		if i.Status != InvoiceQuery {
			return fault.Invalid("", "Invoice %s does not wait for a decision.", i.Number)
		}
		i.Status, i.Note, i.DecidedBy, shipment = InvoiceRejected, note, actor, i.ShipmentID
		if approve {
			i.Status = InvoiceApproved
		}
		if err := s.invoices.Update(tx, &i); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "invoice "+i.Status, "shipment", i.ShipmentID, i.Number+": "+note)
	})
	return shipment, err
}
