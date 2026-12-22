package handlers

import (
	"errors"
	"fmt"
	"html/template"

	"zenvosoft.com/setup-and-changeover-timer/internal/domain"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/web"
)

var states = []web.Option{
	{Value: domain.StatePlanned, Label: "Planned"},
	{Value: domain.StateRunning, Label: "Machine stands"},
	{Value: domain.StateDone, Label: "Done"},
	{Value: domain.StateCancelled, Label: "Cancelled"},
}

// choices are the lists used by the changeover forms and filters.
type choices struct {
	Machines, Products, Crews []web.Option
}

func (s *server) choices(activeOnly bool) (d choices, err error) {
	var e1, e2, e3 error
	d.Machines, e1 = s.machineOptions(activeOnly)
	d.Products, e2 = s.productOptions(activeOnly)
	d.Crews, e3 = s.crewOptions(activeOnly)
	return d, errors.Join(e1, e2, e3)
}

type changeoverListPage struct {
	choices
	F      *web.Form
	Rows   []domain.ChangeoverRow
	Pager  web.Pager
	States []web.Option
	Export string
}

func changeoverFilter(c *web.Ctx) domain.Filter {
	return domain.Filter{
		Q: c.Query("q"), Status: c.Query("status"), Machine: queryID(c, "machine"), Crew: queryID(c, "crew"), New: queryID(c, "to"),
		From: queryDate(c, "since"), To: dayAfter(queryDate(c, "until")),
	}
}

func (s *server) changeoverList(c *web.Ctx) error {
	rows, err := s.svc.Changeovers(changeoverFilter(c))
	if err != nil {
		return err
	}
	d := changeoverListPage{States: states, Export: exportLink(c, "/changeovers/export.csv")}
	if d.choices, err = s.choices(false); err != nil {
		return err
	}
	values := make(map[string]string)
	for _, k := range []string{"q", "status", "machine", "crew", "to", "since", "until"} {
		values[k] = c.Query(k)
	}
	d.F = web.NewForm(values)
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("changeovers", "Changeovers", d)
}

func (s *server) changeoverExport(c *web.Ctx) error {
	rows, err := s.svc.Changeovers(changeoverFilter(c))
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		counted := "yes"
		if !r.Counts() {
			counted = "no"
		}
		out = append(out, []string{
			whole(r.ID), r.Status, r.Machine.Code, r.From.Code, r.To.Code, r.Crew.Name, stamp(r.StoppedAt), stamp(r.GoodAt),
			decimals(r.Minutes(), 2), decimals(r.Target, 1), whole(r.People), web.FormatFloat(r.Scrap), counted, r.Source, r.Note,
		})
	}
	return c.CSV("changeovers.csv", []string{
		"id", "status", "machine", "from", "to", "crew", "last_good_utc", "first_good_utc", "minutes", "target_min", "people", "scrap", "counted", "source", "note",
	}, out)
}

type planPage struct {
	choices
	F *web.Form
}

func (s *server) planForm(c *web.Ctx) error {
	d := planPage{F: web.NewForm(map[string]string{"machine": c.Query("machine")})}
	var err error
	if d.choices, err = s.choices(true); err != nil {
		return err
	}
	if id := queryID(c, "machine"); id != 0 {
		m, err := s.svc.MachineByID(id)
		if err != nil {
			return err
		}
		// The next plan starts from what the last one leaves on the machine.
		from := m.Product.ID
		if m.Running.ID != 0 {
			from = m.Running.ToID
		}
		if n := len(m.Next); n > 0 {
			from = m.Next[n-1].ToID
		}
		d.F.Values.Set("from", web.IDString(from))
	}
	return c.Render("changeover_plan", "Plan a changeover", d)
}

