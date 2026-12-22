package domain

import (
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/setup-and-changeover-timer/internal/platform/audit"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/fault"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/store"
)

// MaxLength is the longest changeover that can be recorded. Anything longer is
// a machine out of use, not a changeover.
const MaxLength = 7 * 24 * time.Hour

// ChangeoverRow is a changeover with its names.
type ChangeoverRow struct {
	Changeover
	Machine  Machine
	From, To Product
	Crew     Crew
	Now      time.Time
}

// Spent is the standstill so far.
func (r ChangeoverRow) Spent() time.Duration { return r.Elapsed(r.Now) }

// Watch is the standstill so far as on a stopwatch.
func (r ChangeoverRow) Watch() string { return Stopwatch(r.Spent()) }

// Stopwatch formats a time as minutes and seconds, or with hours in front.
func Stopwatch(d time.Duration) string {
	n := int64(d / time.Second)
	if n >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", n/3600, n/60%60, n%60)
	}
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

// Slow reports whether a running changeover is past its target.
func (r ChangeoverRow) Slow() bool { return r.Target > 0 && r.Spent().Minutes() > r.Target }

func (s *Service) row(tx *store.Tx, c Changeover) ChangeoverRow {
	r := ChangeoverRow{Changeover: c, Now: s.now()}
	r.Machine, _ = s.machines.Get(tx, c.MachineID)
	r.From, _ = s.products.Get(tx, c.FromID)
	r.To, _ = s.products.Get(tx, c.ToID)
	r.Crew, _ = s.crews.Get(tx, c.CrewID)
	return r
}

func newest(list []ChangeoverRow) {
	slices.SortStableFunc(list, func(a, b ChangeoverRow) int { return cmp.Or(b.when().Compare(a.when()), cmp.Compare(b.ID, a.ID)) })
}

func byPlan(list []ChangeoverRow) {
	slices.SortStableFunc(list, func(a, b ChangeoverRow) int {
		return cmp.Or(a.PlannedFor.Compare(b.PlannedFor), cmp.Compare(a.ID, b.ID))
	})
}

// when is the time a changeover is listed under.
func (r ChangeoverRow) when() time.Time {
	switch {
	case !r.StoppedAt.IsZero():
		return r.StoppedAt
	case !r.PlannedFor.IsZero():
		return r.PlannedFor
	}
	return r.CreatedAt
}

// Filter selects changeovers. Zero values select everything.
type Filter struct {
	Q                       string
	Status                  string
	Machine, Crew, Old, New int64
	Family                  string
	From, To                time.Time // of the first good part; To is exclusive
	CountedOnly             bool
}

func (f Filter) match(r ChangeoverRow) bool {
	return (f.Status == "" || r.Status == f.Status) &&
		(f.Machine == 0 || r.MachineID == f.Machine) &&
		(f.Crew == 0 || r.CrewID == f.Crew) &&
		(f.Old == 0 || r.FromID == f.Old) &&
		(f.New == 0 || r.ToID == f.New) &&
		(f.Family == "" || strings.EqualFold(r.To.Family, f.Family)) &&
		(!f.CountedOnly || r.Counts()) &&
		(f.From.IsZero() || !r.when().Before(f.From)) &&
		(f.To.IsZero() || r.when().Before(f.To)) &&
		has(r.Machine.Label()+" "+r.From.Label()+" "+r.To.Label()+" "+r.Crew.Name+" "+r.Note, f.Q)
}

func (s *Service) find(tx *store.Tx, f Filter) []ChangeoverRow {
	var out []ChangeoverRow
	for _, c := range s.changeovers.List(tx, nil) {
		if r := s.row(tx, c); f.match(r) {
			out = append(out, r)
		}
	}
	newest(out)
	return out
}

// Changeovers lists changeovers, newest first.
func (s *Service) Changeovers(f Filter) ([]ChangeoverRow, error) {
	var out []ChangeoverRow
	err := s.db.View(func(tx *store.Tx) error { out = s.find(tx, f); return nil })
	return out, err
}

// RunRow is a step of a changeover on the timer page.
type RunRow struct {
	Run
	Now      time.Time
	CanStart bool
	Standing float64 // minutes of an external step done while the machine stood
}

