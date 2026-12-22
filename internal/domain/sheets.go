package domain

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/setup-and-changeover-timer/internal/platform/audit"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/fault"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/store"
)

// fit scores how closely one side of a sheet names a product: 3 for the
// product itself, 2 for its family, 1 for any product, 0 for no fit.
func fit(productID int64, family string, p Product) int {
	switch {
	case productID != 0:
		if productID == p.ID {
			return 3
		}
		return 0
	case family != "":
		if strings.EqualFold(family, p.Family) {
			return 2
		}
		return 0
	}
	return 1
}

// sheetFor finds the sheet for a changeover. The closest fit wins; between
// equals the new product counts more than the old one, then the older sheet.
func (s *Service) sheetFor(tx *store.Tx, machineID int64, from, to Product) (Sheet, bool) {
	var best Sheet
	top := 0
	for _, x := range s.sheets.List(tx, func(x Sheet) bool { return x.MachineID == machineID && x.Active }) {
		a, b := fit(x.FromProduct, x.FromFamily, from), fit(x.ToProduct, x.ToFamily, to)
		if a == 0 || b == 0 {
			continue
		}
		if score := 10*(a+b) + b; score > top {
			best, top = x, score
		}
	}
	return best, top > 0
}

// SheetRow is a sheet with its names and results.
type SheetRow struct {
	Sheet
	Machine  Machine
	From, To string // what the sheet covers, in words
	Steps    int
	Count    int // changeovers that count
	Median   float64
	OnTarget float64 // percent
}

func (s *Service) side(tx *store.Tx, productID int64, family string) string {
	switch {
	case productID != 0:
		p, _ := s.products.Get(tx, productID)
		return p.Label()
	case family != "":
		return "family " + family
	}
	return "any product"
}

func (s *Service) sheetRow(tx *store.Tx, x Sheet) SheetRow {
	r := SheetRow{Sheet: x, From: s.side(tx, x.FromProduct, x.FromFamily), To: s.side(tx, x.ToProduct, x.ToFamily)}
	r.Machine, _ = s.machines.Get(tx, x.MachineID)
	r.Steps = s.steps.Count(tx, func(p Step) bool { return p.SheetID == x.ID })
	var times []float64
	kept := 0
	for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.SheetID == x.ID && c.Counts() }) {
		times = append(times, c.Minutes())
		if c.OnTarget() {
			kept++
		}
	}
	r.Count, r.Median, r.OnTarget = len(times), median(times), percent(float64(kept), float64(len(times)))
	return r
}

// Sheets lists setup sheets by machine and name.
func (s *Service) Sheets(q string, machineID int64, activeOnly bool) ([]SheetRow, error) {
	var out []SheetRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, x := range s.sheets.List(tx, func(x Sheet) bool {
			return (machineID == 0 || x.MachineID == machineID) && (x.Active || !activeOnly)
		}) {
			if r := s.sheetRow(tx, x); has(r.Name+" "+r.Machine.Label()+" "+r.From+" "+r.To, q) {
				out = append(out, r)
			}
		}
		return nil
	})
	slices.SortStableFunc(out, func(a, b SheetRow) int {
		return cmp.Or(cmp.Compare(a.Machine.Code, b.Machine.Code), cmp.Compare(a.Name, b.Name))
	})
	return out, err
}

// StepStat is a step of a sheet with the times measured so far.
type StepStat struct {
	Step
	N        int
	Median   float64 // seconds
	Worst    float64 // seconds
	Skipped  int
	InStop   int     // external step done while the machine stood
	StopMean float64 // minutes of standstill it covered, average of those cases
}

// TargetMin is the target in minutes.
func (s StepStat) TargetMin() float64 { return s.Seconds / 60 }

// MedianMin is the median in minutes.
func (s StepStat) MedianMin() float64 { return s.Median / 60 }

// WorstMin is the longest time in minutes.
func (s StepStat) WorstMin() float64 { return s.Worst / 60 }

// SheetView is a sheet with everything about it.
type SheetView struct {
	SheetRow
	List      []StepStat
	Internal  float64 // sum of the targets, minutes
	External  float64
	Potential float64 // minutes of external work per changeover done while standing
	Ideas     []IdeaRow
	Recent    []ChangeoverRow
	History   []audit.Entry
}

func (s *Service) stepsOf(tx *store.Tx, sheetID int64) []Step {
	list := s.steps.List(tx, func(p Step) bool { return p.SheetID == sheetID })
	slices.SortStableFunc(list, func(a, b Step) int { return cmp.Compare(a.Pos, b.Pos) })
	return list
}

