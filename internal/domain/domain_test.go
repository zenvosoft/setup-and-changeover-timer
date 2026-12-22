package domain

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"zenvosoft.com/setup-and-changeover-timer/internal/platform/audit"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/store"
)

// plant is a service with a clock that the test moves.
type plant struct {
	*Service
	t     *testing.T
	clock time.Time
}

func newPlant(t *testing.T) *plant {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &plant{Service: New(db, audit.New(db)), t: t, clock: time.Now().UTC().Truncate(time.Second).Add(-48 * time.Hour)}
	if err := db.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	p.now = func() time.Time { return p.clock }
	_, err = p.SaveMachine("t", 0, Machine{Code: "M1"})
	p.ok(err)
	for _, x := range []Product{{Code: "A", Family: "Small"}, {Code: "B", Family: "small"}, {Code: "C", Family: "Large"}} {
		p.ok(p.SaveProduct("t", 0, x))
	}
	p.ok(p.SaveCrew("t", 0, "Early", true))
	p.ok(p.SaveCrew("t", 0, "Late", true))
	p.ok(p.SaveReason("t", 0, "Crane", true))
	return p
}

func (p *plant) ok(err error) {
	p.t.Helper()
	if err != nil {
		p.t.Fatal(err)
	}
}

func (p *plant) refused(err error, why string) {
	p.t.Helper()
	if err == nil {
		p.t.Fatalf("not refused: %s", why)
	}
}

