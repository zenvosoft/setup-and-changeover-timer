package domain

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/setup-and-changeover-timer/internal/platform/audit"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/fault"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/store"
)

// SaveMachine adds (id 0) or changes a machine.
func (s *Service) SaveMachine(actor string, id int64, in Machine) (int64, error) {
	in.Code = code(in.Code)
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.machines.First(tx, func(m Machine) bool { return m.Code == in.Code && m.ID != id }); dup {
			return fault.Invalid("code", "There is already a machine %s.", in.Code)
		}
		if id == 0 {
			in.Active = true
			if err := s.machines.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
			return s.audit.Add(tx, actor, "added", "machine", id, in.Label())
		}
		old, err := s.machines.Get(tx, id)
		if err != nil {
			return err
		}
		if _, busy := s.running(tx, id); busy && !in.Active {
			return fault.Invalid("active", "A changeover is running on %s. Finish it first.", old.Code)
		}
		in.Meta = old.Meta
		if err := s.machines.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "machine", id, in.Label())
	})
	return id, err
}

// SaveProduct adds (id 0) or changes a product.
func (s *Service) SaveProduct(actor string, id int64, in Product) error {
	in.Code = code(in.Code)
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.products.First(tx, func(p Product) bool { return p.Code == in.Code && p.ID != id }); dup {
			return fault.Invalid("code", "There is already a product %s.", in.Code)
		}
		if f := s.family(tx, in.Family); f != "" {
			in.Family = f // one spelling per family
		}
		if id == 0 {
			in.Active = true
			if err := s.products.Insert(tx, &in); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "added", "product", in.ID, in.Label())
		}
		old, err := s.products.Get(tx, id)
		if err != nil {
			return err
		}
		in.Meta = old.Meta
		if err := s.products.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "product", id, in.Label())
	})
}

// family returns the spelling already in use for a family, or "".
func (s *Service) family(tx *store.Tx, name string) string {
	p, ok := s.products.First(tx, func(p Product) bool { return name != "" && strings.EqualFold(p.Family, name) })
	if !ok {
		return ""
	}
	return p.Family
}

// SaveCrew adds (id 0) or changes a crew.
func (s *Service) SaveCrew(actor string, id int64, name string, active bool) error {
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.crews.First(tx, func(c Crew) bool { return strings.EqualFold(c.Name, name) && c.ID != id }); dup {
			return fault.Invalid("name", "There is already a crew %s.", name)
		}
		c, action := Crew{Name: name, Active: true}, "added"
		var err error
		if id == 0 {
			err = s.crews.Insert(tx, &c)
		} else {
			if c, err = s.crews.Get(tx, id); err != nil {
				return err
			}
			c.Name, c.Active, action = name, active, "changed"
			err = s.crews.Update(tx, &c)
		}
		if err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "crew", c.ID, name)
	})
}

// SaveReason adds (id 0) or changes a delay reason.
func (s *Service) SaveReason(actor string, id int64, name string, active bool) error {
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.reasons.First(tx, func(r Reason) bool { return strings.EqualFold(r.Name, name) && r.ID != id }); dup {
			return fault.Invalid("name", "There is already a reason %s.", name)
		}
		r, action := Reason{Name: name, Active: true}, "added"
		var err error
		if id == 0 {
			err = s.reasons.Insert(tx, &r)
		} else {
			if r, err = s.reasons.Get(tx, id); err != nil {
				return err
			}
			r.Name, r.Active, action = name, active, "changed"
			err = s.reasons.Update(tx, &r)
		}
		if err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "reason", r.ID, name)
	})
}

// MachineRow is a machine with what is on it.
type MachineRow struct {
	Machine
	Product Product    // on the machine now, according to the last changeover
	Since   time.Time  // first good part of that product
	Running Changeover // ID 0 when the machine is not being changed
	To      Product    // of the running changeover
	Next    []ChangeoverRow
	Count   int // changeovers in the last 30 days
	Median  float64
	Hours   float64 // standstill in the last 30 days
	Cost    float64
}

