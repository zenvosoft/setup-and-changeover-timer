// Command setup-and-changeover-timer times changeovers from the last good part
// to the first good part and compares them by product and crew.
package main

import (
	"log"

	"zenvosoft.com/setup-and-changeover-timer/internal/domain"
	"zenvosoft.com/setup-and-changeover-timer/internal/handlers"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/auth"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/web"
	"zenvosoft.com/setup-and-changeover-timer/ui"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	app, err := web.New(web.Config{
		Name:      "Changeover Timer",
		Tagline:   "Time every changeover from the last good part to the first good part, and find out where the minutes go.",
		Accent:    "#9a3412",
		Port:      8012,
		RoleNames: map[string]string{auth.Operator: "Setter"},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Changeovers", Path: "/changeovers", Role: auth.Viewer},
			{Label: "Compare", Path: "/reports/compare", Role: auth.Viewer},
			{Label: "From-to matrix", Path: "/reports/matrix", Role: auth.Viewer},
			{Label: "Best order", Path: "/reports/order", Role: auth.Viewer},
			{Label: "Losses", Path: "/reports/losses", Role: auth.Viewer},
			{Label: "Setup sheets", Path: "/sheets", Role: auth.Viewer},
			{Label: "Improvements", Path: "/ideas", Role: auth.Viewer},
			{Label: "Machines", Path: "/machines", Role: auth.Viewer},
			{Label: "Products", Path: "/products", Role: auth.Viewer},
			{Label: "Crews", Path: "/crews", Role: auth.Viewer},
			{Label: "Delay reasons", Path: "/reasons", Role: auth.Viewer},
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
