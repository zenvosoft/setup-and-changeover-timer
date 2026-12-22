package handlers

import (
	"strconv"
	"strings"

	"zenvosoft.com/setup-and-changeover-timer/internal/domain"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/web"
)

type sheetListPage struct {
	F        *web.Form
	Rows     []domain.SheetRow
	Pager    web.Pager
	Machines []web.Option
}

func (s *server) sheetList(c *web.Ctx) error {
	rows, err := s.svc.Sheets(c.Query("q"), queryID(c, "machine"), false)
	if err != nil {
		return err
	}
	d := sheetListPage{F: web.NewForm(map[string]string{"q": c.Query("q"), "machine": c.Query("machine")})}
	if d.Machines, err = s.machineOptions(false); err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("sheets", "Setup sheets", d)
}

type sheetForm struct {
	recordForm
	Machines []web.Option
	Sides    []web.Option
}

// A side is written as "p:ID" for a product, "f:NAME" for a family and "" for
// any product.
func side(product int64, family string) string {
	switch {
	case product != 0:
		return "p:" + whole(product)
	case family != "":
		return "f:" + family
	}
	return ""
}

func readSide(v string) (product int64, family string) {
	if name, ok := strings.CutPrefix(v, "f:"); ok {
		return 0, name
	}
	product, _ = strconv.ParseInt(strings.TrimPrefix(v, "p:"), 10, 64)
	return product, ""
}

func (s *server) sheetForm(f *web.Form, id int64) (sheetForm, error) {
	d := sheetForm{recordForm: recordForm{F: f, New: true, Title: "Add setup sheet", Action: "/sheets/new", Back: "/sheets"}}
	if id != 0 {
		d.recordForm = recordForm{F: f, Title: "Edit setup sheet", Action: path("/sheets/%d/edit", id), Back: path("/sheets/%d", id)}
	}
	families, err := s.svc.Families()
	if err != nil {
		return d, err
	}
	for _, x := range families {
		d.Sides = append(d.Sides, web.Option{Value: "f:" + x, Label: "Family " + x})
	}
	products, err := s.svc.Products("", false)
	if err != nil {
		return d, err
	}
	for _, p := range products {
		d.Sides = append(d.Sides, web.Option{Value: side(p.ID, ""), Label: p.Label()})
	}
	d.Machines, err = s.machineOptions(false)
	return d, err
}

func (s *server) sheetNew(c *web.Ctx) error {
	d, err := s.sheetForm(web.NewForm(map[string]string{"machine": c.Query("machine")}), 0)
	if err != nil {
		return err
	}
	return c.Render("sheet_form", d.Title, d)
}

func (s *server) sheetCreate(c *web.Ctx) error { return s.sheetSave(c, 0) }

func (s *server) sheetEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.SheetByID(id)
	if err != nil {
		return err
	}
	d, err := s.sheetForm(web.NewForm(map[string]string{
		"machine": web.IDString(v.MachineID), "name": v.Name, "from": side(v.FromProduct, v.FromFamily), "to": side(v.ToProduct, v.ToFamily),
		"target": web.FormatFloat(v.Target), "active": web.Checked(v.Active),
	}), id)
	if err != nil {
		return err
	}
	return c.Render("sheet_form", d.Title, d)
}

func (s *server) sheetUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.sheetSave(c, id)
}

func (s *server) sheetSave(c *web.Ctx, id int64) error {
	f := c.Form()
	d, err := s.sheetForm(f, id)
	if err != nil {
		return err
	}
	in := domain.Sheet{
		MachineID: f.ID("machine", "Machine", true),
		Name:      f.Text("name", "Name", 80, true),
		Target:    f.Float("target", "Target", 0.1, 10_000, true),
		Active:    f.Bool("active"),
	}
	in.FromProduct, in.FromFamily = readSide(f.Choice("from", "Old product", d.Sides, false))
	in.ToProduct, in.ToFamily = readSide(f.Choice("to", "New product", d.Sides, false))
	if f.OK() {
		saved, err := s.svc.SaveSheet(c.Actor(), id, in)
		if err == nil {
			return c.Redirect(path("/sheets/%d", saved), "ok", "Setup sheet saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("sheet_form", d.Title, d)
}

type sheetPage struct {
	domain.SheetView
	Machines []web.Option
}

func (s *server) sheetView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d := sheetPage{}
	if d.SheetView, err = s.svc.SheetByID(id); err != nil {
		return err
	}
	if d.Machines, err = s.machineOptions(true); err != nil {
		return err
	}
	return c.Render("sheet", d.Name, d)
}

func (s *server) sheetPrint(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.SheetByID(id)
	if err != nil {
		return err
	}
	return c.Render("sheet_print", v.Name, v)
}

func (s *server) sheetCopy(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	machine := f.ID("machine", "Machine", true)
	if err := formFault(f); err != nil {
		return err
	}
	fresh, err := s.svc.CopySheet(c.Actor(), id, machine)
	if err != nil {
		return err
	}
	return c.Redirect(path("/sheets/%d", fresh), "ok", "Copied with all steps.")
}

func readStep(f *web.Form) domain.Step {
	return domain.Step{
		Name:     f.Text("name", "Step", 120, true),
		Seconds:  f.Float("minutes", "Target", 0, 1440, false) * 60,
		External: f.Bool("external"),
		Pos:      f.Int("pos", "Position", 0, 100, false),
		Note:     f.Text("note", "Tools and settings", 500, false),
	}
}

func (s *server) stepAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	in := readStep(f)
	if err := formFault(f); err != nil {
		return err
	}
	if _, err := s.svc.SaveStep(c.Actor(), id, 0, in); err != nil {
		return err
	}
	return c.Redirect(path("/sheets/%d", id)+"#new-step", "ok", "Step added.")
}

func (s *server) stepEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.StepByID(id)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{
		"name": p.Name, "minutes": web.FormatFloat(p.Seconds / 60), "external": web.Checked(p.External), "pos": whole(p.Pos), "note": p.Note,
	})
	return c.Render("step_form", "Edit step", recordForm{F: f, Title: "Edit step", Action: path("/steps/%d/edit", id), Back: path("/sheets/%d", p.SheetID)})
}