// State is the state in words.
func (r RunRow) State() string {
	switch {
	case r.Skipped:
		return "Skipped"
	case r.Going():
		return "Running"
	case r.Timed():
		return "Done"
	}
	return "Open"
}

// Spent is the time of the step so far.
func (r RunRow) Spent() time.Duration { return r.Took(r.Now) }

// Slow reports whether the step took longer than its target.
func (r RunRow) Slow() bool { return r.Seconds > 0 && r.Spent().Seconds() > r.Seconds }

// Watch is the time of the step so far as on a stopwatch.
func (r RunRow) Watch() string { return Stopwatch(r.Spent()) }

// Target is the target of the step as on a stopwatch, or "".
func (r RunRow) Target() string {
	if r.Seconds <= 0 {
		return ""
	}
	return Stopwatch(time.Duration(r.Seconds * float64(time.Second)))
}

// DelayRow is a delay with its reason.
type DelayRow struct {
	Delay
	Reason string
	Now    time.Time
}

// Spent is the length of the delay so far.
func (r DelayRow) Spent() time.Duration { return r.Took(r.Now) }

// Watch is the length of the delay so far as on a stopwatch.
func (r DelayRow) Watch() string { return Stopwatch(r.Spent()) }

// Going reports whether the delay still lasts.
func (r DelayRow) Going() bool { return r.EndedAt.IsZero() }

// ChangeoverView is a changeover with everything about it.
type ChangeoverView struct {
	ChangeoverRow
	Sheet     Sheet
	External  []RunRow
	Internal  []RunRow
	Delays    []DelayRow
	Delayed   time.Duration
	Standing  float64 // minutes of external work done while the machine stood
	Before    float64 // median of the other changeovers from and to the same products
	NBefore   int
	OnMachine Product // what the last changeover left on the machine
	History   []audit.Entry
}

// OpenDelay is the delay that still lasts, if any.
func (v ChangeoverView) OpenDelay() DelayRow {
	for _, d := range v.Delays {
		if d.Going() {
			return d
		}
	}
	return DelayRow{}
}

// Mismatch reports whether the plan starts from another product than the last
// changeover left on the machine.
func (v ChangeoverView) Mismatch() bool {
	return v.Status == StatePlanned && v.OnMachine.ID != 0 && v.OnMachine.ID != v.FromID
}

func (s *Service) runsOf(tx *store.Tx, id int64) []Run {
	list := s.runs.List(tx, func(r Run) bool { return r.ChangeoverID == id })
	slices.SortStableFunc(list, func(a, b Run) int { return cmp.Compare(a.Pos, b.Pos) })
	return list
}

// ChangeoverByID returns one changeover.
func (s *Service) ChangeoverByID(id int64) (ChangeoverView, error) {
	var v ChangeoverView
	err := s.db.View(func(tx *store.Tx) error {
		c, err := s.changeovers.Get(tx, id)
		if err != nil {
			return err
		}
		v.ChangeoverRow = s.row(tx, c)
		v.Sheet, _ = s.sheets.Get(tx, c.SheetID)
		if last, ok := s.last(tx, c.MachineID); ok {
			v.OnMachine, _ = s.products.Get(tx, last.ToID)
		}
		for _, r := range s.runsOf(tx, id) {
			row := RunRow{Run: r, Now: v.Now, CanStart: s.startable(c, r) == nil, Standing: inStop(c, r)}
			v.Standing += row.Standing
			if r.External {
				v.External = append(v.External, row)
			} else {
				v.Internal = append(v.Internal, row)
			}
		}
		for _, d := range s.delays.List(tx, func(d Delay) bool { return d.ChangeoverID == id }) {
			reason, _ := s.reasons.Get(tx, d.ReasonID)
			row := DelayRow{Delay: d, Reason: reason.Name, Now: v.Now}
			v.Delayed += row.Spent()
			v.Delays = append(v.Delays, row)
		}
		var times []float64
		for _, o := range s.changeovers.List(tx, func(o Changeover) bool { return o.ID != id && o.Counts() && same(o, c) }) {
			times = append(times, o.Minutes())
		}
		v.Before, v.NBefore = median(times), len(times)
		v.History = s.audit.For(tx, "changeover", id)
		return nil
	})
	return v, err
}

