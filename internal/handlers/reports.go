package handlers

import (
	"fmt"
	"strings"

	"zenvosoft.com/setup-and-changeover-timer/internal/domain"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/web"
)

// reportFilter reads the filter of the reports; the default is 90 days, since
// a changeover may happen only a few times a month.
func reportFilter(c *web.Ctx) (domain.Filter, *web.Form) {
	from, to := period(c)
	if c.Query("from") == "" {
		from = to.AddDate(0, 0, -89)
	}
	f := domain.Filter{Machine: queryID(c, "machine"), Crew: queryID(c, "crew"), New: queryID(c, "product"), Family: c.Query("family"), From: from, To: dayAfter(to)}
	return f, web.NewForm(map[string]string{
		"from": web.FormatDate(from), "to": web.FormatDate(to), "machine": c.Query("machine"), "crew": c.Query("crew"),
		"product": c.Query("product"), "family": c.Query("family"),
	})
}

type comparePage struct {
	domain.Comparison
	Lists      choices
	F          *web.Form
	FamilyList []web.Option
	Trend      []web.Point
	Exports    []web.Option // link and label
}

func (s *server) compare(c *web.Ctx) error {
	filter, form := reportFilter(c)
	v, err := s.svc.Compare(filter)
	if err != nil {
		return err
	}
	d := comparePage{Comparison: v, F: form, Trend: trend(v.Months)}
	if d.Lists, err = s.choices(false); err != nil {
		return err
	}
	families, err := s.svc.Families()
	if err != nil {
		return err
	}
	for _, x := range families {
		d.FamilyList = append(d.FamilyList, web.Option{Value: x, Label: x})
	}
	for _, by := range groupings {
		q := c.R.URL.Query()
		q.Set("by", by.Value)
		d.Exports = append(d.Exports, web.Option{Value: "/reports/compare/export.csv?" + q.Encode(), Label: by.Label})
	}
	return c.Render("compare", "Compare", d)
}

var groupings = []web.Option{{Value: "crew", Label: "Crews"}, {Value: "product", Label: "Products"}, {Value: "machine", Label: "Machines"}, {Value: "change", Label: "Changes"}}

func (s *server) compareExport(c *web.Ctx) error {
	filter, _ := reportFilter(c)
	v, err := s.svc.Compare(filter)
	if err != nil {
		return err
	}
	by, rows := "crew", v.Crews
	switch c.Query("by") {
	case "product":
		by, rows = "product", v.Products
	case "machine":
		by, rows = "machine", v.Machines
	case "change":
		by, rows = "change", v.Changes
	}
	out := make([][]string, 0, len(rows))
	for _, g := range rows {
		index := ""
		if g.IndexN > 0 {
			index = decimals(g.Index, 1)
		}
		out = append(out, []string{
			g.Label, fmt.Sprint(g.N), decimals(g.Median, 1), decimals(g.Mean, 1), decimals(g.Best, 1), decimals(g.Worst, 1),
			decimals(g.OnTarget, 1), decimals(g.Lost, 1), decimals(g.Hours, 2), web.FormatFloat(g.Scrap), index, fmt.Sprint(g.IndexN),
		})
	}
	return c.CSV("compare-"+by+".csv", []string{
		by, "changeovers", "median_min", "mean_min", "best_min", "worst_min", "on_target_pct", "above_target_min", "standstill_h", "scrap", "like_for_like_index", "index_changeovers",
	}, out)
}

type matrixPage struct {
	domain.Matrix
	F        *web.Form
	Machines []web.Option
}

// chosenMachine is the machine of the address, or the first one.
func (s *server) chosenMachine(c *web.Ctx) (int64, []web.Option, error) {
	list, err := s.machineOptions(true)
	id := queryID(c, "machine")
	if id == 0 && len(list) > 0 {
		_, err2 := fmt.Sscan(list[0].Value, &id)
		if err == nil {
			err = err2
		}
	}
	return id, list, err
}

func (s *server) matrix(c *web.Ctx) error {
	id, list, err := s.chosenMachine(c)
	if err != nil {
		return err
	}
	d := matrixPage{F: web.NewForm(map[string]string{"machine": web.IDString(id)}), Machines: list}
	if id != 0 {
		if d.Matrix, err = s.svc.Matrix(id); err != nil {
			return err
		}
	}
	return c.Render("matrix", "From-to matrix", d)
}

func (s *server) matrixExport(c *web.Ctx) error {
	id, _, err := s.chosenMachine(c)
	if err != nil {
		return err
	}
	var v domain.Matrix
	if id != 0 {
		if v, err = s.svc.Matrix(id); err != nil {
			return err
		}
	}
	var out [][]string
	for _, r := range v.Rows {
		for i, cell := range r.Cells {
			if cell.Known() {
				out = append(out, []string{v.Machine.Code, r.From.Code, v.Products[i].Code, decimals(cell.Minutes, 1), cell.Source, fmt.Sprint(cell.N)})
			}
		}
	}
	return c.CSV("changeover-matrix.csv", []string{"machine", "from", "to", "minutes", "source", "changeovers"}, out)
}

type orderPage struct {
	domain.Advice
	F        *web.Form
	Machines []web.Option
	Codes    []domain.Product
	Shown    bool
}

func (s *server) order(c *web.Ctx) error {
	d := orderPage{F: web.NewForm(map[string]string{"machine": c.Query("machine"), "start": c.Query("start"), "products": c.Query("products")})}
	var err error
	if d.Machines, err = s.machineOptions(true); err != nil {
		return err
	}
	if d.Codes, err = s.svc.Products("", true); err != nil {
		return err
	}
	if c.Query("products") == "" {
		return c.Render("order", "Best order", d)
	}
	codes := strings.FieldsFunc(c.Query("products"), func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\t' || r == '\r' })
	d.Advice, err = s.svc.BestOrder(queryID(c, "machine"), c.Query("start"), codes)
	if err != nil {
		if !d.F.Absorb(err) {
			return err
		}
		return c.RenderInvalid("order", "Best order", d)
	}
	d.Shown = true
	return c.Render("order", "Best order", d)
}

type lossPage struct {
	domain.Losses
	choices
	F      *web.Form
	Export string
	Bars   []web.Point
}

func (s *server) losses(c *web.Ctx) error {
	filter, form := reportFilter(c)
	v, err := s.svc.LossReport(filter)
	if err != nil {
		return err
	}
	d := lossPage{Losses: v, F: form, Export: exportLink(c, "/reports/losses/export.csv")}
	if d.choices, err = s.choices(false); err != nil {
		return err
	}
	for _, r := range v.Reasons {
		d.Bars = append(d.Bars, web.Point{Label: r.Name, Value: r.Minutes, Text: fmt.Sprintf("%.1f min", r.Minutes)})
	}
	return c.Render("losses", "Losses", d)
}

func (s *server) lossesExport(c *web.Ctx) error {
	filter, _ := reportFilter(c)
	v, err := s.svc.LossReport(filter)
	if err != nil {
		return err
	}
	var out [][]string
	for _, r := range v.Reasons {
		out = append(out, []string{"delay", r.Name, "", "", fmt.Sprint(r.N), decimals(r.Minutes, 2)})
	}
	for _, x := range v.Steps {
		out = append(out, []string{"external step while standing", x.Step, x.Machine, x.Sheet, fmt.Sprint(x.N), decimals(x.Minutes, 2)})
	}
	return c.CSV("losses.csv", []string{"kind", "name", "machine", "setup_sheet", "times", "minutes"}, out)
}