// SheetByID returns one sheet.
func (s *Service) SheetByID(id int64) (SheetView, error) {
	var v SheetView
	err := s.db.View(func(tx *store.Tx) error {
		x, err := s.sheets.Get(tx, id)
		if err != nil {
			return err
		}
		v.SheetRow = s.sheetRow(tx, x)
		done := make(map[int64]Changeover)
		for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.SheetID == id && c.Counts() }) {
			done[c.ID] = c
			v.Recent = append(v.Recent, s.row(tx, c))
		}
		newest(v.Recent)
		v.Recent = v.Recent[:min(len(v.Recent), 15)]
		runs := make(map[int64][]Run)
		for _, r := range s.runs.List(tx, func(r Run) bool { _, ok := done[r.ChangeoverID]; return ok }) {
			runs[r.StepID] = append(runs[r.StepID], r)
		}
		stood := 0.0
		for _, p := range s.stepsOf(tx, id) {
			st := StepStat{Step: p}
			if p.External {
				v.External += p.Seconds / 60
			} else {
				v.Internal += p.Seconds / 60
			}
			var times []float64
			for _, r := range runs[p.ID] {
				if r.Skipped {
					st.Skipped++
				}
				if !r.Timed() {
					continue
				}
				times = append(times, r.EndedAt.Sub(r.StartedAt).Seconds())
				if m := inStop(done[r.ChangeoverID], r); m > 0 {
					st.InStop++
					st.StopMean += m
				}
			}
			stood += st.StopMean
			if st.InStop > 0 {
				st.StopMean /= float64(st.InStop)
			}
			st.N, st.Median = len(times), median(times)
			if st.N > 0 {
				st.Worst = slices.Max(times)
			}
			v.List = append(v.List, st)
		}
		if len(done) > 0 {
			v.Potential = stood / float64(len(done))
		}
		for _, i := range s.ideas.List(tx, func(i Idea) bool { return i.SheetID == id }) {
			v.Ideas = append(v.Ideas, s.ideaRow(tx, i))
		}
		v.History = s.audit.For(tx, "sheet", id)
		return nil
	})
	return v, err
}

// inStop is the part of an external step, in minutes, that was done while the
// machine stood. For internal steps it is 0.
func inStop(c Changeover, r Run) float64 {
	if !r.External || !r.Timed() || c.StoppedAt.IsZero() || c.GoodAt.IsZero() {
		return 0
	}
	from, to := r.StartedAt, r.EndedAt
	if from.Before(c.StoppedAt) {
		from = c.StoppedAt
	}
	if to.After(c.GoodAt) {
		to = c.GoodAt
	}
	return max(0, to.Sub(from).Minutes())
}

// SaveSheet adds (id 0) or changes a sheet.
func (s *Service) SaveSheet(actor string, id int64, in Sheet) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		m, err := s.machines.Get(tx, in.MachineID)
		if err != nil {
			return fault.Invalid("machine", "Choose a machine.")
		}
		for _, side := range []struct {
			field, family string
			product       int64
		}{{"from", in.FromFamily, in.FromProduct}, {"to", in.ToFamily, in.ToProduct}} {
			if side.product != 0 {
				if _, err := s.products.Get(tx, side.product); err != nil {
					return fault.Invalid(side.field, "Choose a product from the list.")
				}
			}
			if side.family != "" && s.family(tx, side.family) == "" {
				return fault.Invalid(side.field, "No product belongs to the family %s.", side.family)
			}
		}
		if in.FromProduct != 0 && in.FromProduct == in.ToProduct {
			return fault.Invalid("to", "The old and the new product are the same.")
		}
		if id == 0 {
			in.Active = true
		}
		if in.Active {
			if x, dup := s.sheets.First(tx, func(x Sheet) bool {
				return x.ID != id && x.Active && x.MachineID == in.MachineID && x.FromProduct == in.FromProduct && x.ToProduct == in.ToProduct &&
					strings.EqualFold(x.FromFamily, in.FromFamily) && strings.EqualFold(x.ToFamily, in.ToFamily)
			}); dup {
				return fault.Invalid("to", "The sheet %s already covers this changeover on %s.", x.Name, m.Code)
			}
		}
		action := "added"
		if id == 0 {
			if err = s.sheets.Insert(tx, &in); err == nil {
				id = in.ID
			}
		} else {
			old, e := s.sheets.Get(tx, id)
			if e != nil {
				return e
			}
			if old.MachineID != in.MachineID {
				return fault.Invalid("machine", "A sheet stays with its machine. Copy it to use it elsewhere.")
			}
			in.Meta, action = old.Meta, "changed"
			err = s.sheets.Update(tx, &in)
		}
		if err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "sheet", id, fmt.Sprintf("%s, target %g min", in.Name, in.Target))
	})
	return id, err
}