// same reports whether two changeovers do the same change on the same machine.
func same(a, b Changeover) bool {
	return a.MachineID == b.MachineID && a.FromID == b.FromID && a.ToID == b.ToID
}

// prepare checks the machine, products and crew of a new changeover and fills
// in the sheet and the target.
func (s *Service) prepare(tx *store.Tx, c *Changeover, crewNeeded bool) error {
	m, err := s.machines.Get(tx, c.MachineID)
	if err != nil || !m.Active {
		return fault.Invalid("machine", "Choose a machine that is in use.")
	}
	from, err := s.products.Get(tx, c.FromID)
	if err != nil {
		return fault.Invalid("from", "Choose the old product.")
	}
	to, err := s.products.Get(tx, c.ToID)
	if err != nil || !to.Active {
		return fault.Invalid("to", "Choose a new product that is in use.")
	}
	if from.ID == to.ID {
		return fault.Invalid("to", "The old and the new product are the same.")
	}
	if err := s.crewOK(tx, c.CrewID, crewNeeded); err != nil {
		return err
	}
	if x, ok := s.sheetFor(tx, c.MachineID, from, to); ok {
		c.SheetID, c.Target = x.ID, x.Target
	}
	return nil
}

func (s *Service) crewOK(tx *store.Tx, id int64, needed bool) error {
	if id == 0 && !needed {
		return nil
	}
	if c, err := s.crews.Get(tx, id); err != nil || !c.Active {
		return fault.Invalid("crew", "Choose the crew.")
	}
	return nil
}

// Plan adds a changeover with the steps of its sheet.
func (s *Service) Plan(actor string, in Changeover) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error { return s.plan(tx, actor, &in) })
	return in.ID, err
}

func (s *Service) plan(tx *store.Tx, actor string, c *Changeover) error {
	if err := s.prepare(tx, c, false); err != nil {
		return err
	}
	c.Status, c.By = StatePlanned, actor
	if c.Source == "" {
		c.Source = "timer"
	}
	if err := s.changeovers.Insert(tx, c); err != nil {
		return err
	}
	if c.SheetID != 0 {
		for _, p := range s.stepsOf(tx, c.SheetID) {
			r := Run{ChangeoverID: c.ID, StepID: p.ID, Pos: p.Pos, Name: p.Name, External: p.External, Seconds: p.Seconds, Note: p.Note}
			if err := s.runs.Insert(tx, &r); err != nil {
				return err
			}
		}
	}
	return s.audit.Add(tx, actor, "planned", "changeover", c.ID, "")
}

// Start records the last good part: the machine stands from now on.
func (s *Service) Start(actor string, id, crewID, people int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.changeovers.Get(tx, id)
		if err != nil {
			return err
		}
		if crewID != 0 {
			c.CrewID = crewID
		}
		c.People = people
		return s.start(tx, actor, &c, s.now())
	})
}

func (s *Service) start(tx *store.Tx, actor string, c *Changeover, at time.Time) error {
	if c.Status != StatePlanned {
		return fault.Invalid("", "This changeover is not waiting to start.")
	}
	if err := s.crewOK(tx, c.CrewID, true); err != nil {
		return err
	}
	c.Status, c.StoppedAt = StateRunning, at
	if err := s.free(tx, *c, at); err != nil {
		return err
	}
	if err := s.changeovers.Update(tx, c); err != nil {
		return err
	}
	return s.audit.Add(tx, actor, "last good part", "changeover", c.ID, "machine stopped")
}

// free checks that the time of a changeover does not overlap another one on
// the same machine. end is its end, or now while it is running.
func (s *Service) free(tx *store.Tx, c Changeover, end time.Time) error {
	o, clash := s.changeovers.First(tx, func(o Changeover) bool {
		if o.ID == c.ID || o.MachineID != c.MachineID {
			return false
		}
		switch {
		case o.Status == StateRunning && c.Status == StateRunning:
			return true
		case o.Status == StateRunning:
			return end.After(o.StoppedAt)
		case o.Counts():
			return c.StoppedAt.Before(o.GoodAt) && (end.After(o.StoppedAt) || c.Status == StateRunning)
		}
		return false
	})
	if !clash {
		return nil
	}
	return fault.Invalid("stopped", "Changeover %d on this machine overlaps: it began at %s.", o.ID, o.StoppedAt.Local().Format("2006-01-02 15:04"))
}

