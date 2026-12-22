// Command subcontract-processing-tracker follows parts that are sent out for
// plating, heat treatment and other outside processes.
package main

import (
	"log"

	"zenvosoft.com/subcontract-processing-tracker/internal/domain"
	"zenvosoft.com/subcontract-processing-tracker/internal/handlers"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/auth"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/web"
	"zenvosoft.com/subcontract-processing-tracker/ui"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	app, err := web.New(web.Config{
		Name:      "Subcontract Processing",
		Tagline:   "Know which parts are at the plater, when they are due back, and whether they came back right.",
		Accent:    "#155e75",
		Port:      8025,
		RoleNames: map[string]string{auth.Operator: "Shipping and inspection", auth.Supervisor: "Subcontract planner"},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Ready to send", Path: "/ready", Role: auth.Viewer},
			{Label: "Shipments", Path: "/shipments", Role: auth.Viewer},
			{Label: "Incoming inspection", Path: "/inspection", Role: auth.Viewer},
			{Label: "Lots", Path: "/lots", Role: auth.Viewer},
			{Label: "Invoices", Path: "/invoices", Role: auth.Viewer},
			{Label: "Processor scorecard", Path: "/scorecard", Role: auth.Viewer},
			{Label: "Processors", Path: "/processors", Role: auth.Viewer},
			{Label: "Processes", Path: "/processes", Role: auth.Viewer},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		return err
	}
	handlers.Register(app, domain.New(app.DB, app.Audit))
	return app.Run()
}
