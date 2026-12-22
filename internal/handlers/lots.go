package handlers

import (
	"time"

	"zenvosoft.com/subcontract-processing-tracker/internal/domain"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/web"
)

var lotStates = []web.Option{
	{Value: "open", Label: "Open"}, {Value: "send", Label: "To send"}, {Value: "out", Label: "At a processor"},
	{Value: "inspect", Label: "To inspect"}, {Value: "hold", Label: "Rejected, no decision"}, {Value: "late", Label: "Late"},
	{Value: "done", Label: "Finished or cancelled"},
}

type lotListPage struct {
	F         *web.Form
	Rows      []domain.LotRow
	Pager     web.Pager
	States    []web.Option
	Processes []web.Option
	Export    string
}

func lotFilter(c *web.Ctx) domain.LotFilter {
	return domain.LotFilter{Q: c.Query("q"), State: c.Query("state"), Process: queryID(c, "process"), Job: c.Query("job")}
}

func (s *server) lotList(c *web.Ctx) error {
	rows, err := s.svc.Lots(lotFilter(c))
	if err != nil {
		return err
	}
	d := lotListPage{F: filled([]string{"q", "state", "process"}, c), States: lotStates, Export: exportLink(c, "/lots/export.csv")}
	if d.Processes, err = s.processOptions(false); err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("lots", "Lots", d)
}

func (s *server) lotExport(c *web.Ctx) error {
	rows, err := s.svc.Lots(lotFilter(c))
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, []string{
			r.Number(), r.Job, r.Part, r.Revision, r.Description, r.Process.Code, web.FormatDate(r.NeedBy), r.StatusText(), whole(r.Qty),
			whole(r.ToSend), whole(r.ToRework), whole(r.Out), whole(r.Inspect), whole(r.Hold), whole(r.Good), whole(r.Scrapped), whole(r.Lost),
		})
	}
	return c.CSV("lots.csv", []string{"lot", "job", "part", "revision", "description", "process", "needed_by", "status", "quantity",
		"to_send", "rework_to_send", "at_processor", "to_inspect", "rejected", "good", "scrapped", "lost"}, out)
}

func (s *server) lotForm(f *web.Form, id int64) (recordForm, error) {
	options, err := s.processOptions(true)
	if id == 0 {
		return recordForm{F: f, Title: "Add lot", Action: "/lots/new", Back: "/lots", Options: options}, err
	}
	return recordForm{F: f, Title: "Edit lot", Action: path("/lots/%d/edit", id), Back: path("/lots/%d", id), Options: options}, err
}

func (s *server) lotNew(c *web.Ctx) error {
	d, err := s.lotForm(web.NewForm(nil), 0)
	if err != nil {
		return err
	}
	return c.Render("lot_form", d.Title, d)
}

func (s *server) lotEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	l, err := s.svc.LotByID(id)
	if err != nil {
		return err
	}
	d, err := s.lotForm(web.NewForm(map[string]string{
		"job": l.Job, "part": l.Part, "revision": l.Revision, "description": l.Description, "process_id": web.IDString(l.ProcessID),
		"qty": whole(l.Qty), "grams": optional(l.Grams), "value": optional(l.Value), "need_by": web.FormatDate(l.NeedBy), "note": l.Note,
	}), id)
	if err != nil {
		return err
	}
	return c.Render("lot_form", d.Title, d)
}

func readLot(f *web.Form, options []web.Option) domain.Lot {
	f.Choice("process_id", "Process", options, true)
	return domain.Lot{
		Job: f.Text("job", "Job", 40, true), Part: f.Text("part", "Part number", 60, true), Revision: f.Text("revision", "Revision", 12, false),
		Description: f.Text("description", "Description", 200, false), ProcessID: f.ID("process_id", "Process", true),
		Qty: f.Int("qty", "Pieces", 1, maxQty, true), Grams: f.Float("grams", "Weight", 0, 1e8, false), Value: f.Float("value", "Cost", 0, maxMoney, false),
		NeedBy: f.Date("need_by", "Needed back by", true), Note: f.Text("note", "Note", 1000, false),
	}
}