func (s *server) stepUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.StepByID(id)
	if err != nil {
		return err
	}
	f := c.Form()
	in := readStep(f)
	d := recordForm{F: f, Title: "Edit step", Action: path("/steps/%d/edit", id), Back: path("/sheets/%d", p.SheetID)}
	return saved(c, "step_form", d, d.Back, "Step saved.", func() error {
		_, err := s.svc.SaveStep(c.Actor(), 0, id, in)
		return err
	})
}

func (s *server) stepDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	sheet, err := s.svc.DeleteStep(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(path("/sheets/%d", sheet), "ok", "Step removed. Recorded changeovers keep it.")
}

var ideaStates = []web.Option{
	{Value: domain.IdeaOpen, Label: "Open"},
	{Value: domain.IdeaDone, Label: "Done"},
	{Value: domain.IdeaDropped, Label: "Dropped"},
}

type ideaListPage struct {
	F      *web.Form
	Rows   []domain.IdeaRow
	Pager  web.Pager
	States []web.Option
}

func (s *server) ideaList(c *web.Ctx) error {
	rows, err := s.svc.Ideas(c.Query("q"), c.Query("status"))
	if err != nil {
		return err
	}
	d := ideaListPage{F: web.NewForm(map[string]string{"q": c.Query("q"), "status": c.Query("status")}), States: ideaStates}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("ideas", "Improvements", d)
}

type ideaForm struct {
	recordForm
	Sheets []web.Option
	Idea   domain.IdeaRow
}

func (s *server) ideaForm(f *web.Form, id int64) (d ideaForm, err error) {
	d.recordForm = recordForm{F: f, New: true, Title: "Add improvement", Action: "/ideas/new", Back: "/ideas"}
	if id != 0 {
		if d.Idea, err = s.svc.IdeaByID(id); err != nil {
			return d, err
		}
		d.recordForm = recordForm{F: f, Title: "Improvement", Action: path("/ideas/%d/edit", id), Back: "/ideas"}
	}
	list, err := s.svc.Sheets("", 0, false)
	d.Sheets = options(list, func(x domain.SheetRow) (int64, string) { return x.ID, x.Machine.Code + ": " + x.Name })
	return d, err
}

func (s *server) ideaNew(c *web.Ctx) error {
	d, err := s.ideaForm(web.NewForm(map[string]string{"sheet": c.Query("sheet")}), 0)
	if err != nil {
		return err
	}
	return c.Render("idea_form", d.Title, d)
}

func (s *server) ideaCreate(c *web.Ctx) error { return s.ideaSave(c, 0) }

func (s *server) ideaEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	i, err := s.svc.IdeaByID(id)
	if err != nil {
		return err
	}
	d, err := s.ideaForm(web.NewForm(map[string]string{
		"sheet": web.IDString(i.SheetID), "title": i.Title, "owner": i.Owner, "due": web.FormatDate(i.Due), "saves": web.FormatFloat(i.Saves),
	}), id)
	if err != nil {
		return err
	}
	return c.Render("idea_form", d.Title, d)
}

func (s *server) ideaUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.ideaSave(c, id)
}

func (s *server) ideaSave(c *web.Ctx, id int64) error {
	f := c.Form()
	in := domain.Idea{
		SheetID: f.ID("sheet", "Setup sheet", true),
		Title:   f.Text("title", "What will change", 200, true),
		Owner:   f.Text("owner", "Who", 60, false),
		Due:     f.Date("due", "Until", false),
		Saves:   f.Float("saves", "Expected saving", 0, 10_000, false),
	}
	d, err := s.ideaForm(f, id)
	if err != nil {
		return err
	}
	if f.OK() {
		err := s.svc.SaveIdea(c.Actor(), id, in)
		if err == nil {
			return c.Redirect("/ideas", "ok", "Improvement saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("idea_form", d.Title, d)
}

func (s *server) ideaClose(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	status := f.Choice("status", "Status", ideaStates, true)
	result := f.Text("result", "Result", 300, false)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.CloseIdea(c.Actor(), id, status, result); err != nil {
		return err
	}
	return c.Redirect("/ideas", "ok", "Improvement updated.")
}