// Finish records the first good part. Internal steps and a delay that are
// still being timed end with it.
func (s *Service) Finish(actor string, id int64, scrap float64, note string) error {
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.changeovers.Get(tx, id)
		if err != nil {
			return err
		}
		c.Scrap = scrap
		if note != "" {
			c.Note = note
		}
		return s.finish(tx, actor, &c, s.now())
	})
}

func (s *Service) finish(tx *store.Tx, actor string, c *Changeover, at time.Time) error {
	if c.Status != StateRunning {
		return fault.Invalid("", "The machine is not standing for this changeover.")
	}
	if !at.After(c.StoppedAt) {
		at = c.StoppedAt.Add(time.Second)
	}
	if at.Sub(c.StoppedAt) > MaxLength {
		return fault.Invalid("", "The machine has stood for more than 7 days. Cancel this changeover and record the real times by hand.")
	}
	c.Status, c.GoodAt = StateDone, at
	if err := s.changeovers.Update(tx, c); err != nil {
		return err
	}
	if err := s.closeOpen(tx, c.ID, at, false); err != nil {
		return err
	}
	return s.audit.Add(tx, actor, "first good part", "changeover", c.ID, fmt.Sprintf("%g min", round1(c.Minutes())))
}

// closeOpen ends the steps and the delay that are still being timed. External
// steps go on after the first good part, e.g. taking the old tool away.
func (s *Service) closeOpen(tx *store.Tx, id int64, at time.Time, external bool) error {
	for _, r := range s.runsOf(tx, id) {
		if r.Going() && (external || !r.External) {
			r.EndedAt = later(at, r.StartedAt)
			if err := s.runs.Update(tx, &r); err != nil {
				return err
			}
		}
	}
	for _, d := range s.delays.List(tx, func(d Delay) bool { return d.ChangeoverID == id && d.EndedAt.IsZero() }) {
		d.EndedAt = later(at, d.StartedAt)
		if err := s.delays.Update(tx, &d); err != nil {
			return err
		}
	}
	return nil
}

func later(a, b time.Time) time.Time {
	if a.Before(b) {
		return b
	}
	return a
}

// Cancel drops a planned or running changeover.
func (s *Service) Cancel(actor string, id int64, why string) error {
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.changeovers.Get(tx, id)
		if err != nil {
			return err
		}
		if c.Status != StatePlanned && c.Status != StateRunning {
			return fault.Invalid("", "Only a planned or running changeover can be cancelled.")
		}
		c.Status, c.CancelWhy = StateCancelled, why
		if err := s.changeovers.Update(tx, &c); err != nil {
			return err
		}
		if err := s.closeOpen(tx, id, s.now(), true); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "cancelled", "changeover", id, why)
	})
}

// startable says why a step cannot be started now, or nil.
func (s *Service) startable(c Changeover, r Run) error {
	switch {
	case !r.Open():
		return fault.Invalid("", "%s has already been started or skipped.", r.Name)
	case c.Status == StateCancelled:
		return fault.Invalid("", "The changeover is cancelled.")
	case !r.External && c.Status == StatePlanned:
		return fault.Invalid("", "%s is an internal step: the machine has to stand. Record the last good part first.", r.Name)
	case !r.External && c.Status == StateDone:
		return fault.Invalid("", "The machine is already running again.")
	case c.Status == StateDone && s.now().Sub(c.GoodAt) > 24*time.Hour:
		return fault.Invalid("", "The changeover ended more than a day ago.")
	}
	return nil
}

// Step does one thing with a step: start, end, skip or reset. It returns the
// changeover.
func (s *Service) Step(actor string, id int64, act string) (int64, error) {
	var changeoverID int64
	err := s.db.Update(func(tx *store.Tx) error {
		r, err := s.runs.Get(tx, id)
		if err != nil {
			return err
		}
		changeoverID = r.ChangeoverID
		c, err := s.changeovers.Get(tx, changeoverID)
		if err != nil {
			return err
		}
		switch act {
		case "start":
			if err := s.startable(c, r); err != nil {
				return err
			}
			r.StartedAt = s.now()
		case "end":
			if !r.Going() {
				return fault.Invalid("", "%s is not being timed.", r.Name)
			}
			r.EndedAt = s.now()
		case "skip":
			if !r.Open() {
				return fault.Invalid("", "%s has already been started or skipped.", r.Name)
			}
			r.Skipped = true
		case "reset":
			if r.Open() {
				return fault.Invalid("", "%s has not been started.", r.Name)
			}
			if c.Status != StatePlanned && c.Status != StateRunning {
				return fault.Invalid("", "The changeover is over. Its times stay as they are.")
			}
			r.StartedAt, r.EndedAt, r.Skipped = time.Time{}, time.Time{}, false
		default:
			return fault.Invalid("", "Unknown action.")
		}
		r.By = actor
		if err := s.runs.Update(tx, &r); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "step "+act, "changeover", changeoverID, r.Name)
	})
	return changeoverID, err
}

