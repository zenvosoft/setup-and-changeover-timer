// Package handlers connects the web pages and the API to the domain.
package handlers

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"zenvosoft.com/setup-and-changeover-timer/internal/domain"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/auth"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/fault"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/web"
)

type server struct {
	svc *domain.Service
}

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	s := &server{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, s.dashboard)

	app.Page("GET /changeovers", auth.Viewer, s.changeoverList)
	app.Page("GET /changeovers/export.csv", auth.Viewer, s.changeoverExport)
	app.Page("GET /changeovers/new", auth.Operator, s.planForm)
	app.Page("POST /changeovers/new", auth.Operator, s.plan)
	app.Page("GET /changeovers/record", auth.Operator, s.recordPage)
	app.Page("POST /changeovers/record", auth.Operator, s.record)
	app.Page("GET /changeovers/import", auth.Supervisor, s.importForm)
	app.Page("POST /changeovers/import", auth.Supervisor, s.importText)
	app.Page("GET /changeovers/{id}", auth.Viewer, s.changeoverView)
	app.Page("GET /changeovers/{id}/edit", auth.Supervisor, s.correctForm)
	app.Page("POST /changeovers/{id}/edit", auth.Supervisor, s.correct)
	app.Page("POST /changeovers/{id}/start", auth.Operator, s.start)
	app.Page("POST /changeovers/{id}/finish", auth.Operator, s.finish)
	app.Page("POST /changeovers/{id}/cancel", auth.Operator, s.cancel)
	app.Page("POST /changeovers/{id}/delays", auth.Operator, s.delayStart)
	app.Page("POST /delays/{id}/end", auth.Operator, s.delayEnd)
	app.Page("POST /changeovers/{id}/exclude", auth.Supervisor, s.exclude)
	app.Page("POST /changeovers/{id}/include", auth.Supervisor, s.include)
	app.Page("POST /runs/{id}/start", auth.Operator, s.step("start"))
	app.Page("POST /runs/{id}/end", auth.Operator, s.step("end"))
	app.Page("POST /runs/{id}/skip", auth.Operator, s.step("skip"))
	app.Page("POST /runs/{id}/reset", auth.Operator, s.step("reset"))

	app.Page("GET /sheets", auth.Viewer, s.sheetList)
	app.Page("GET /sheets/new", auth.Supervisor, s.sheetNew)
	app.Page("POST /sheets/new", auth.Supervisor, s.sheetCreate)
	app.Page("GET /sheets/{id}", auth.Viewer, s.sheetView)
	app.Page("GET /sheets/{id}/print", auth.Viewer, s.sheetPrint)
	app.Page("GET /sheets/{id}/edit", auth.Supervisor, s.sheetEdit)
	app.Page("POST /sheets/{id}/edit", auth.Supervisor, s.sheetUpdate)
	app.Page("POST /sheets/{id}/copy", auth.Supervisor, s.sheetCopy)
	app.Page("POST /sheets/{id}/steps", auth.Supervisor, s.stepAdd)
	app.Page("GET /steps/{id}/edit", auth.Supervisor, s.stepEdit)
	app.Page("POST /steps/{id}/edit", auth.Supervisor, s.stepUpdate)
	app.Page("POST /steps/{id}/delete", auth.Supervisor, s.stepDelete)

	app.Page("GET /ideas", auth.Viewer, s.ideaList)
	app.Page("GET /ideas/new", auth.Operator, s.ideaNew)
	app.Page("POST /ideas/new", auth.Operator, s.ideaCreate)
	app.Page("GET /ideas/{id}/edit", auth.Operator, s.ideaEdit)
	app.Page("POST /ideas/{id}/edit", auth.Operator, s.ideaUpdate)
	app.Page("POST /ideas/{id}/close", auth.Operator, s.ideaClose)

	app.Page("GET /machines", auth.Viewer, s.machineList)
	app.Page("GET /machines/new", auth.Supervisor, s.machineNew)
	app.Page("POST /machines/new", auth.Supervisor, s.machineCreate)
	app.Page("GET /machines/{id}", auth.Viewer, s.machineView)
	app.Page("GET /machines/{id}/edit", auth.Supervisor, s.machineEdit)
	app.Page("POST /machines/{id}/edit", auth.Supervisor, s.machineUpdate)
	app.Page("GET /products", auth.Viewer, s.productList)
	app.Page("GET /products/new", auth.Supervisor, s.productNew)
	app.Page("POST /products/new", auth.Supervisor, s.productCreate)
	app.Page("GET /products/{id}/edit", auth.Supervisor, s.productEdit)
	app.Page("POST /products/{id}/edit", auth.Supervisor, s.productUpdate)
	app.Page("GET /crews", auth.Viewer, s.crewList)
	app.Page("POST /crews", auth.Supervisor, s.crewCreate)
	app.Page("POST /crews/{id}/edit", auth.Supervisor, s.crewUpdate)
	app.Page("GET /reasons", auth.Viewer, s.reasonList)
	app.Page("POST /reasons", auth.Supervisor, s.reasonCreate)
	app.Page("POST /reasons/{id}/edit", auth.Supervisor, s.reasonUpdate)

	app.Page("GET /reports/compare", auth.Viewer, s.compare)
	app.Page("GET /reports/compare/export.csv", auth.Viewer, s.compareExport)
	app.Page("GET /reports/matrix", auth.Viewer, s.matrix)
	app.Page("GET /reports/matrix/export.csv", auth.Viewer, s.matrixExport)
	app.Page("GET /reports/order", auth.Viewer, s.order)
	app.Page("GET /reports/losses", auth.Viewer, s.losses)
	app.Page("GET /reports/losses/export.csv", auth.Viewer, s.lossesExport)

	app.API("GET /api/v1/machines", auth.Viewer, s.apiMachines)
	app.API("GET /api/v1/changeovers", auth.Viewer, s.apiChangeovers)
	app.API("GET /api/v1/machines/{id}/matrix", auth.Viewer, s.apiMatrix)
	app.API("POST /api/v1/events", auth.Operator, s.apiEvent)
}

