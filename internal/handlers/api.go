package handlers

import (
	"zenvosoft.com/setup-and-changeover-timer/internal/domain"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/fault"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/web"
)

type apiChangeover struct {
	ID        int64   `json:"id"`
	Status    string  `json:"status"`
	Machine   string  `json:"machine"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	Crew      string  `json:"crew,omitempty"`
	LastGood  string  `json:"last_good,omitempty"`
	FirstGood string  `json:"first_good,omitempty"`
	Minutes   float64 `json:"minutes"` // so far while the machine stands
	Target    float64 `json:"target_minutes,omitempty"`
	Scrap     float64 `json:"scrap"`
	Counted   bool    `json:"counted"`
}

func forAPI(r domain.ChangeoverRow) apiChangeover {
	return apiChangeover{
		ID: r.ID, Status: r.Status, Machine: r.Machine.Code, From: r.From.Code, To: r.To.Code, Crew: r.Crew.Name,
		LastGood: stamp(r.StoppedAt), FirstGood: stamp(r.GoodAt), Minutes: round2(r.Spent().Minutes()), Target: r.Target, Scrap: r.Scrap, Counted: r.Counts(),
	}
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }

type apiMachine struct {
	ID      int64          `json:"id"`
	Code    string         `json:"code"`
	Name    string         `json:"name"`
	Product string         `json:"product,omitempty"` // left by the last changeover
	Running *apiChangeover `json:"running,omitempty"`
	Next    string         `json:"next_product,omitempty"`
}

// apiMachines lists the machines in use with what is on them.
func (s *server) apiMachines(c *web.Ctx) error {
	rows, err := s.svc.Machines(true)
	if err != nil {
		return err
	}
	out := make([]apiMachine, 0, len(rows))
	for _, m := range rows {
		x := apiMachine{ID: m.ID, Code: m.Code, Name: m.Name, Product: m.Product.Code}
		if m.Running.ID != 0 {
			v, err := s.svc.ChangeoverByID(m.Running.ID)
			if err != nil {
				return err
			}
			run := forAPI(v.ChangeoverRow)
			x.Running = &run
		}
		if len(m.Next) > 0 {
			x.Next = m.Next[0].To.Code
		}
		out = append(out, x)
	}
	return c.JSON(200, map[string]any{"machines": out})
}

// apiChangeovers lists changeovers, newest first, at most 500. Filters: status
// and machine, crew, to as IDs, and the dates since and until.
func (s *server) apiChangeovers(c *web.Ctx) error {
	rows, err := s.svc.Changeovers(changeoverFilter(c))
	if err != nil {
		return err
	}
	out := make([]apiChangeover, 0, min(len(rows), 500))
	for _, r := range rows[:min(len(rows), 500)] {
		out = append(out, forAPI(r))
	}
	return c.JSON(200, map[string]any{"changeovers": out, "total": len(rows)})
}

type apiCell struct {
	From    string  `json:"from"`
	To      string  `json:"to"`
	Minutes float64 `json:"minutes"`
	Source  string  `json:"source"`
	Count   int     `json:"changeovers"`
}

// apiMatrix gives a scheduling system the expected time of every known change.
func (s *server) apiMatrix(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.Matrix(id)
	if err != nil {
		return err
	}
	out := []apiCell{}
	for _, r := range v.Rows {
		for i, x := range r.Cells {
			if x.Known() {
				out = append(out, apiCell{r.From.Code, v.Products[i].Code, round2(x.Minutes), x.Source, x.N})
			}
		}
	}
	return c.JSON(200, map[string]any{"machine": v.Machine.Code, "changes": out})
}

// apiEvent takes the last and the first good part from a machine control. It
// answers 201 when a changeover started or ended and 200 for a repetition.
func (s *server) apiEvent(c *web.Ctx) error {
	var in struct {
		Machine string  `json:"machine"`
		Event   string  `json:"event"`
		From    string  `json:"from"`
		To      string  `json:"to"`
		Crew    string  `json:"crew"`
		Scrap   float64 `json:"scrap"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if in.Scrap < 0 || in.Scrap > 1e9 {
		return fault.Invalid("scrap", "scrap must be 0 or more.")
	}
	row, changed, err := s.svc.Receive(c.Actor(), domain.Signal{Machine: in.Machine, Event: in.Event, From: in.From, To: in.To, Crew: in.Crew, Scrap: in.Scrap})
	if err != nil {
		return err
	}
	status := 200
	if changed {
		status = 201
	}
	return c.JSON(status, forAPI(row))
}
