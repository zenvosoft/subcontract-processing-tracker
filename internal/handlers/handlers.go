// Package handlers connects the web pages and the API to the domain.
package handlers

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/subcontract-processing-tracker/internal/domain"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/auth"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/fault"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/web"
)

const (
	maxQty   = 10_000_000
	maxMoney = 100_000_000
)

type server struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	s := &server{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, s.dashboard)

	app.Page("GET /lots", auth.Viewer, s.lotList)
	app.Page("GET /lots/export.csv", auth.Viewer, s.lotExport)
	app.Page("GET /lots/new", auth.Operator, s.lotNew)
	app.Page("POST /lots/new", auth.Operator, s.lotCreate)
	app.Page("GET /lots/{id}", auth.Viewer, s.lotView)
	app.Page("GET /lots/{id}/edit", auth.Operator, s.lotEdit)
	app.Page("POST /lots/{id}/edit", auth.Operator, s.lotUpdate)
	app.Page("POST /lots/{id}/cancel", auth.Supervisor, s.lotCancel)
	app.Page("POST /lots/{id}/decide", auth.Supervisor, s.lotDecide)

	app.Page("GET /ready", auth.Viewer, s.ready)
	app.Page("POST /ready", auth.Operator, s.shipmentStart)
	app.Page("GET /shipments", auth.Viewer, s.shipmentList)
	app.Page("GET /shipments/export.csv", auth.Viewer, s.shipmentExport)
	app.Page("GET /shipments/{id}", auth.Viewer, s.shipmentView)
	app.Page("GET /shipments/{id}/note", auth.Viewer, s.shipmentNote)
	app.Page("POST /shipments/{id}/lines/{line}", auth.Operator, s.shipmentQty)
	app.Page("POST /shipments/{id}/send", auth.Operator, s.shipmentSend)
	app.Page("POST /shipments/{id}/cancel", auth.Operator, s.shipmentCancel)
	app.Page("POST /shipments/{id}/promise", auth.Operator, s.shipmentPromise)
	app.Page("POST /shipments/{id}/receive", auth.Operator, s.shipmentReceive)
	app.Page("POST /shipments/{id}/close", auth.Supervisor, s.shipmentClose)
	app.Page("POST /shipments/{id}/invoice", auth.Operator, s.shipmentInvoice)

	app.Page("GET /inspection", auth.Viewer, s.inspectionList)
	app.Page("GET /receipts/{id}", auth.Viewer, s.receiptView)
	app.Page("POST /receipts/{id}", auth.Operator, s.receiptInspect)

	app.Page("GET /invoices", auth.Viewer, s.invoiceList)
	app.Page("GET /invoices/export.csv", auth.Viewer, s.invoiceExport)
	app.Page("POST /invoices/{id}/settle", auth.Supervisor, s.invoiceSettle)

	app.Page("GET /processors", auth.Viewer, s.processorList)
	app.Page("GET /processors/new", auth.Supervisor, s.processorNew)
	app.Page("POST /processors/new", auth.Supervisor, s.processorCreate)
	app.Page("GET /processors/{id}", auth.Viewer, s.processorView)
	app.Page("GET /processors/{id}/edit", auth.Supervisor, s.processorEdit)
	app.Page("POST /processors/{id}/edit", auth.Supervisor, s.processorUpdate)
	app.Page("GET /processors/{id}/approve", auth.Supervisor, s.approvalForm)
	app.Page("POST /processors/{id}/approve", auth.Supervisor, s.approvalSave)
	app.Page("POST /approvals/{id}/withdraw", auth.Supervisor, s.approvalWithdraw)

	app.Page("GET /processes", auth.Viewer, s.processList)
	app.Page("GET /processes/new", auth.Supervisor, s.processNew)
	app.Page("POST /processes/new", auth.Supervisor, s.processCreate)
	app.Page("GET /processes/{id}", auth.Viewer, s.processView)
	app.Page("GET /processes/{id}/edit", auth.Supervisor, s.processEdit)
	app.Page("POST /processes/{id}/edit", auth.Supervisor, s.processUpdate)

	app.Page("GET /scorecard", auth.Viewer, s.scorecard)
	app.Page("GET /scorecard/export.csv", auth.Viewer, s.scorecardExport)
	app.Page("GET /settings", auth.Supervisor, s.settingsForm)
	app.Page("POST /settings", auth.Supervisor, s.settingsSave)

	app.API("POST /api/v1/lots", auth.Operator, s.apiLotCreate)
	app.API("GET /api/v1/lots", auth.Viewer, s.apiLots)
	app.API("GET /api/v1/lots/{id}", auth.Viewer, s.apiLot)
	app.API("GET /api/v1/shipments", auth.Viewer, s.apiShipments)
	app.API("GET /api/v1/scorecard", auth.Viewer, s.apiScorecard)
}

