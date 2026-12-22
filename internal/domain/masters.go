package domain

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/subcontract-processing-tracker/internal/platform/audit"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/fault"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/store"
)

func (s *Service) config(tx *store.Tx) Settings {
	if c, ok := s.settings.First(tx, nil); ok {
		return c
	}
	return defaultSettings()
}

// Config returns the settings.
func (s *Service) Config() (Settings, error) {
	var c Settings
	err := s.db.View(func(tx *store.Tx) error { c = s.config(tx); return nil })
	return c, err
}

// SaveConfig replaces the settings.
func (s *Service) SaveConfig(actor string, in Settings) error {
	if !slices.Contains(in.Workdays, true) {
		return fault.Invalid("", "Tick at least one working day.")
	}
	for _, l := range strings.Fields(in.Holidays) {
		if _, err := time.ParseInLocation("2006-01-02", l, time.Local); err != nil {
			return fault.Invalid("holidays", "%q is not a date. Write one date per line, such as 2026-12-25.", l)
		}
	}
	in.Holidays = strings.Join(strings.Fields(in.Holidays), "\n")
	return s.db.Update(func(tx *store.Tx) error {
		old, found := s.settings.First(tx, nil)
		in.Meta = old.Meta
		var err error
		if found {
			err = s.settings.Update(tx, &in)
		} else {
			err = s.settings.Insert(tx, &in)
		}
		if err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "settings", in.ID, fmt.Sprintf("invoice tolerance %g %%", in.InvoiceTol))
	})
}

func (c Settings) works(t time.Time) bool {
	return c.Workdays[t.Weekday()] && !slices.Contains(strings.Fields(c.Holidays), t.Format("2006-01-02"))
}

// AddWorkdays moves a date by n working days, backwards when n is negative.
// A result never falls on a day off. It gives up after ten years, which only
// happens if every day is a holiday.
func (c Settings) AddWorkdays(t time.Time, n int64) time.Time {
	t = midnight(t)
	step := 1
	if n < 0 {
		step, n = -1, -n
	}
	for i := 0; i < 3660 && (n > 0 || !c.works(t)); i++ {
		t = t.AddDate(0, 0, step)
		if c.works(t) && n > 0 {
			n--
		}
	}
	return t
}

// Processors lists processors by code.
func (s *Service) Processors(q string, activeOnly bool) ([]Processor, error) {
	var out []Processor
	err := s.db.View(func(tx *store.Tx) error {
		out = s.processors.List(tx, func(p Processor) bool {
			return (p.Active || !activeOnly) && has(p.Code+" "+p.Name+" "+p.Contact, q)
		})
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].Code < out[b].Code })
	return out, err
}

// ProcessorPage is a processor with approvals, shipments and what it holds.
type ProcessorPage struct {
	Processor
	Approvals []ApprovalRow
	Shipments []ShipmentRow
	Holds     int64
	HoldValue float64
	History   []audit.Entry
}

// ApprovalRow is an approval with its two sides.
type ApprovalRow struct {
	Approval
	Processor Processor
	Process   Process
}

func (s *Service) approvalRows(tx *store.Tx, keep func(Approval) bool) []ApprovalRow {
	var out []ApprovalRow
	for _, a := range s.approvals.List(tx, keep) {
		r := ApprovalRow{Approval: a}
		r.Processor, _ = s.processors.Get(tx, a.ProcessorID)
		r.Process, _ = s.processes.Get(tx, a.ProcessID)
		out = append(out, r)
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Process.Code != out[b].Process.Code {
			return out[a].Process.Code < out[b].Process.Code
		}
		return out[a].Processor.Code < out[b].Processor.Code
	})
	return out
}

// ProcessorByID returns one processor with everything on its page.
func (s *Service) ProcessorByID(id int64) (ProcessorPage, error) {
	var v ProcessorPage
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if v.Processor, err = s.processors.Get(tx, id); err != nil {
			return err
		}
		v.Approvals = s.approvalRows(tx, func(a Approval) bool { return a.ProcessorID == id })
		v.Shipments = s.shipmentRows(tx, func(x Shipment) bool { return x.ProcessorID == id })
		for _, x := range v.Shipments {
			v.Holds += x.Missing
			v.HoldValue += x.Value
		}
		v.History = s.audit.For(tx, "processor", id)
		return nil
	})
	return v, err
}

// SaveProcessor adds a processor (id 0) or changes one.
func (s *Service) SaveProcessor(actor string, id int64, in Processor) (int64, error) {
	in.Code = code(in.Code)
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.processors.First(tx, func(p Processor) bool { return p.Code == in.Code && p.ID != id }); dup {
			return fault.Invalid("code", "Code %s is already used.", in.Code)
		}
		if id == 0 {
			if err := s.processors.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
			return s.audit.Add(tx, actor, "created", "processor", id, in.Label())
		}
		old, err := s.processors.Get(tx, id)
		if err != nil {
			return err
		}
		if old.Active && !in.Active && s.shipments.Count(tx, func(x Shipment) bool { return x.ProcessorID == id && (x.Away() || x.Status == ShipDraft) }) > 0 {
			return fault.Invalid("active", "%s still has open shipments. Finish them before you take it out of use.", old.Code)
		}
		in.Meta = old.Meta
		if err := s.processors.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "processor", id, fmt.Sprintf("%s, transit %d days, active %t", in.Label(), in.Transit, in.Active))
	})
	return id, err
}