// CopySheet copies a sheet with its steps to another machine.
func (s *Service) CopySheet(actor string, id, machineID int64) (int64, error) {
	var fresh Sheet
	err := s.db.Update(func(tx *store.Tx) error {
		old, err := s.sheets.Get(tx, id)
		if err != nil {
			return err
		}
		m, err := s.machines.Get(tx, machineID)
		if err != nil {
			return fault.Invalid("machine", "Choose a machine.")
		}
		if _, dup := s.sheets.First(tx, func(x Sheet) bool {
			return x.Active && x.MachineID == machineID && x.FromProduct == old.FromProduct && x.ToProduct == old.ToProduct &&
				strings.EqualFold(x.FromFamily, old.FromFamily) && strings.EqualFold(x.ToFamily, old.ToFamily)
		}); dup {
			return fault.Invalid("machine", "%s already has a sheet for this changeover.", m.Code)
		}
		fresh = old
		fresh.MachineID, fresh.Active = machineID, true
		if err := s.sheets.Insert(tx, &fresh); err != nil {
			return err
		}
		for _, p := range s.stepsOf(tx, id) {
			p.SheetID = fresh.ID
			if err := s.steps.Insert(tx, &p); err != nil {
				return err
			}
		}
		return s.audit.Add(tx, actor, "added", "sheet", fresh.ID, "copy of sheet "+fmt.Sprint(id)+" for "+m.Code)
	})
	return fresh.ID, err
}

// SaveStep adds (id 0) or changes a step. Position 0 puts a new step at the
// end. The other steps move up or down to make room. It returns the sheet.
func (s *Service) SaveStep(actor string, sheetID, id int64, in Step) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if id != 0 {
			old, err := s.steps.Get(tx, id)
			if err != nil {
				return err
			}
			in.Meta, sheetID = old.Meta, old.SheetID
		}
		if _, err := s.sheets.Get(tx, sheetID); err != nil {
			return err
		}
		in.SheetID = sheetID
		list := s.stepsOf(tx, sheetID)
		if _, dup := findStep(list, func(p Step) bool { return strings.EqualFold(p.Name, in.Name) && p.ID != id }); dup {
			return fault.Invalid("name", "The sheet already has a step %s.", in.Name)
		}
		if id == 0 {
			if len(list) >= 100 {
				return fault.Invalid("name", "A sheet can have 100 steps.")
			}
			if err := s.steps.Insert(tx, &in); err != nil {
				return err
			}
		}
		list = slices.DeleteFunc(list, func(p Step) bool { return p.ID == in.ID })
		at := len(list)
		if in.Pos >= 1 {
			at = min(int(in.Pos)-1, len(list))
		}
		if err := s.number(tx, slices.Insert(list, at, in)); err != nil {
			return err
		}
		kind := "internal"
		if in.External {
			kind = "external"
		}
		return s.audit.Add(tx, actor, "step saved", "sheet", sheetID, fmt.Sprintf("%s, %s, %g s", in.Name, kind, in.Seconds))
	})
	return sheetID, err
}

func findStep(list []Step, is func(Step) bool) (Step, bool) {
	i := slices.IndexFunc(list, is)
	if i < 0 {
		return Step{}, false
	}
	return list[i], true
}

// number writes the positions 1, 2, 3... in the order of the list.
func (s *Service) number(tx *store.Tx, list []Step) error {
	for i, p := range list {
		p.Pos = int64(i + 1)
		if err := s.steps.Update(tx, &p); err != nil {
			return err
		}
	}
	return nil
}

// DeleteStep takes a step off its sheet. Recorded changeovers keep their copy.
func (s *Service) DeleteStep(actor string, id int64) (int64, error) {
	var sheetID int64
	err := s.db.Update(func(tx *store.Tx) error {
		p, err := s.steps.Get(tx, id)
		if err != nil {
			return err
		}
		sheetID = p.SheetID
		if err := s.steps.Delete(tx, id); err != nil {
			return err
		}
		if err := s.number(tx, s.stepsOf(tx, sheetID)); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "step removed", "sheet", sheetID, p.Name)
	})
	return sheetID, err
}

