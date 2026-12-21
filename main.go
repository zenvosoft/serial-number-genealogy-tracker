// Command serial-number-genealogy-tracker links finished units to the
// components and lots inside them.
package main

import (
	"log"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/domain"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/handlers"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/auth"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/web"
	"zenvosoft.com/serial-number-genealogy-tracker/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:    "Serial Number Genealogy Tracker",
		Tagline: "Link finished units to the components inside them",
		Accent:  "#4338ca",
		Port:    8007,
		RoleNames: map[string]string{
			auth.Viewer:     "Viewer",
			auth.Operator:   "Assembler",
			auth.Supervisor: "Quality lead",
		},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Build station", Path: "/station", Role: auth.Operator},
			{Label: "Units", Path: "/units", Role: auth.Viewer},
			{Label: "Lots", Path: "/lots", Role: auth.Viewer},
			{Label: "Parts and BOMs", Path: "/parts", Role: auth.Viewer},
			{Label: "Recall search", Path: "/trace", Role: auth.Viewer},
			{Label: "Reports", Path: "/reports", Role: auth.Viewer},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	svc := domain.New(app.DB, app.Audit)
	handlers.Register(app, svc)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
