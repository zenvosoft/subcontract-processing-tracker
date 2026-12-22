package handlers

import (
	"math"
	"strconv"
	"strings"

	"zenvosoft.com/subcontract-processing-tracker/internal/domain"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/auth"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/fault"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/store"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/web"
)

type readyPage struct {
	F          *web.Form
	Rows       []domain.LotRow
	Processes  []web.Option
	Processors []web.Option
}

func (s *server) ready(c *web.Ctx) error {
	rows, err := s.svc.Ready(queryID(c, "process"))
	if err != nil {
		return err
	}
	d := readyPage{F: filled([]string{"process"}, c), Rows: rows}
	if d.Processes, err = s.processOptions(false); err != nil {
		return err
	}
	if d.Processors, err = s.processorOptions(true); err != nil {
		return err
	}
	return c.Render("ready", "Ready to send", d)
}

func (s *server) shipmentStart(c *web.Ctx) error {
	f := c.Form()
	processor := f.ID("processor_id", "Processor", true)
	if err := formFault(f); err != nil {
		return err
	}
	var ids []int64
	for _, v := range f.Values["lot"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	id, err := s.svc.StartShipment(c.Actor(), processor, ids)
	if err != nil {
		return err
	}
	return c.Redirect(path("/shipments/%d", id), "ok", "Draft created. Check the pieces, pack them and mark them as sent.")
}

var shipmentStates = []web.Option{
	{Value: "away", Label: "Pieces still out"}, {Value: "late", Label: "Overdue"}, {Value: domain.ShipDraft, Label: "Draft"},
	{Value: domain.ShipSent, Label: "At processor"}, {Value: domain.ShipPartial, Label: "Partly back"},
	{Value: domain.ShipComplete, Label: "All back"}, {Value: domain.ShipShort, Label: "Closed short"}, {Value: domain.ShipCancelled, Label: "Cancelled"},
}

type shipmentListPage struct {
	F          *web.Form
	Rows       []domain.ShipmentRow
	Pager      web.Pager
	States     []web.Option
	Processors []web.Option
	Export     string
}

func (s *server) shipmentList(c *web.Ctx) error {
	rows, err := s.svc.Shipments(c.Query("state"), queryID(c, "processor"))
	if err != nil {
		return err
	}
	d := shipmentListPage{F: filled([]string{"state", "processor"}, c), States: shipmentStates, Export: exportLink(c, "/shipments/export.csv")}
	if d.Processors, err = s.processorOptions(false); err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("shipments", "Shipments", d)
}

func (s *server) shipmentExport(c *web.Ctx) error {
	rows, err := s.svc.Shipments(c.Query("state"), queryID(c, "processor"))
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, []string{r.Number(), r.Processor.Code, r.StatusText(), web.FormatDate(r.SentOn), web.FormatDate(r.FirstDue), web.FormatDate(r.Due),
			strconv.Itoa(r.DaysLate()), whole(r.Pieces), whole(r.Missing), money(r.Value), money(r.Kilos), r.OrderNo})
	}
	return c.CSV("shipments.csv", []string{"shipment", "processor", "status", "sent", "first_due", "due", "days_late", "pieces", "missing", "value_out", "kg", "purchase_order"}, out)
}

type shipmentPage struct {
	domain.ShipmentPage
	Today string
}

func (s *server) shipment(c *web.Ctx, page string) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.ShipmentByID(id)
	if err != nil {
		return err
	}
	return c.Render(page, v.Number(), shipmentPage{v, web.FormatDate(domain.Today())})
}

func (s *server) shipmentView(c *web.Ctx) error { return s.shipment(c, "shipment") }

func (s *server) shipmentNote(c *web.Ctx) error { return s.shipment(c, "note") }