// StartDelay records that the work has come to a halt.
func (s *Service) StartDelay(actor string, id, reasonID int64, note string) error {
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.changeovers.Get(tx, id)
		if err != nil {
			return err
		}
		if c.Status != StateRunning {
			return fault.Invalid("", "Delays are recorded while the machine stands.")
		}
		reason, err := s.reasons.Get(tx, reasonID)
		if err != nil || !reason.Active {
			return fault.Invalid("reason", "Choose a reason.")
		}
		if _, open := s.delays.First(tx, func(d Delay) bool { return d.ChangeoverID == id && d.EndedAt.IsZero() }); open {
			return fault.Invalid("", "A delay is already being timed. End it first.")
		}
		d := Delay{ChangeoverID: id, ReasonID: reasonID, StartedAt: s.now(), Note: note, By: actor}
		if err := s.delays.Insert(tx, &d); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "delay started", "changeover", id, reason.Name)
	})
}

// EndDelay records that the work goes on. It returns the changeover.
func (s *Service) EndDelay(actor string, id int64) (int64, error) {
	var changeoverID int64
	err := s.db.Update(func(tx *store.Tx) error {
		d, err := s.delays.Get(tx, id)
		if err != nil {
			return err
		}
		changeoverID = d.ChangeoverID
		if !d.EndedAt.IsZero() {
			return fault.Invalid("", "This delay has already ended.")
		}
		d.EndedAt = s.now()
		if err := s.delays.Update(tx, &d); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "delay ended", "changeover", changeoverID, "")
	})
	return changeoverID, err
}

// times checks start and end typed by hand.
func (s *Service) times(c Changeover) error {
	switch {
	case c.StoppedAt.IsZero():
		return fault.Invalid("stopped", "Enter the time of the last good part.")
	case !c.GoodAt.After(c.StoppedAt):
		return fault.Invalid("good", "The first good part must come after the last good part of the old product.")
	case c.GoodAt.After(s.now().Add(time.Minute)):
		return fault.Invalid("good", "The first good part lies in the future.")
	case c.GoodAt.Sub(c.StoppedAt) > MaxLength:
		return fault.Invalid("good", "This is longer than 7 days, which is not a changeover.")
	}
	return nil
}

// Record adds a finished changeover from paper.
func (s *Service) Record(actor string, in Changeover) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		in.Source = "manual"
		return s.record(tx, actor, &in)
	})
	return in.ID, err
}

func (s *Service) record(tx *store.Tx, actor string, c *Changeover) error {
	if err := s.prepare(tx, c, true); err != nil {
		return err
	}
	if err := s.times(*c); err != nil {
		return err
	}
	c.Status, c.By = StateDone, actor
	if err := s.free(tx, *c, c.GoodAt); err != nil {
		return err
	}
	if err := s.changeovers.Insert(tx, c); err != nil {
		return err
	}
	return s.audit.Add(tx, actor, "recorded", "changeover", c.ID, fmt.Sprintf("%s, %g min", c.Source, round1(c.Minutes())))
}