func (s *server) dashboard(c *web.Ctx) error {
	v, err := s.svc.Overview()
	if err != nil {
		return err
	}
	return c.Render("dashboard", "Dashboard", struct {
		domain.Dashboard
		Trend []web.Point
	}{v, trend(v.Months)})
}

// trend turns months into bars.
func trend(months []domain.Group) []web.Point {
	out := make([]web.Point, 0, len(months))
	for _, m := range months {
		out = append(out, web.Point{Label: m.Label, Value: m.Median, Text: fmt.Sprintf("%.1f min (%d)", m.Median, m.N)})
	}
	return out
}

// recordForm is the data of a simple add or edit page.
type recordForm struct {
	F      *web.Form
	New    bool
	Title  string
	Action string
	Back   string
}

// formFault turns the errors of a small form without its own page into one
// message, which is shown on the page the form came from.
func formFault(f *web.Form) error {
	if f.OK() {
		return nil
	}
	messages := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		messages = append(messages, m)
	}
	sort.Strings(messages)
	return fault.Invalid("", "%s", messages[0])
}

// saved finishes an add or edit form: it redirects after success, shows the
// form again for a broken rule, and passes on any other error.
func saved(c *web.Ctx, page string, d recordForm, target, message string, save func() error) error {
	if d.F.OK() {
		err := save()
		if err == nil {
			return c.Redirect(target, "ok", message)
		}
		if !d.F.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid(page, d.Title, d)
}

func queryID(c *web.Ctx, name string) int64 {
	id, err := strconv.ParseInt(c.Query(name), 10, 64)
	if err != nil || id < 1 {
		return 0
	}
	return id
}

// queryDate reads a local calendar date from the address, or the zero time.
func queryDate(c *web.Ctx, name string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", c.Query(name), time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

// dayAfter turns an inclusive end date into an exclusive limit.
func dayAfter(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.AddDate(0, 0, 1)
}

// period reads from and to, defaulting to the last 30 days. Both are dates.
func period(c *web.Ctx) (from, to time.Time) {
	if to = queryDate(c, "to"); to.IsZero() {
		to = domain.Today()
	}
	if from = queryDate(c, "from"); from.IsZero() {
		from = to.AddDate(0, 0, -29)
	}
	return from, to
}

func exportLink(c *web.Ctx, path string) string {
	if c.R.URL.RawQuery == "" {
		return path
	}
	return path + "?" + c.R.URL.RawQuery
}

// stamp formats a time for exports and the API; zero gives "".
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func whole(n int64) string { return strconv.FormatInt(n, 10) }

func decimals(v float64, n int) string { return strconv.FormatFloat(v, 'f', n, 64) }

func path(format string, id int64) string { return fmt.Sprintf(format, id) }

// options turns records into choices.
func options[T any](list []T, one func(T) (int64, string)) []web.Option {
	out := make([]web.Option, 0, len(list))
	for _, x := range list {
		id, label := one(x)
		out = append(out, web.Option{Value: web.IDString(id), Label: label})
	}
	return out
}

func (s *server) machineOptions(activeOnly bool) ([]web.Option, error) {
	list, err := s.svc.Machines(activeOnly)
	return options(list, func(m domain.MachineRow) (int64, string) { return m.ID, m.Label() }), err
}

func (s *server) productOptions(activeOnly bool) ([]web.Option, error) {
	list, err := s.svc.Products("", activeOnly)
	return options(list, func(p domain.Product) (int64, string) { return p.ID, p.Label() }), err
}

func (s *server) crewOptions(activeOnly bool) ([]web.Option, error) {
	list, err := s.svc.Crews(activeOnly)
	return options(list, func(x domain.Crew) (int64, string) { return x.ID, x.Name }), err
}