// Processes lists processes by code.
func (s *Service) Processes(q string, activeOnly bool) ([]Process, error) {
	var out []Process
	err := s.db.View(func(tx *store.Tx) error {
		out = s.processes.List(tx, func(p Process) bool {
			return (p.Active || !activeOnly) && has(p.Code+" "+p.Name+" "+p.Spec, q)
		})
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].Code < out[b].Code })
	return out, err
}

// ProcessPage is a process with its approved processors.
type ProcessPage struct {
	Process
	Approvals []ApprovalRow
	History   []audit.Entry
}

// ProcessByID returns one process.
func (s *Service) ProcessByID(id int64) (ProcessPage, error) {
	var v ProcessPage
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if v.Process, err = s.processes.Get(tx, id); err != nil {
			return err
		}
		v.Approvals = s.approvalRows(tx, func(a Approval) bool { return a.ProcessID == id })
		v.History = s.audit.For(tx, "process", id)
		return nil
	})
	return v, err
}

// SaveProcess adds a process (id 0) or changes one. New limits apply to
// receipts that have not been inspected yet.
func (s *Service) SaveProcess(actor string, id int64, in Process) (int64, error) {
	in.Code = code(in.Code)
	if in.High > 0 {
		if in.Low >= in.High {
			return 0, fault.Invalid("high", "The upper limit must be above the lower limit.")
		}
		if in.Unit == "" {
			return 0, fault.Invalid("unit", "Give the unit of the limits, such as µm or HRC.")
		}
		in.Readings = max(1, in.Readings)
	} else if in.Low > 0 {
		return 0, fault.Invalid("high", "Give the upper limit as well, or leave both empty.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.processes.First(tx, func(p Process) bool { return p.Code == in.Code && p.ID != id }); dup {
			return fault.Invalid("code", "Code %s is already used.", in.Code)
		}
		if id == 0 {
			if err := s.processes.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
			return s.audit.Add(tx, actor, "created", "process", id, in.Label())
		}
		old, err := s.processes.Get(tx, id)
		if err != nil {
			return err
		}
		if old.Active && !in.Active && s.lots.Count(tx, func(l Lot) bool { return l.ProcessID == id && l.Open() }) > 0 {
			return fault.Invalid("active", "%s still has open lots.", old.Code)
		}
		in.Meta = old.Meta
		if err := s.processes.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "process", id, fmt.Sprintf("%s, %s, certificate %t, active %t", in.Spec, in.Limits(), in.NeedsCert, in.Active))
	})
	return id, err
}

// ApprovalByID returns one approval.
func (s *Service) ApprovalByID(id int64) (ApprovalRow, error) {
	var v ApprovalRow
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.approvals.Get(tx, id); err != nil {
			return err
		}
		v = s.approvalRows(tx, func(a Approval) bool { return a.ID == id })[0]
		return nil
	})
	return v, err
}

// Approve sets the terms on which a processor may run a process. An existing
// approval of the pair is renewed. Shipments keep the price they were sent with.
func (s *Service) Approve(actor string, in Approval) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.processors.Get(tx, in.ProcessorID)
		if err != nil {
			return err
		}
		pr, err := s.processes.Get(tx, in.ProcessID)
		if err != nil {
			return err
		}
		if !p.Active || !pr.Active {
			return fault.Invalid("process_id", "The processor and the process must both be in use.")
		}
		if in.ValidUntil.Before(Today()) {
			return fault.Invalid("valid_until", "The approval would already be expired.")
		}
		in.Withdrawn, in.Reason = false, ""
		old, found := s.approvals.First(tx, func(a Approval) bool { return a.ProcessorID == in.ProcessorID && a.ProcessID == in.ProcessID })
		in.Meta = old.Meta
		if found {
			err = s.approvals.Update(tx, &in)
		} else {
			err = s.approvals.Insert(tx, &in)
		}
		if err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "approved", "processor", p.ID, fmt.Sprintf("%s until %s, %s, %d working days", pr.Code, day(in.ValidUntil), in.PriceText(), in.LeadDays))
	})
}

// Withdraw ends an approval at once. Parts already sent still come back.
func (s *Service) Withdraw(actor string, id int64, reason string) (int64, error) {
	var processor int64
	err := s.db.Update(func(tx *store.Tx) error {
		a, err := s.approvals.Get(tx, id)
		if err != nil {
			return err
		}
		if a.Withdrawn {
			return fault.Invalid("", "This approval is already withdrawn.")
		}
		a.Withdrawn, a.Reason, processor = true, reason, a.ProcessorID
		if err := s.approvals.Update(tx, &a); err != nil {
			return err
		}
		pr, err := s.processes.Get(tx, a.ProcessID)
		if err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "withdrew approval", "processor", a.ProcessorID, pr.Code+": "+reason)
	})
	return processor, err
}