// StepByID returns one step.
func (s *Service) StepByID(id int64) (p Step, err error) {
	err = s.db.View(func(tx *store.Tx) error { p, err = s.steps.Get(tx, id); return err })
	return p, err
}

// IdeaRow is a measure with its sheet and the measured effect.
type IdeaRow struct {
	Idea
	Sheet           SheetRow
	Before, After   float64 // median minutes before and after it was closed
	NBefore, NAfter int
}

// Effect is the measured saving in minutes; it needs changeovers on both sides.
func (r IdeaRow) Effect() float64 { return r.Before - r.After }

// Measured reports whether there are changeovers before and after.
func (r IdeaRow) Measured() bool { return r.Status == IdeaDone && r.NBefore > 0 && r.NAfter > 0 }

func (s *Service) ideaRow(tx *store.Tx, i Idea) IdeaRow {
	r := IdeaRow{Idea: i}
	if x, err := s.sheets.Get(tx, i.SheetID); err == nil {
		r.Sheet = s.sheetRow(tx, x)
	}
	if i.Status != IdeaDone {
		return r
	}
	var before, after []float64
	for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.SheetID == i.SheetID && c.Counts() }) {
		if c.StoppedAt.Before(i.ClosedAt) {
			before = append(before, c.Minutes())
		} else {
			after = append(after, c.Minutes())
		}
	}
	r.Before, r.After, r.NBefore, r.NAfter = median(before), median(after), len(before), len(after)
	return r
}

// Ideas lists measures: open ones first, by due date.
func (s *Service) Ideas(q, status string) ([]IdeaRow, error) {
	var out []IdeaRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, i := range s.ideas.List(tx, func(i Idea) bool { return status == "" || i.Status == status }) {
			if r := s.ideaRow(tx, i); has(r.Title+" "+r.Owner+" "+r.Sheet.Name+" "+r.Sheet.Machine.Label(), q) {
				out = append(out, r)
			}
		}
		return nil
	})
	slices.SortStableFunc(out, func(a, b IdeaRow) int {
		return cmp.Or(cmp.Compare(rank(a.Idea), rank(b.Idea)), a.Due.Compare(b.Due), cmp.Compare(b.ID, a.ID))
	})
	return out, err
}

func rank(i Idea) int {
	switch {
	case i.Status != IdeaOpen:
		return 2
	case i.Due.IsZero():
		return 1
	}
	return 0
}

// IdeaByID returns one measure.
func (s *Service) IdeaByID(id int64) (r IdeaRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		i, err := s.ideas.Get(tx, id)
		if err == nil {
			r = s.ideaRow(tx, i)
		}
		return err
	})
	return r, err
}

// SaveIdea adds (id 0) or changes an open measure.
func (s *Service) SaveIdea(actor string, id int64, in Idea) error {
	return s.db.Update(func(tx *store.Tx) error {
		if _, err := s.sheets.Get(tx, in.SheetID); err != nil {
			return fault.Invalid("sheet", "Choose a setup sheet.")
		}
		if id == 0 {
			in.Status, in.By = IdeaOpen, actor
			if err := s.ideas.Insert(tx, &in); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "improvement added", "sheet", in.SheetID, in.Title)
		}
		old, err := s.ideas.Get(tx, id)
		if err != nil {
			return err
		}
		if old.Status != IdeaOpen {
			return fault.Invalid("", "The improvement is closed. Reopen it to change it.")
		}
		old.SheetID, old.Title, old.Owner, old.Due, old.Saves = in.SheetID, in.Title, in.Owner, in.Due, in.Saves
		if err := s.ideas.Update(tx, &old); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "improvement changed", "sheet", in.SheetID, in.Title)
	})
}

// CloseIdea marks a measure as done or dropped, or opens it again.
func (s *Service) CloseIdea(actor string, id int64, status, result string) error {
	return s.db.Update(func(tx *store.Tx) error {
		i, err := s.ideas.Get(tx, id)
		if err != nil {
			return err
		}
		if (i.Status == IdeaOpen) == (status == IdeaOpen) {
			return fault.Invalid("", "The improvement is already %s.", i.Status)
		}
		if status == IdeaDropped && result == "" {
			return fault.Invalid("result", "Say why the improvement is dropped.")
		}
		i.Status, i.Result, i.ClosedAt = status, result, s.now()
		if status == IdeaOpen {
			i.Result, i.ClosedAt = "", time.Time{}
		}
		if err := s.ideas.Update(tx, &i); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "improvement "+status, "sheet", i.SheetID, i.Title)
	})
}