// Correct changes the times and details of a finished changeover. The forms
// know minutes only, so an unchanged minute keeps its seconds.
func (s *Service) Correct(actor string, id int64, in Changeover) error {
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.changeovers.Get(tx, id)
		if err != nil {
			return err
		}
		if c.Status != StateDone {
			return fault.Invalid("", "Only a finished changeover can be corrected.")
		}
		before := c.Minutes()
		if !in.StoppedAt.Truncate(time.Minute).Equal(c.StoppedAt.Truncate(time.Minute)) {
			c.StoppedAt = in.StoppedAt
		}
		if !in.GoodAt.Truncate(time.Minute).Equal(c.GoodAt.Truncate(time.Minute)) {
			c.GoodAt = in.GoodAt
		}
		if in.CrewID != c.CrewID {
			if err := s.crewOK(tx, in.CrewID, true); err != nil {
				return err
			}
		}
		c.CrewID, c.People, c.Scrap, c.Note = in.CrewID, in.People, in.Scrap, in.Note
		if err := s.times(c); err != nil {
			return err
		}
		if !c.Excluded {
			if err := s.free(tx, c, c.GoodAt); err != nil {
				return err
			}
		}
		if err := s.changeovers.Update(tx, &c); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "corrected", "changeover", id, fmt.Sprintf("%g min, before %g min", round1(c.Minutes()), round1(before)))
	})
}

// Exclude takes a finished changeover out of the comparisons, or back in when
// why is empty.
func (s *Service) Exclude(actor string, id int64, why string) error {
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.changeovers.Get(tx, id)
		if err != nil {
			return err
		}
		if c.Status != StateDone || c.Excluded == (why != "") {
			return fault.Invalid("", "This changeover cannot be changed that way.")
		}
		c.Excluded, c.ExcludedWhy = why != "", why
		action := "not counted"
		if !c.Excluded {
			action = "counted again"
			if err := s.free(tx, c, c.GoodAt); err != nil {
				return err
			}
		}
		if err := s.changeovers.Update(tx, &c); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "changeover", id, why)
	})
}

// ImportColumns is the order of the columns of an import.
var ImportColumns = []string{"machine", "from", "to", "crew", "last_good", "first_good", "scrap", "note"}

// Import adds finished changeovers from CSV text. Machines, products and crews
// must exist. If one line has an error, nothing is added.
func (s *Service) Import(actor, text string) (int, error) {
	n := 0
	err := s.db.Update(func(tx *store.Tx) error {
		first, _, _ := strings.Cut(text, "\n")
		rd := csv.NewReader(strings.NewReader(text))
		for _, sep := range []rune{'\t', ';'} {
			if strings.ContainsRune(first, sep) {
				rd.Comma = sep
				break
			}
		}
		rd.FieldsPerRecord, rd.TrimLeadingSpace = -1, rd.Comma != '\t'
		for {
			rec, err := rd.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return fault.Invalid("csv", "The text is not valid CSV: %v.", err)
			}
			line, _ := rd.FieldPos(0)
			for i := range rec {
				rec[i] = strings.TrimSpace(rec[i])
			}
			if n == 0 && line == 1 && strings.EqualFold(rec[0], ImportColumns[0]) {
				continue
			}
			if len(rec) != len(ImportColumns) {
				return fault.Invalid("csv", "Line %d has %d columns, but %d are needed.", line, len(rec), len(ImportColumns))
			}
			c, err := s.readLine(tx, rec)
			if err == nil {
				err = s.record(tx, actor, &c)
			}
			if err != nil {
				if f, ok := fault.As(err); ok {
					return fault.Invalid("csv", "Line %d: %s", line, f.Message)
				}
				return err
			}
			n++
		}
		if n == 0 {
			return fault.Invalid("csv", "There are no lines to import.")
		}
		return nil
	})
	if err != nil {
		n = 0
	}
	return n, err
}

func (s *Service) readLine(tx *store.Tx, rec []string) (Changeover, error) {
	c := Changeover{Source: "import", Note: rec[7]}
	if len([]rune(c.Note)) > 300 {
		return c, fault.Invalid("", "the note can have 300 characters.")
	}
	m, ok := s.machines.First(tx, func(m Machine) bool { return m.Code == code(rec[0]) })
	if !ok {
		return c, fault.Invalid("", "there is no machine %s.", rec[0])
	}
	c.MachineID = m.ID
	for i, id := range []*int64{&c.FromID, &c.ToID} {
		p, ok := s.products.First(tx, func(p Product) bool { return p.Code == code(rec[1+i]) })
		if !ok {
			return c, fault.Invalid("", "there is no product %s.", rec[1+i])
		}
		*id = p.ID
	}
	crew, ok := s.crews.First(tx, func(x Crew) bool { return strings.EqualFold(x.Name, rec[3]) })
	if !ok {
		return c, fault.Invalid("", "there is no crew %s.", rec[3])
	}
	c.CrewID = crew.ID
	for i, t := range []*time.Time{&c.StoppedAt, &c.GoodAt} {
		v, err := time.ParseInLocation("2006-01-02 15:04", strings.Replace(rec[4+i], "T", " ", 1), time.Local)
		if err != nil {
			return c, fault.Invalid("", "%s must be a time like 2026-05-31 14:05.", ImportColumns[4+i])
		}
		*t = v.UTC()
	}
	if rec[6] != "" {
		v, err := strconv.ParseFloat(rec[6], 64)
		if err != nil || !(v >= 0 && v <= 1e9) {
			return c, fault.Invalid("", "scrap must be a number of 0 or more.")
		}
		c.Scrap = v
	}
	return c, nil
}