func (s *server) shipmentQty(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	line, err := strconv.ParseInt(c.R.PathValue("line"), 10, 64)
	if err != nil {
		return store.ErrNotFound
	}
	f := c.Form()
	qty := f.Int("qty", "Pieces", 0, maxQty, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.SetQty(c.Actor(), id, line, qty); err != nil {
		return err
	}
	return c.Redirect(path("/shipments/%d", id), "ok", "Line saved.")
}

func (s *server) shipmentSend(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	in := domain.SendInput{
		On: f.Date("on", "Send date", true), Carrier: f.Text("carrier", "Carrier", 80, true), Packages: f.Int("packages", "Packages", 1, 10000, true),
		OrderNo: f.Text("order_no", "Purchase order", 40, false), Note: f.Text("note", "Note", 500, false),
	}
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.Send(c.Actor(), id, in); err != nil {
		return err
	}
	return c.Redirect(path("/shipments/%d", id), "ok", "Marked as sent. Print the delivery note for the driver.")
}

func (s *server) shipmentCancel(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := s.svc.CancelShipment(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/ready", "ok", "Draft cancelled. Its pieces are ready to send again.")
}

func (s *server) shipmentPromise(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	due, reason := f.Date("due", "New date", true), f.Text("reason", "Reason", 300, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.Promise(c.Actor(), id, due, reason); err != nil {
		return err
	}
	return c.Redirect(path("/shipments/%d", id), "ok", "New date recorded.")
}

func (s *server) shipmentReceive(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	on, note := f.Date("on", "Date", true), f.Text("their_note", "Their delivery note", 60, true)
	certificate := f.Text("certificate", "Certificate", 80, false)
	counts := map[int64]domain.Count{}
	for key := range f.Values {
		for _, prefix := range []string{"qty_", "stated_"} {
			raw, ok := strings.CutPrefix(key, prefix)
			if !ok {
				continue
			}
			line, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return store.ErrNotFound
			}
			n, v := f.Int(key, "Pieces", 0, maxQty, false), counts[line]
			if prefix == "qty_" {
				v.Qty = n
			} else {
				v.Stated = n
			}
			counts[line] = v
		}
	}
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.Receive(c.Actor(), id, on, note, certificate, counts); err != nil {
		return err
	}
	return c.Redirect(path("/shipments/%d", id), "ok", "Pieces booked in. They wait for inspection now.")
}

func (s *server) shipmentClose(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.CloseShort(c.Actor(), id, reason); err != nil {
		return err
	}
	return c.Redirect(path("/shipments/%d", id), "ok", "Closed. The missing pieces are written off as lost.")
}

func (s *server) shipmentInvoice(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	number, on := f.Text("number", "Invoice number", 60, true), f.Date("on", "Invoice date", true)
	amount := f.Float("amount", "Amount", -maxMoney, maxMoney, true)
	if err := formFault(f); err != nil {
		return err
	}
	inv, err := s.svc.Bill(c.Actor(), id, number, on, amount)
	if err != nil {
		return err
	}
	text := "Invoice entered. It matches the agreed prices."
	if inv.Status == domain.InvoiceQuery {
		text = "Invoice entered. It differs by " + money(inv.Difference()) + " from the agreed prices, so a planner has to decide."
	}
	return c.Redirect(path("/shipments/%d", id), "ok", text)
}

func (s *server) inspectionList(c *web.Ctx) error {
	rows, err := s.svc.Queue()
	if err != nil {
		return err
	}
	d := masterList[domain.ReceiptRow]{}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("inspection", "Incoming inspection", d)
}

var reasons = options("Coating too thin", "Coating too thick", "Bare spots", "Blisters or poor adhesion", "Burnt or rough", "Wrong colour or appearance",
	"Hardness out of limits", "Distorted or out of size", "Wrong process", "Damaged in handling", "Mixed parts", "Other")

func options(names ...string) []web.Option {
	out := make([]web.Option, len(names))
	for i, n := range names {
		out[i] = web.Option{Value: n, Label: n}
	}
	return out
}

type receiptPage struct {
	domain.ReceiptRow
	F       *web.Form
	Reasons []web.Option
	Concede bool
}

func (s *server) receiptView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.ReceiptByID(id)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"accepted": whole(v.Qty), "rejected": "0", "certificate": v.Certificate})
	return c.Render("receipt", "Inspect "+v.Lot.Number(), receiptPage{v, f, reasons, c.User.Can(auth.Supervisor)})
}