func (p *plant) pass(minutes float64) {
	p.clock = p.clock.Add(time.Duration(minutes * float64(time.Minute)))
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestChangeover(t *testing.T) {
	p := newPlant(t)
	sheet, err := p.SaveSheet("t", 0, Sheet{MachineID: 1, Name: "Die", ToFamily: "SMALL", Target: 20})
	p.ok(err)
	for _, x := range []Step{{Name: "Fetch die", External: true, Seconds: 300}, {Name: "Swap die", Seconds: 600}, {Name: "Clean up", External: true}} {
		_, err = p.SaveStep("t", sheet, 0, x)
		p.ok(err)
	}
	id, err := p.Plan("t", Changeover{MachineID: 1, FromID: 3, ToID: 1})
	p.ok(err)
	do := func(run int64, act string) error { _, err := p.Step("t", run, act); return err }
	p.refused(do(2, "start"), "internal step before the stop")
	p.refused(p.Start("t", id, 0, 0), "no crew")
	p.ok(do(1, "start"))
	p.pass(5)
	p.ok(p.Start("t", id, 1, 2))
	other, err := p.Plan("t", Changeover{MachineID: 1, FromID: 1, ToID: 2})
	p.ok(err)
	p.refused(p.Start("t", other, 1, 0), "machine already stands")
	p.pass(3) // three minutes of fetching with the machine standing
	p.ok(do(1, "end"))
	p.ok(do(2, "start"))
	p.pass(4)
	p.ok(p.StartDelay("t", id, 1, ""))
	p.refused(p.StartDelay("t", id, 1, ""), "second delay")
	p.pass(6)
	p.ok(p.Finish("t", id, 7, "")) // ends the step and the delay
	p.ok(do(3, "start"))
	p.pass(2)
	p.ok(do(3, "end"))
	v, err := p.ChangeoverByID(id)
	p.ok(err)
	if !near(v.Minutes(), 13) || !v.OnTarget() || !near(v.Standing, 3) || v.Delayed != 6*time.Minute || v.Internal[0].Spent() != 10*time.Minute {
		t.Errorf("minutes %v, standing %v, delayed %v, swap %v", v.Minutes(), v.Standing, v.Delayed, v.Internal[0].Spent())
	}
	x, err := p.SheetByID(sheet)
	p.ok(err)
	if x.Count != 1 || !near(x.Potential, 3) || x.List[0].Median != 480 || x.List[2].InStop != 0 {
		t.Errorf("sheet %+v", x.List)
	}
	l, err := p.LossReport(Filter{})
	p.ok(err)
	if !near(l.Delayed, 6) || !near(l.Standing, 3) || len(l.Reasons) != 1 {
		t.Errorf("losses %+v", l)
	}
	// The recorded times may not overlap, touching is fine.
	stop := v.StoppedAt
	_, err = p.Record("t", Changeover{MachineID: 1, FromID: 1, ToID: 2, CrewID: 1, StoppedAt: stop.Add(-time.Hour), GoodAt: stop.Add(time.Minute)})
	p.refused(err, "overlap")
	_, err = p.Record("t", Changeover{MachineID: 1, FromID: 1, ToID: 3, CrewID: 1, StoppedAt: stop.Add(-time.Hour), GoodAt: stop})
	p.ok(err)
	p.refused(p.Correct("t", id, Changeover{CrewID: 1, StoppedAt: stop.Add(-2 * time.Minute), GoodAt: v.GoodAt}), "corrected into the one before")
	p.ok(p.Correct("t", id, Changeover{CrewID: 2, StoppedAt: stop, GoodAt: v.GoodAt.Add(-2 * time.Minute)}))
}

func TestSheetChoice(t *testing.T) {
	p := newPlant(t)
	add := func(name string, x Sheet) {
		x.MachineID, x.Name, x.Target = 1, name, 10
		_, err := p.SaveSheet("t", 0, x)
		p.ok(err)
	}
	pick := func(from, to int64) (name string) {
		p.ok(p.db.View(func(tx *store.Tx) error {
			a, _ := p.products.Get(tx, from)
			b, _ := p.products.Get(tx, to)
			x, _ := p.sheetFor(tx, 1, a, b)
			name = x.Name
			return nil
		}))
		return name
	}
	add("to large", Sheet{ToFamily: "Large"})
	if pick(1, 2) != "" {
		t.Error("a sheet for another family was used")
	}
	add("any", Sheet{})
	add("small to small", Sheet{FromFamily: "Small", ToFamily: "Small"})
	add("from A", Sheet{FromProduct: 1})
	add("A to C", Sheet{FromProduct: 1, ToProduct: 3})
	for _, x := range []struct {
		from, to int64
		want     string
	}{{1, 2, "small to small"}, {2, 1, "small to small"}, {3, 1, "any"}, {2, 3, "to large"}, {1, 3, "A to C"}} {
		if got := pick(x.from, x.to); got != x.want {
			t.Errorf("%d to %d: got %q, want %q", x.from, x.to, got, x.want)
		}
	}
	_, err := p.SaveSheet("t", 0, Sheet{MachineID: 1, Name: "again", FromProduct: 1, ToProduct: 3, Target: 5})
	p.refused(err, "two sheets for one change")
}

// Early does only the quick change and one slow one, Late the reverse. The
// medians say Early is far better; like for like both are equal.
func TestIndex(t *testing.T) {
	p := newPlant(t)
	at := p.clock.Add(-10 * 24 * time.Hour)
	add := func(crew, from, to int64, minutes int) {
		at = at.Add(4 * time.Hour)
		_, err := p.Record("t", Changeover{MachineID: 1, FromID: from, ToID: to, CrewID: crew, StoppedAt: at, GoodAt: at.Add(time.Duration(minutes) * time.Minute)})
		p.ok(err)
	}
	for range 3 {
		add(1, 1, 2, 10)
		add(2, 1, 3, 60)
	}
	add(2, 1, 2, 10)
	add(1, 1, 3, 60)
	add(1, 3, 2, 500) // done by one crew only: not in the index
	v, err := p.Compare(Filter{})
	p.ok(err)
	for _, g := range v.Crews {
		if !near(g.Index, 100) || g.IndexN != 4 {
			t.Errorf("%s: index %v from %d", g.Label, g.Index, g.IndexN)
		}
	}
	if len(v.Cross) != 2 || v.Cross[0].Cells[0].N != 4 || v.Total.N != 9 || !near(v.Total.Worst, 500) {
		t.Errorf("got %+v", v.Cross)
	}
}

func TestShortest(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for range 40 {
		n := 3 + rng.Intn(5)
		cost := make([][]Expected, n)
		for i := range cost {
			cost[i] = make([]Expected, n)
			for k := range cost[i] {
				cost[i][k].Minutes = float64(rng.Intn(90))
			}
		}
		// Every order by brute force.
		want := math.Inf(1)
		var try func(at, seen int, sum float64)
		try = func(at, seen int, sum float64) {
			if seen == 1<<n-1 {
				want = min(want, sum)
				return
			}
			for k := 1; k < n; k++ {
				if seen&(1<<k) == 0 {
					try(k, seen|1<<k, sum+cost[at][k].Minutes)
				}
			}
		}
		try(0, 1, 0)
		order, got := shortest(cost), 0.0
		for i := 1; i < len(order); i++ {
			got += cost[order[i-1]][order[i]].Minutes
		}
		if len(order) != n || order[0] != 0 || !near(got, want) {
			t.Fatalf("order %v costs %v, best is %v", order, got, want)
		}
	}
}

func TestMedian(t *testing.T) {
	for _, x := range []struct {
		in   []float64
		want float64
	}{{nil, 0}, {[]float64{5}, 5}, {[]float64{9, 1, 2}, 2}, {[]float64{4, 1, 100, 2}, 3}} {
		if got := median(x.in); got != x.want {
			t.Errorf("median(%v) = %v, want %v", x.in, got, x.want)
		}
	}
}