// recordForm is the data of an add or edit page.
type recordForm struct {
	F       *web.Form
	Title   string
	Action  string
	Back    string
	Options []web.Option
}

// formFault turns the errors of a form without its own page into one message.
func formFault(f *web.Form) error {
	if f.OK() {
		return nil
	}
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func path(format string, id int64) string { return fmt.Sprintf(format, id) }

func queryID(c *web.Ctx, name string) int64 {
	id, err := strconv.ParseInt(c.Query(name), 10, 64)
	if err != nil || id < 1 {
		return 0
	}
	return id
}

func exportLink(c *web.Ctx, path string) string {
	if c.R.URL.RawQuery == "" {
		return path
	}
	return path + "?" + c.R.URL.RawQuery
}

func whole(n int64) string { return strconv.FormatInt(n, 10) }

func money(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

func filled(names []string, c *web.Ctx) *web.Form {
	v := map[string]string{}
	for _, n := range names {
		v[n] = c.Query(n)
	}
	return web.NewForm(v)
}

func (s *server) processorOptions(active bool) ([]web.Option, error) {
	list, err := s.svc.Processors("", active)
	out := make([]web.Option, 0, len(list))
	for _, p := range list {
		out = append(out, web.Option{Value: web.IDString(p.ID), Label: p.Label()})
	}
	return out, err
}

func (s *server) processOptions(active bool) ([]web.Option, error) {
	list, err := s.svc.Processes("", active)
	out := make([]web.Option, 0, len(list))
	for _, p := range list {
		out = append(out, web.Option{Value: web.IDString(p.ID), Label: p.Label()})
	}
	return out, err
}

func (s *server) dashboard(c *web.Ctx) error {
	d, err := s.svc.DashboardData()
	if err != nil {
		return err
	}
	return c.Render("dashboard", "Dashboard", d)
}

// weekdays start on Monday on the page; the value is Go's weekday number.
var weekdays = []struct {
	Name, Label string
	Day         time.Weekday
}{
	{"day_1", "Monday", 1}, {"day_2", "Tuesday", 2}, {"day_3", "Wednesday", 3}, {"day_4", "Thursday", 4},
	{"day_5", "Friday", 5}, {"day_6", "Saturday", 6}, {"day_0", "Sunday", 0},
}

func (s *server) settingsForm(c *web.Ctx) error {
	x, err := s.svc.Config()
	if err != nil {
		return err
	}
	v := map[string]string{
		"company": x.Company, "address": x.Address, "holidays": x.Holidays, "invoice_tol": web.FormatFloat(x.InvoiceTol),
		"approval_warn": whole(x.ApprovalWarn), "inspection_max": whole(x.InspectionMax),
	}
	for _, d := range weekdays {
		v[d.Name] = web.Checked(x.Workdays[d.Day])
	}
	return c.Render("settings", "Settings", settingsPage{web.NewForm(v), weekdays})
}

type settingsPage struct {
	F    *web.Form
	Days any
}

func (s *server) settingsSave(c *web.Ctx) error {
	f := c.Form()
	in := domain.Settings{
		Company: f.Text("company", "Company name", 100, true), Address: f.Text("address", "Address", 300, false),
		Holidays: f.Text("holidays", "Days off", 4000, false), InvoiceTol: f.Float("invoice_tol", "Invoice tolerance", 0, 50, true),
		ApprovalWarn:  f.Int("approval_warn", "Days before an approval ends", 0, 365, true),
		InspectionMax: f.Int("inspection_max", "Days until inspection", 0, 60, true),
		Workdays:      make([]bool, 7),
	}
	for _, d := range weekdays {
		in.Workdays[d.Day] = f.Bool(d.Name)
	}
	if f.OK() {
		err := s.svc.SaveConfig(c.Actor(), in)
		if err == nil {
			return c.Redirect("/settings", "ok", "Settings saved. Due dates of shipments already sent do not change.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", settingsPage{f, weekdays})
}
