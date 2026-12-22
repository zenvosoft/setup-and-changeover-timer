// Package domain holds the rules of changeovers: setup sheets with internal
// and external steps, timed runs, and the comparisons made from them. It knows
// nothing about HTTP.
package domain

import (
	"math"
	"strings"
	"time"

	"zenvosoft.com/setup-and-changeover-timer/internal/platform/audit"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/store"
)

// Machine is a machine or line that is changed from one product to another.
type Machine struct {
	store.Meta
	Code     string  `json:"code"`
	Name     string  `json:"name"`
	Area     string  `json:"area"`
	HourCost float64 `json:"hour_cost"` // cost of one hour of standstill; 0 = not used
	Active   bool    `json:"active"`
}

// Label is the code and name.
func (m Machine) Label() string { return strings.TrimSpace(m.Code + " " + m.Name) }

// Product is what a machine is set up for.
type Product struct {
	store.Meta
	Code   string `json:"code"`
	Name   string `json:"name"`
	Family string `json:"family"` // products that are set up alike, e.g. the same die set
	Active bool   `json:"active"`
}

// Label is the code and name.
func (p Product) Label() string { return strings.TrimSpace(p.Code + " " + p.Name) }

// Crew is the group of people that does changeovers together.
type Crew struct {
	store.Meta
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// Reason says why a changeover came to a halt, e.g. waiting for the crane.
type Reason struct {
	store.Meta
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// Sheet is a setup sheet: target time and steps for certain changeovers on one
// machine. Each side names a product, a family, or neither (any product).
type Sheet struct {
	store.Meta
	MachineID   int64   `json:"machine_id"`
	Name        string  `json:"name"`
	FromProduct int64   `json:"from_product"`
	FromFamily  string  `json:"from_family"`
	ToProduct   int64   `json:"to_product"`
	ToFamily    string  `json:"to_family"`
	Target      float64 `json:"target"` // minutes from last to first good part
	Active      bool    `json:"active"`
}

// Step is one step of a sheet.
type Step struct {
	store.Meta
	SheetID  int64   `json:"sheet_id"`
	Pos      int64   `json:"pos"`
	Name     string  `json:"name"`
	External bool    `json:"external"` // can be done while the machine still runs
	Seconds  float64 `json:"seconds"`  // target; 0 = none
	Note     string  `json:"note"`     // settings, tools, warnings
}

// Changeover states.
const (
	StatePlanned   = "planned"
	StateRunning   = "running" // the machine stands
	StateDone      = "done"
	StateCancelled = "cancelled"
)

// Changeover is one change of a machine from one product to another.
type Changeover struct {
	store.Meta
	MachineID   int64     `json:"machine_id"`
	FromID      int64     `json:"from_id"`
	ToID        int64     `json:"to_id"`
	CrewID      int64     `json:"crew_id"`
	SheetID     int64     `json:"sheet_id"`
	Target      float64   `json:"target"` // minutes, copied from the sheet; 0 = none
	Status      string    `json:"status"`
	PlannedFor  time.Time `json:"planned_for"`
	StoppedAt   time.Time `json:"stopped_at"` // last good part of the old product
	GoodAt      time.Time `json:"good_at"`    // first good part of the new product
	People      int64     `json:"people"`
	Scrap       float64   `json:"scrap"` // pieces lost while adjusting
	Note        string    `json:"note"`
	Source      string    `json:"source"` // timer, manual, import or api
	By          string    `json:"by"`
	Excluded    bool      `json:"excluded"` // left out of every comparison
	ExcludedWhy string    `json:"excluded_why"`
	CancelWhy   string    `json:"cancel_why"`
}

// Elapsed is the standstill so far, or of the finished changeover.
func (c Changeover) Elapsed(now time.Time) time.Duration {
	switch {
	case c.StoppedAt.IsZero():
		return 0
	case !c.GoodAt.IsZero():
		return c.GoodAt.Sub(c.StoppedAt)
	}
	return max(0, now.Sub(c.StoppedAt))
}

// Minutes is the changeover time: first good part - last good part.
func (c Changeover) Minutes() float64 {
	if c.StoppedAt.IsZero() || c.GoodAt.IsZero() {
		return 0
	}
	return c.GoodAt.Sub(c.StoppedAt).Minutes()
}

// Over is the time above the target in minutes; negative means faster.
func (c Changeover) Over() float64 {
	if c.Target <= 0 {
		return 0
	}
	return c.Minutes() - c.Target
}

// OnTarget reports whether a finished changeover kept its target.
func (c Changeover) OnTarget() bool { return c.Target > 0 && c.Over() <= 0 }

// Counts reports whether the changeover is used in comparisons.
func (c Changeover) Counts() bool { return c.Status == StateDone && !c.Excluded }

// StateText is the state in words.
func (c Changeover) StateText() string {
	switch c.Status {
	case StatePlanned:
		return "Planned"
	case StateRunning:
		return "Machine stands"
	case StateCancelled:
		return "Cancelled"
	}
	if c.Excluded {
		return "Not counted"
	}
	switch {
	case c.Target <= 0:
		return "Done"
	case c.Over() > 0:
		return "Over target"
	}
	return "On target"
}

// StateKind is the badge colour.
func (c Changeover) StateKind() string {
	switch c.StateText() {
	case "Planned", "Done":
		return "info"
	case "Machine stands":
		return "warn"
	case "Over target":
		return "bad"
	case "On target":
		return "good"
	}
	return "muted"
}

// Run is one step of one changeover, copied from the sheet when the changeover
// was planned, so that later changes to the sheet leave the record alone.
type Run struct {
	store.Meta
	ChangeoverID int64     `json:"changeover_id"`
	StepID       int64     `json:"step_id"`
	Pos          int64     `json:"pos"`
	Name         string    `json:"name"`
	External     bool      `json:"external"`
	Seconds      float64   `json:"seconds"`
	Note         string    `json:"note"`
	StartedAt    time.Time `json:"started_at"`
	EndedAt      time.Time `json:"ended_at"`
	Skipped      bool      `json:"skipped"`
	By           string    `json:"by"`
}

// Open reports whether the step has not been started or skipped.
func (r Run) Open() bool { return r.StartedAt.IsZero() && !r.Skipped }

// Going reports whether the step is being timed.
func (r Run) Going() bool { return !r.StartedAt.IsZero() && r.EndedAt.IsZero() }

// Timed reports whether the step has a finished time.
func (r Run) Timed() bool { return !r.EndedAt.IsZero() }

// Took is the time of the step, up to now while it is going.
func (r Run) Took(now time.Time) time.Duration {
	switch {
	case r.StartedAt.IsZero():
		return 0
	case r.EndedAt.IsZero():
		return max(0, now.Sub(r.StartedAt))
	}
	return r.EndedAt.Sub(r.StartedAt)
}

// Delay is a halt during a changeover.
type Delay struct {
	store.Meta
	ChangeoverID int64     `json:"changeover_id"`
	ReasonID     int64     `json:"reason_id"`
	StartedAt    time.Time `json:"started_at"`
	EndedAt      time.Time `json:"ended_at"`
	Note         string    `json:"note"`
	By           string    `json:"by"`
}

// Took is the length of the delay, up to now while it lasts.
func (d Delay) Took(now time.Time) time.Duration {
	if d.EndedAt.IsZero() {
		return max(0, now.Sub(d.StartedAt))
	}
	return d.EndedAt.Sub(d.StartedAt)
}

// Improvement states.
const (
	IdeaOpen    = "open"
	IdeaDone    = "done"
	IdeaDropped = "dropped"
)

// Idea is a measure to make a changeover shorter.
type Idea struct {
	store.Meta
	SheetID  int64     `json:"sheet_id"`
	Title    string    `json:"title"`
	Owner    string    `json:"owner"`
	Due      time.Time `json:"due"`
	Saves    float64   `json:"saves"` // expected minutes per changeover
	Status   string    `json:"status"`
	Result   string    `json:"result"`
	ClosedAt time.Time `json:"closed_at"`
	By       string    `json:"by"`
}

// Late reports whether an open measure is past its date.
func (i Idea) Late() bool { return i.Status == IdeaOpen && !i.Due.IsZero() && i.Due.Before(Today()) }

// Service holds the tables and applies the rules.
type Service struct {
	db    *store.DB
	audit *audit.Log
	now   func() time.Time

	machines    *store.Table[Machine, *Machine]
	products    *store.Table[Product, *Product]
	crews       *store.Table[Crew, *Crew]
	reasons     *store.Table[Reason, *Reason]
	sheets      *store.Table[Sheet, *Sheet]
	steps       *store.Table[Step, *Step]
	changeovers *store.Table[Changeover, *Changeover]
	runs        *store.Table[Run, *Run]
	delays      *store.Table[Delay, *Delay]
	ideas       *store.Table[Idea, *Idea]
}

// New registers the tables. Call it before the application runs.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db:          db,
		audit:       log,
		now:         func() time.Time { return time.Now().UTC().Truncate(time.Second) },
		machines:    store.NewTable[Machine](db, "machines"),
		products:    store.NewTable[Product](db, "products"),
		crews:       store.NewTable[Crew](db, "crews"),
		reasons:     store.NewTable[Reason](db, "reasons"),
		sheets:      store.NewTable[Sheet](db, "sheets"),
		steps:       store.NewTable[Step](db, "steps"),
		changeovers: store.NewTable[Changeover](db, "changeovers"),
		runs:        store.NewTable[Run](db, "runs"),
		delays:      store.NewTable[Delay](db, "delays"),
		ideas:       store.NewTable[Idea](db, "ideas"),
	}
}

// Today is the start of the current local day.
func Today() time.Time {
	y, m, d := time.Now().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// has is a case-insensitive "contains" for searches.
func has(text, q string) bool {
	return q == "" || strings.Contains(strings.ToLower(text), strings.ToLower(q))
}

func code(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

func round1(v float64) float64 { return math.Round(v*10) / 10 }
