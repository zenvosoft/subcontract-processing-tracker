package handlers

import (
	"time"

	"zenvosoft.com/subcontract-processing-tracker/internal/domain"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/web"
)

type masterList[T any] struct {
	F     *web.Form
	Rows  []T
	Pager web.Pager
}

func (s *server) processorList(c *web.Ctx) error {
	rows, err := s.svc.Processors(c.Query("q"), false)
	if err != nil {
		return err
	}
	d := masterList[domain.Processor]{F: filled([]string{"q"}, c)}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("processors", "Processors", d)
}

func (s *server) processorView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.ProcessorByID(id)
	if err != nil {
		return err
	}
	if len(v.Shipments) > 20 {
		v.Shipments = v.Shipments[:20]
	}
	return c.Render("processor", v.Label(), v)
}

func processorForm(f *web.Form, id int64) recordForm {
	if id == 0 {
		return recordForm{F: f, Title: "Add processor", Action: "/processors/new", Back: "/processors"}
	}
	return recordForm{F: f, Title: "Edit processor", Action: path("/processors/%d/edit", id), Back: path("/processors/%d", id)}
}

func (s *server) processorNew(c *web.Ctx) error {
	d := processorForm(web.NewForm(map[string]string{"active": "on", "transit": "1"}), 0)
	return c.Render("processor_form", d.Title, d)
}

func (s *server) processorEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.ProcessorByID(id)
	if err != nil {
		return err
	}
	d := processorForm(web.NewForm(map[string]string{
		"code": p.Code, "name": p.Name, "contact": p.Contact, "email": p.Email, "phone": p.Phone, "address": p.Address,
		"transit": whole(p.Transit), "note": p.Note, "active": web.Checked(p.Active),
	}), id)
	return c.Render("processor_form", d.Title, d)
}

func (s *server) processorCreate(c *web.Ctx) error { return s.processorSave(c, 0) }

func (s *server) processorUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.processorSave(c, id)
}

func (s *server) processorSave(c *web.Ctx, id int64) error {
	f := c.Form()
	in := domain.Processor{
		Code: f.Text("code", "Code", 20, true), Name: f.Text("name", "Name", 100, true),
		Contact: f.Text("contact", "Contact person", 100, false), Email: f.Text("email", "Email", 120, false),
		Phone: f.Text("phone", "Phone", 40, false), Address: f.Text("address", "Address", 300, false),
		Transit: f.Int("transit", "Transport days", 0, 60, true), Note: f.Text("note", "Note", 1000, false), Active: f.Bool("active"),
	}
	if f.OK() {
		saved, err := s.svc.SaveProcessor(c.Actor(), id, in)
		if err == nil {
			return c.Redirect(path("/processors/%d", saved), "ok", "Processor saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d := processorForm(f, id)
	return c.RenderInvalid("processor_form", d.Title, d)
}

func (s *server) processList(c *web.Ctx) error {
	rows, err := s.svc.Processes(c.Query("q"), false)
	if err != nil {
		return err
	}
	d := masterList[domain.Process]{F: filled([]string{"q"}, c)}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("processes", "Processes", d)
}

func (s *server) processView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.ProcessByID(id)
	if err != nil {
		return err
	}
	return c.Render("process", v.Label(), v)
}

func processForm(f *web.Form, id int64) recordForm {
	if id == 0 {
		return recordForm{F: f, Title: "Add process", Action: "/processes/new", Back: "/processes"}
	}
	return recordForm{F: f, Title: "Edit process", Action: path("/processes/%d/edit", id), Back: path("/processes/%d", id)}
}

func (s *server) processNew(c *web.Ctx) error {
	d := processForm(web.NewForm(map[string]string{"active": "on", "needs_cert": "on"}), 0)
	return c.Render("process_form", d.Title, d)
}

// optional leaves a field empty when the number is not set.
func optional(v float64) string {
	if v == 0 {
		return ""
	}
	return web.FormatFloat(v)
}

func (s *server) processEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.ProcessByID(id)
	if err != nil {
		return err
	}
	d := processForm(web.NewForm(map[string]string{
		"code": p.Code, "name": p.Name, "spec": p.Spec, "instructions": p.Instructions, "needs_cert": web.Checked(p.NeedsCert),
		"unit": p.Unit, "low": optional(p.Low), "high": optional(p.High), "readings": web.IDString(p.Readings), "active": web.Checked(p.Active),
	}), id)
	return c.Render("process_form", d.Title, d)
}

func (s *server) processCreate(c *web.Ctx) error { return s.processSave(c, 0) }

func (s *server) processUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.processSave(c, id)
}