func (s *Service) machineRow(tx *store.Tx, m Machine) MachineRow {
	r := MachineRow{Machine: m}
	if last, ok := s.last(tx, m.ID); ok {
		r.Product, _ = s.products.Get(tx, last.ToID)
		r.Since = last.GoodAt
	}
	if c, ok := s.running(tx, m.ID); ok {
		r.Running = c
		r.To, _ = s.products.Get(tx, c.ToID)
	}
	for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.MachineID == m.ID && c.Status == StatePlanned }) {
		r.Next = append(r.Next, s.row(tx, c))
	}
	byPlan(r.Next)
	since := Today().AddDate(0, 0, -29)
	var times []float64
	for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.MachineID == m.ID && c.Counts() && !c.GoodAt.Before(since) }) {
		times = append(times, c.Minutes())
		r.Hours += c.Minutes() / 60
	}
	r.Count, r.Median, r.Cost = len(times), median(times), r.Hours*m.HourCost
	return r
}

// last is the newest finished changeover of a machine that counts.
func (s *Service) last(tx *store.Tx, machineID int64) (Changeover, bool) {
	var best Changeover
	for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.MachineID == machineID && c.Counts() }) {
		if best.ID == 0 || c.GoodAt.After(best.GoodAt) {
			best = c
		}
	}
	return best, best.ID != 0
}

func (s *Service) running(tx *store.Tx, machineID int64) (Changeover, bool) {
	return s.changeovers.First(tx, func(c Changeover) bool { return c.MachineID == machineID && c.Status == StateRunning })
}

// Machines lists machines by code.
func (s *Service) Machines(activeOnly bool) ([]MachineRow, error) {
	var out []MachineRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, m := range s.machines.List(tx, func(m Machine) bool { return m.Active || !activeOnly }) {
			out = append(out, s.machineRow(tx, m))
		}
		return nil
	})
	slices.SortStableFunc(out, func(a, b MachineRow) int { return cmp.Compare(a.Code, b.Code) })
	return out, err
}

// MachineView is a machine with its sheets and history.
type MachineView struct {
	MachineRow
	Sheets  []SheetRow
	Recent  []ChangeoverRow
	History []audit.Entry
}

// MachineByID returns one machine.
func (s *Service) MachineByID(id int64) (MachineView, error) {
	var v MachineView
	err := s.db.View(func(tx *store.Tx) error {
		m, err := s.machines.Get(tx, id)
		if err != nil {
			return err
		}
		v.MachineRow = s.machineRow(tx, m)
		for _, x := range s.sheets.List(tx, func(x Sheet) bool { return x.MachineID == id && x.Active }) {
			v.Sheets = append(v.Sheets, s.sheetRow(tx, x))
		}
		for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.MachineID == id && c.Status == StateDone }) {
			v.Recent = append(v.Recent, s.row(tx, c))
		}
		newest(v.Recent)
		v.Recent = v.Recent[:min(len(v.Recent), 15)]
		v.History = s.audit.For(tx, "machine", id)
		return nil
	})
	return v, err
}

// Products lists products by code.
func (s *Service) Products(q string, activeOnly bool) ([]Product, error) {
	var out []Product
	err := s.db.View(func(tx *store.Tx) error {
		out = s.products.List(tx, func(p Product) bool {
			return (p.Active || !activeOnly) && has(p.Code+" "+p.Name+" "+p.Family, q)
		})
		return nil
	})
	slices.SortStableFunc(out, func(a, b Product) int { return cmp.Compare(a.Code, b.Code) })
	return out, err
}

// ProductByID returns one product.
func (s *Service) ProductByID(id int64) (p Product, err error) {
	err = s.db.View(func(tx *store.Tx) error { p, err = s.products.Get(tx, id); return err })
	return p, err
}

// Families lists the families in use.
func (s *Service) Families() ([]string, error) {
	list, err := s.Products("", false)
	var out []string
	for _, p := range list {
		if p.Family != "" && !slices.Contains(out, p.Family) {
			out = append(out, p.Family)
		}
	}
	slices.Sort(out)
	return out, err
}

// Crews lists crews by name.
func (s *Service) Crews(activeOnly bool) ([]Crew, error) {
	var out []Crew
	err := s.db.View(func(tx *store.Tx) error {
		out = s.crews.List(tx, func(c Crew) bool { return c.Active || !activeOnly })
		return nil
	})
	slices.SortStableFunc(out, func(a, b Crew) int { return cmp.Compare(a.Name, b.Name) })
	return out, err
}

// Reasons lists delay reasons by name.
func (s *Service) Reasons(activeOnly bool) ([]Reason, error) {
	var out []Reason
	err := s.db.View(func(tx *store.Tx) error {
		out = s.reasons.List(tx, func(r Reason) bool { return r.Active || !activeOnly })
		return nil
	})
	slices.SortStableFunc(out, func(a, b Reason) int { return cmp.Compare(a.Name, b.Name) })
	return out, err
}