func (s *server) plan(c *web.Ctx) error {
	f := c.Form()
	in := domain.Changeover{
		MachineID:  f.ID("machine", "Machine", true),
		FromID:     f.ID("from", "Old product", true),
		ToID:       f.ID("to", "New product", true),
		CrewID:     f.ID("crew", "Crew", false),
		PlannedFor: f.DateTime("planned", "Planned for", false),
		Note:       f.Text("note", "Note", 300, false),
	}
	if f.OK() {
		id, err := s.svc.Plan(c.Actor(), in)
		if err == nil {
			return c.Redirect(path("/changeovers/%d", id), "ok", "Planned. Do the external steps before the machine stops.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d := planPage{F: f}
	var err error
	if d.choices, err = s.choices(true); err != nil {
		return err
	}
	return c.RenderInvalid("changeover_plan", "Plan a changeover", d)
}

type recordData struct {
	recordForm
	choices
	Edit domain.ChangeoverView // for a correction
}

// readTimes reads the fields that a record and a correction share.
func readTimes(f *web.Form) domain.Changeover {
	return domain.Changeover{
		CrewID:    f.ID("crew", "Crew", true),
		StoppedAt: f.DateTime("stopped", "Last good part", true),
		GoodAt:    f.DateTime("good", "First good part", true),
		People:    f.Int("people", "People", 0, 50, false),
		Scrap:     f.Float("scrap", "Scrap", 0, 1e9, false),
		Note:      f.Text("note", "Note", 300, false),
	}
}

func (s *server) recordData(f *web.Form) (recordData, error) {
	d := recordData{recordForm: recordForm{F: f, New: true, Title: "Record a past changeover", Action: "/changeovers/record", Back: "/changeovers"}}
	var err error
	d.choices, err = s.choices(true)
	return d, err
}

func (s *server) recordPage(c *web.Ctx) error {
	d, err := s.recordData(web.NewForm(nil))
	if err != nil {
		return err
	}
	return c.Render("changeover_form", d.Title, d)
}

func (s *server) record(c *web.Ctx) error {
	f := c.Form()
	in := readTimes(f)
	in.MachineID = f.ID("machine", "Machine", true)
	in.FromID = f.ID("from", "Old product", true)
	in.ToID = f.ID("to", "New product", true)
	if f.OK() {
		id, err := s.svc.Record(c.Actor(), in)
		if err == nil {
			return c.Redirect(path("/changeovers/%d", id), "ok", "Recorded.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.recordData(f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("changeover_form", d.Title, d)
}

func (s *server) correctData(c *web.Ctx, f *web.Form) (recordData, error) {
	var d recordData
	id, err := c.PathID()
	if err != nil {
		return d, err
	}
	if d.Edit, err = s.svc.ChangeoverByID(id); err != nil {
		return d, err
	}
	d.recordForm = recordForm{F: f, Title: "Correct a changeover", Action: path("/changeovers/%d/edit", id), Back: path("/changeovers/%d", id)}
	d.choices, err = s.choices(false)
	return d, err
}

func (s *server) correctForm(c *web.Ctx) error {
	d, err := s.correctData(c, nil)
	if err != nil {
		return err
	}
	if d.Edit.Status != domain.StateDone {
		return c.Redirect(d.Back, "error", "Only a finished changeover can be corrected.")
	}
	v := d.Edit
	d.F = web.NewForm(map[string]string{
		"crew": web.IDString(v.CrewID), "stopped": web.FormatDateTime(v.StoppedAt), "good": web.FormatDateTime(v.GoodAt),
		"people": web.IDString(v.People), "scrap": web.FormatFloat(v.Scrap), "note": v.Note,
	})
	return c.Render("changeover_form", d.Title, d)
}

func (s *server) correct(c *web.Ctx) error {
	f := c.Form()
	in := readTimes(f)
	d, err := s.correctData(c, f)
	if err != nil {
		return err
	}
	if f.OK() {
		err := s.svc.Correct(c.Actor(), d.Edit.ID, in)
		if err == nil {
			return c.Redirect(d.Back, "ok", "Corrected.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("changeover_form", d.Title, d)
}

func (s *server) importForm(c *web.Ctx) error {
	return c.Render("changeover_import", "Import changeovers", recordForm{F: web.NewForm(nil)})
}

func (s *server) importText(c *web.Ctx) error {
	f := c.Form()
	text := f.Text("csv", "Rows", 2_000_000, true)
	if f.OK() {
		n, err := s.svc.Import(c.Actor(), text)
		if err == nil {
			return c.Redirect("/changeovers", "ok", fmt.Sprintf("%d changeover(s) imported.", n))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("changeover_import", "Import changeovers", recordForm{F: f})
}

type changeoverPage struct {
	domain.ChangeoverView
	Crews    []web.Option
	Reasons  []web.Option
	Timeline template.HTML
}

// stepTable is the data of one table of steps.
type stepTable struct {
	Rows []domain.RunRow
	View web.View
	Edit bool // show the buttons
	Undo bool // times can still be cleared
}

// Steps lets the template pass several values to the table of steps.
func (changeoverPage) Steps(rows []domain.RunRow, v web.View, edit, undo bool) stepTable {
	return stepTable{rows, v, edit, undo}
}

func (s *server) changeoverView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d := changeoverPage{}
	if d.ChangeoverView, err = s.svc.ChangeoverByID(id); err != nil {
		return err
	}
	if d.Crews, err = s.crewOptions(true); err != nil {
		return err
	}
	reasons, err := s.svc.Reasons(true)
	if err != nil {
		return err
	}
	d.Reasons = options(reasons, func(r domain.Reason) (int64, string) { return r.ID, r.Name })
	if d.Status == domain.StateDone {
		d.Timeline = timeline(d.ChangeoverView)
	}
	return c.Render("changeover", fmt.Sprintf("%s: %s to %s", d.Machine.Code, d.From.Code, d.To.Code), d)
}

// onChangeover runs an action on a changeover and returns to its page.
func onChangeover(c *web.Ctx, message string, act func(id int64, f *web.Form) error) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := act(id, c.Form()); err != nil {
		return err
	}
	return c.Redirect(path("/changeovers/%d", id), "ok", message)
}

func (s *server) start(c *web.Ctx) error {
	return onChangeover(c, "The clock is running.", func(id int64, f *web.Form) error {
		crew := f.ID("crew", "Crew", true)
		people := f.Int("people", "People", 0, 50, false)
		if err := formFault(f); err != nil {
			return err
		}
		return s.svc.Start(c.Actor(), id, crew, people)
	})
}

func (s *server) finish(c *web.Ctx) error {
	return onChangeover(c, "First good part recorded.", func(id int64, f *web.Form) error {
		scrap := f.Float("scrap", "Scrap", 0, 1e9, false)
		note := f.Text("note", "Note", 300, false)
		if err := formFault(f); err != nil {
			return err
		}
		return s.svc.Finish(c.Actor(), id, scrap, note)
	})
}

func (s *server) cancel(c *web.Ctx) error {
	return onChangeover(c, "Cancelled.", func(id int64, f *web.Form) error {
		why := f.Text("why", "Reason", 200, true)
		if err := formFault(f); err != nil {
			return err
		}
		return s.svc.Cancel(c.Actor(), id, why)
	})
}

func (s *server) delayStart(c *web.Ctx) error {
	return onChangeover(c, "The delay is being timed.", func(id int64, f *web.Form) error {
		reason := f.ID("reason", "Reason", true)
		note := f.Text("note", "Note", 200, false)
		if err := formFault(f); err != nil {
			return err
		}
		return s.svc.StartDelay(c.Actor(), id, reason, note)
	})
}

func (s *server) delayEnd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	changeover, err := s.svc.EndDelay(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(path("/changeovers/%d", changeover), "ok", "The delay is over.")
}

func (s *server) exclude(c *web.Ctx) error {
	return onChangeover(c, "Left out of all comparisons.", func(id int64, f *web.Form) error {
		why := f.Text("why", "Reason", 200, true)
		if err := formFault(f); err != nil {
			return err
		}
		return s.svc.Exclude(c.Actor(), id, why)
	})
}

func (s *server) include(c *web.Ctx) error {
	return onChangeover(c, "Counted again.", func(id int64, _ *web.Form) error { return s.svc.Exclude(c.Actor(), id, "") })
}

// step returns the handler for one button of a step.
func (s *server) step(act string) web.Handler {
	return func(c *web.Ctx) error {
		id, err := c.PathID()
		if err != nil {
			return err
		}
		changeover, err := s.svc.Step(c.Actor(), id, act)
		if err != nil {
			return err
		}
		return c.Redirect(path("/changeovers/%d", changeover)+"#steps", "", "")
	}
}