// Signal is a message from a machine control or another system.
type Signal struct {
	Machine string
	Event   string // last_good or first_good
	From    string // products and crew are needed only if nothing is planned
	To      string
	Crew    string
	Scrap   float64
}

// Signals understood by Receive.
const (
	SignalLast  = "last_good"
	SignalFirst = "first_good"
)

// Receive starts the next planned changeover of a machine, or a new one if the
// message names the products, or finishes the running one. A repeated message
// changes nothing.
func (s *Service) Receive(actor string, in Signal) (row ChangeoverRow, changed bool, err error) {
	err = s.db.Update(func(tx *store.Tx) error {
		m, ok := s.machines.First(tx, func(m Machine) bool { return m.Code == code(in.Machine) })
		if !ok {
			return fault.Invalid("machine", "There is no machine %s.", in.Machine)
		}
		c, standing := s.running(tx, m.ID)
		switch in.Event {
		case SignalFirst:
			if !standing {
				return fault.Invalid("event", "No changeover is running on %s.", m.Code)
			}
			c.Scrap += in.Scrap
			if err := s.finish(tx, actor, &c, s.now()); err != nil {
				return err
			}
		case SignalLast:
			if standing {
				row = s.row(tx, c)
				return nil
			}
			if c, err = s.next(tx, actor, m, in); err != nil {
				return err
			}
			if err := s.start(tx, actor, &c, s.now()); err != nil {
				return err
			}
		default:
			return fault.Invalid("event", "event must be %s or %s.", SignalLast, SignalFirst)
		}
		row, changed = s.row(tx, c), true
		return nil
	})
	return row, changed, err
}

// next is the changeover a last_good message starts.
func (s *Service) next(tx *store.Tx, actor string, m Machine, in Signal) (Changeover, error) {
	crewID := int64(0)
	if in.Crew != "" {
		crew, ok := s.crews.First(tx, func(x Crew) bool { return strings.EqualFold(x.Name, in.Crew) })
		if !ok {
			return Changeover{}, fault.Invalid("crew", "There is no crew %s.", in.Crew)
		}
		crewID = crew.ID
	}
	if in.To == "" {
		var plans []ChangeoverRow
		for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.MachineID == m.ID && c.Status == StatePlanned }) {
			plans = append(plans, s.row(tx, c))
		}
		if len(plans) == 0 {
			return Changeover{}, fault.Invalid("to", "Nothing is planned on %s. Send the new product as \"to\".", m.Code)
		}
		byPlan(plans)
		c := plans[0].Changeover
		if crewID != 0 {
			c.CrewID = crewID
		}
		return c, nil
	}
	c := Changeover{MachineID: m.ID, CrewID: crewID, Source: "api"}
	to, ok := s.products.First(tx, func(p Product) bool { return p.Code == code(in.To) })
	if !ok {
		return c, fault.Invalid("to", "There is no product %s.", in.To)
	}
	c.ToID = to.ID
	if in.From != "" {
		from, ok := s.products.First(tx, func(p Product) bool { return p.Code == code(in.From) })
		if !ok {
			return c, fault.Invalid("from", "There is no product %s.", in.From)
		}
		c.FromID = from.ID
	} else if last, ok := s.last(tx, m.ID); ok {
		c.FromID = last.ToID
	} else {
		return c, fault.Invalid("from", "The product on %s is not known. Send it as \"from\".", m.Code)
	}
	return c, s.plan(tx, actor, &c)
}