func (s *server) lotCreate(c *web.Ctx) error { return s.lotSave(c, 0) }

func (s *server) lotUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.lotSave(c, id)
}

func (s *server) lotSave(c *web.Ctx, id int64) error {
	f := c.Form()
	d, err := s.lotForm(f, id)
	if err != nil {
		return err
	}
	in := readLot(f, d.Options)
	if f.OK() {
		text := "Lot saved."
		if id == 0 {
			id, _, err = s.svc.AddLot(c.Actor(), in)
			text = "Lot added. It is on the list of parts to send."
		} else {
			err = s.svc.EditLot(c.Actor(), id, in)
		}
		if err == nil {
			return c.Redirect(path("/lots/%d", id), "ok", text)
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("lot_form", d.Title, d)
}

var decisions = []web.Option{
	{Value: domain.DoRework, Label: "Send back to a processor, free of charge"}, {Value: domain.DoScrap, Label: "Scrap"}, {Value: domain.DoUse, Label: "Use as they are"},
}

type lotPage struct {
	domain.LotPage
	Decide []web.Option
}

func (s *server) lotView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.LotByID(id)
	if err != nil {
		return err
	}
	return c.Render("lot", v.Number(), lotPage{v, decisions})
}

func (s *server) lotCancel(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.CancelLot(c.Actor(), id, reason); err != nil {
		return err
	}
	return c.Redirect(path("/lots/%d", id), "ok", "Lot cancelled.")
}

func (s *server) lotDecide(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	kind, qty := f.Choice("kind", "Decision", decisions, true), f.Int("qty", "Pieces", 1, maxQty, true)
	reason := f.Text("reason", "Reason", 300, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.Decide(c.Actor(), id, kind, qty, reason); err != nil {
		return err
	}
	return c.Redirect(path("/lots/%d", id), "ok", "Decision recorded.")
}

type scorePage struct {
	F       *web.Form
	Rows    []domain.Score
	Reasons []web.Point
	Export  string
}

// period reads from and to, both included; the default is the last 90 days.
// The returned end is exclusive.
func period(c *web.Ctx) (f *web.Form, from, to time.Time) {
	f = filled([]string{"from", "to"}, c)
	from, to = f.Date("from", "From", false), f.Date("to", "To", false)
	if to.IsZero() {
		to = domain.Today()
	}
	if from.IsZero() {
		from = to.AddDate(0, 0, -89)
	}
	if to.Before(from) {
		f.Fail("to", "The end date is before the start date.")
	}
	f.Values.Set("from", web.FormatDate(from))
	f.Values.Set("to", web.FormatDate(to))
	return f, from, to.AddDate(0, 0, 1)
}

func (s *server) scorecard(c *web.Ctx) error {
	f, from, to := period(c)
	rows, reasons, err := s.svc.Scorecard(from, to)
	if err != nil {
		return err
	}
	d := scorePage{F: f, Rows: rows, Export: exportLink(c, "/scorecard/export.csv")}
	for _, r := range reasons {
		d.Reasons = append(d.Reasons, web.Point{Label: r.Reason, Value: float64(r.Pieces)})
	}
	return c.Render("scorecard", "Processor scorecard", d)
}

func (s *server) scorecardExport(c *web.Ctx) error {
	_, from, to := period(c)
	rows, _, err := s.svc.Scorecard(from, to)
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, []string{r.Processor.Code, r.Processor.Name, whole(int64(r.Due)), whole(int64(r.OnTime)), money(r.OnTimePct()),
			money(r.Turnaround()), whole(r.Inspected), whole(r.Rejected), money(r.RejectPct()), whole(r.Lost), whole(int64(r.CountDiffs)), money(r.Spend)})
	}
	return c.CSV("processor-scorecard.csv", []string{"processor", "name", "lines_due", "on_time", "on_time_pct", "turnaround_days",
		"inspected", "rejected", "reject_pct", "lost", "count_differences", "invoiced"}, out)
}