// readings accepts numbers separated by spaces, commas, semicolons or lines.
func readings(raw string) ([]float64, error) {
	var out []float64
	for _, p := range strings.FieldsFunc(raw, func(r rune) bool { return strings.ContainsRune(" \t\r\n,;", r) }) {
		v, err := strconv.ParseFloat(p, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fault.Invalid("readings", "%q is not a number. Use a point for decimals and a space between readings.", p)
		}
		out = append(out, v)
	}
	if len(out) > 200 {
		return nil, fault.Invalid("readings", "Enter at most 200 readings.")
	}
	return out, nil
}

func (s *server) receiptInspect(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	in := domain.Result{
		Accepted: f.Int("accepted", "Accepted", 0, maxQty, true), Rejected: f.Int("rejected", "Rejected", 0, maxQty, true),
		Certificate: f.Text("certificate", "Certificate", 80, false), Reason: f.Choice("reason", "Reason", reasons, false),
		Concession: f.Text("concession", "Concession", 300, false), Remark: f.Text("remark", "Remark", 500, false),
	}
	if in.Readings, err = readings(f.Get("readings")); err != nil {
		f.Absorb(err)
	}
	if f.OK() {
		lot, err := s.svc.Inspect(c.Actor(), c.User.Can(auth.Supervisor), id, in)
		if err == nil {
			return c.Redirect(path("/lots/%d", lot), "ok", "Inspection recorded.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	v, err := s.svc.ReceiptByID(id)
	if err != nil {
		return err
	}
	return c.RenderInvalid("receipt", "Inspect "+v.Lot.Number(), receiptPage{v, f, reasons, c.User.Can(auth.Supervisor)})
}

var invoiceStates = []web.Option{
	{Value: domain.InvoiceQuery, Label: "Differs, decide"}, {Value: domain.InvoiceMatched, Label: "Matches"},
	{Value: domain.InvoiceApproved, Label: "Approved"}, {Value: domain.InvoiceRejected, Label: "Rejected"},
}

type invoicePage struct {
	F      *web.Form
	Rows   []domain.InvoiceRow
	Pager  web.Pager
	States []web.Option
	Export string
}

func (s *server) invoiceList(c *web.Ctx) error {
	rows, err := s.svc.Invoices(c.Query("state"))
	if err != nil {
		return err
	}
	d := invoicePage{F: filled([]string{"state"}, c), States: invoiceStates, Export: exportLink(c, "/invoices/export.csv")}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("invoices", "Invoices", d)
}

func (s *server) invoiceExport(c *web.Ctx) error {
	rows, err := s.svc.Invoices(c.Query("state"))
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, []string{r.Invoice.Number, r.Processor.Code, r.Shipment.Number(), web.FormatDate(r.On), money(r.Amount), money(r.Expected),
			money(r.Difference()), r.Invoice.StatusText(), r.Invoice.Note})
	}
	return c.CSV("invoices.csv", []string{"invoice", "processor", "shipment", "date", "amount", "expected", "difference", "status", "note"}, out)
}

func (s *server) invoiceSettle(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	note := f.Text("note", "Reason", 300, true)
	what := f.Choice("what", "Decision", []web.Option{{Value: "approve"}, {Value: "reject"}}, true)
	if err := formFault(f); err != nil {
		return err
	}
	shipment, err := s.svc.SettleInvoice(c.Actor(), id, what == "approve", note)
	if err != nil {
		return err
	}
	return c.Redirect(path("/shipments/%d", shipment), "ok", "Decision recorded.")
}