func (s *server) processSave(c *web.Ctx, id int64) error {
	f := c.Form()
	in := domain.Process{
		Code: f.Text("code", "Code", 20, true), Name: f.Text("name", "Name", 100, true), Spec: f.Text("spec", "Specification", 200, true),
		Instructions: f.Text("instructions", "Instructions", 1000, false), NeedsCert: f.Bool("needs_cert"), Unit: f.Text("unit", "Unit", 12, false),
		Low: f.Float("low", "Lower limit", 0, 1e6, false), High: f.Float("high", "Upper limit", 0, 1e6, false),
		Readings: f.Int("readings", "Readings", 1, 50, false), Active: f.Bool("active"),
	}
	if f.OK() {
		saved, err := s.svc.SaveProcess(c.Actor(), id, in)
		if err == nil {
			return c.Redirect(path("/processes/%d", saved), "ok", "Process saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d := processForm(f, id)
	return c.RenderInvalid("process_form", d.Title, d)
}

var bases = []web.Option{{Value: domain.PerPiece, Label: "Per piece"}, {Value: domain.PerKilo, Label: "Per kilogram"}, {Value: domain.PerLot, Label: "Per line, any quantity"}}

type approvalPage struct {
	recordForm
	Processor domain.Processor
	Bases     []web.Option
}

func (s *server) approvalData(f *web.Form, id int64) (approvalPage, error) {
	p, err := s.svc.ProcessorByID(id)
	if err != nil {
		return approvalPage{}, err
	}
	options, err := s.processOptions(true)
	d := approvalPage{Processor: p.Processor, Bases: bases}
	d.recordForm = recordForm{F: f, Title: "Approve a process", Action: path("/processors/%d/approve", id), Back: path("/processors/%d", id), Options: options}
	return d, err
}

func (s *server) approvalForm(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v := map[string]string{"process_id": c.Query("process"), "valid_until": web.FormatDate(time.Now().AddDate(1, 0, 0)), "lead_days": "5"}
	p, err := s.svc.ProcessorByID(id)
	if err != nil {
		return err
	}
	for _, a := range p.Approvals {
		if a.ProcessID == queryID(c, "process") {
			v["reference"], v["lead_days"], v["basis"] = a.Reference, whole(a.LeadDays), a.Basis
			v["price"], v["min_charge"] = web.FormatFloat(a.Price), optional(a.MinCharge)
		}
	}
	d, err := s.approvalData(web.NewForm(v), id)
	if err != nil {
		return err
	}
	return c.Render("approval_form", d.Title, d)
}

func (s *server) approvalSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	d, err := s.approvalData(f, id)
	if err != nil {
		return err
	}
	f.Choice("process_id", "Process", d.Options, true)
	in := domain.Approval{
		ProcessorID: id, ProcessID: f.ID("process_id", "Process", true), Reference: f.Text("reference", "Reference", 100, true),
		ValidUntil: f.Date("valid_until", "Valid until", true), LeadDays: f.Int("lead_days", "Processing days", 0, 200, true),
		Basis: f.Choice("basis", "Price basis", bases, true), Price: f.Float("price", "Price", 0, maxMoney, true),
		MinCharge: f.Float("min_charge", "Minimum charge", 0, maxMoney, false),
	}
	if f.OK() {
		err := s.svc.Approve(c.Actor(), in)
		if err == nil {
			return c.Redirect(d.Back, "ok", "Approval saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("approval_form", d.Title, d)
}

func (s *server) approvalWithdraw(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	if err := formFault(f); err != nil {
		return err
	}
	p, err := s.svc.Withdraw(c.Actor(), id, reason)
	if err != nil {
		return err
	}
	return c.Redirect(path("/processors/%d", p), "ok", "Approval withdrawn. Nothing new can be sent for this process.")
}
