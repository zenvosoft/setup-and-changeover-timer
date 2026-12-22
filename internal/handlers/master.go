package handlers

import (
	"zenvosoft.com/setup-and-changeover-timer/internal/domain"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/web"
)

func (s *server) machineList(c *web.Ctx) error {
	rows, err := s.svc.Machines(false)
	if err != nil {
		return err
	}
	return c.Render("machines", "Machines", rows)
}

func (s *server) machineView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.MachineByID(id)
	if err != nil {
		return err
	}
	return c.Render("machine", v.Label(), v)
}

func (s *server) machineNew(c *web.Ctx) error {
	return c.Render("machine_form", "Add machine", recordForm{F: web.NewForm(nil), New: true, Title: "Add machine", Action: "/machines/new", Back: "/machines"})
}

func (s *server) machineCreate(c *web.Ctx) error { return s.machineSave(c, 0) }

func machineEditForm(f *web.Form, id int64) recordForm {
	return recordForm{F: f, Title: "Edit machine", Action: path("/machines/%d/edit", id), Back: path("/machines/%d", id)}
}

func (s *server) machineEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	m, err := s.svc.MachineByID(id)
	if err != nil {
		return err
	}
	return c.Render("machine_form", "Edit machine", machineEditForm(web.NewForm(map[string]string{
		"code": m.Code, "name": m.Name, "area": m.Area, "hour_cost": web.FormatFloat(m.HourCost), "active": web.Checked(m.Active),
	}), id))
}

func (s *server) machineUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.machineSave(c, id)
}

func (s *server) machineSave(c *web.Ctx, id int64) error {
	f := c.Form()
	in := domain.Machine{
		Code:     f.Text("code", "Code", 20, true),
		Name:     f.Text("name", "Name", 80, true),
		Area:     f.Text("area", "Area", 60, false),
		HourCost: f.Float("hour_cost", "Cost of an hour", 0, 1e7, false),
		Active:   f.Bool("active"),
	}
	d := recordForm{F: f, New: true, Title: "Add machine", Action: "/machines/new", Back: "/machines"}
	if id != 0 {
		d = machineEditForm(f, id)
	}
	return saved(c, "machine_form", d, d.Back, "Machine saved.", func() error {
		_, err := s.svc.SaveMachine(c.Actor(), id, in)
		return err
	})
}

type productListPage struct {
	F     *web.Form
	Rows  []domain.Product
	Pager web.Pager
}

func (s *server) productList(c *web.Ctx) error {
	rows, err := s.svc.Products(c.Query("q"), false)
	if err != nil {
		return err
	}
	d := productListPage{F: web.NewForm(map[string]string{"q": c.Query("q")})}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("products", "Products", d)
}

type productForm struct {
	recordForm
	Families []string
}

func (s *server) productForm(f *web.Form, id int64) (productForm, error) {
	d := productForm{recordForm: recordForm{F: f, New: true, Title: "Add product", Action: "/products/new", Back: "/products"}}
	if id != 0 {
		d.recordForm = recordForm{F: f, Title: "Edit product", Action: path("/products/%d/edit", id), Back: "/products"}
	}
	var err error
	d.Families, err = s.svc.Families()
	return d, err
}

func (s *server) productNew(c *web.Ctx) error {
	d, err := s.productForm(web.NewForm(nil), 0)
	if err != nil {
		return err
	}
	return c.Render("product_form", d.Title, d)
}

func (s *server) productCreate(c *web.Ctx) error { return s.productSave(c, 0) }

func (s *server) productEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.ProductByID(id)
	if err != nil {
		return err
	}
	d, err := s.productForm(web.NewForm(map[string]string{"code": p.Code, "name": p.Name, "family": p.Family, "active": web.Checked(p.Active)}), id)
	if err != nil {
		return err
	}
	return c.Render("product_form", d.Title, d)
}

func (s *server) productUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.productSave(c, id)
}

func (s *server) productSave(c *web.Ctx, id int64) error {
	f := c.Form()
	in := domain.Product{
		Code:   f.Text("code", "Code", 30, true),
		Name:   f.Text("name", "Name", 120, false),
		Family: f.Text("family", "Family", 40, false),
		Active: f.Bool("active"),
	}
	d, err := s.productForm(f, id)
	if err != nil {
		return err
	}
	if f.OK() {
		err := s.svc.SaveProduct(c.Actor(), id, in)
		if err == nil {
			return c.Redirect("/products", "ok", "Product saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("product_form", d.Title, d)
}

// nameRow and namePage serve the two short lists, crews and delay reasons.
type nameRow struct {
	ID     int64
	Name   string
	Active bool
}

type namePage struct {
	Title, Base, Label, Hint string
	Rows                     []nameRow
}

func (s *server) crewList(c *web.Ctx) error {
	list, err := s.svc.Crews(false)
	if err != nil {
		return err
	}
	d := namePage{Title: "Crews", Base: "/crews", Label: "Crew", Hint: "A crew is the group that does changeovers together, for example a shift or a setter team. Compare crews, not single people."}
	for _, x := range list {
		d.Rows = append(d.Rows, nameRow{x.ID, x.Name, x.Active})
	}
	return c.Render("names", d.Title, d)
}

func (s *server) reasonList(c *web.Ctx) error {
	list, err := s.svc.Reasons(false)
	if err != nil {
		return err
	}
	d := namePage{Title: "Delay reasons", Base: "/reasons", Label: "Reason", Hint: "Why the work stops during a changeover, for example waiting for the crane, tool missing or first-part inspection."}
	for _, x := range list {
		d.Rows = append(d.Rows, nameRow{x.ID, x.Name, x.Active})
	}
	return c.Render("names", d.Title, d)
}

// saveName reads and saves one line of a short list.
func saveName(c *web.Ctx, back string, id int64, save func(actor string, id int64, name string, active bool) error) error {
	f := c.Form()
	name := f.Text("name", "Name", 60, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := save(c.Actor(), id, name, f.Bool("active")); err != nil {
		return err
	}
	return c.Redirect(back, "ok", "Saved.")
}

func (s *server) crewCreate(c *web.Ctx) error { return saveName(c, "/crews", 0, s.svc.SaveCrew) }

func (s *server) crewUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return saveName(c, "/crews", id, s.svc.SaveCrew)
}

func (s *server) reasonCreate(c *web.Ctx) error { return saveName(c, "/reasons", 0, s.svc.SaveReason) }

func (s *server) reasonUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return saveName(c, "/reasons", id, s.svc.SaveReason)
}
