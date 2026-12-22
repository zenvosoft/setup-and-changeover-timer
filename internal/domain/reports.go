package domain

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/setup-and-changeover-timer/internal/platform/fault"
	"zenvosoft.com/setup-and-changeover-timer/internal/platform/store"
)

func percent(a, b float64) float64 {
	if b <= 0 {
		return 0
	}
	return a / b * 100
}

// median is the middle value, or the mean of the two middle ones. Changeover
// times have a long tail, so the median says more than the mean.
func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	v = slices.Sorted(slices.Values(v))
	n := len(v)
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}

// Group is one line of a comparison.
type Group struct {
	ID       int64
	Label    string
	N        int
	Median   float64 // minutes
	Mean     float64
	Best     float64
	Worst    float64
	OnTarget float64 // percent of those with a target
	Targets  int     // changeovers with a target
	Lost     float64 // minutes above target, summed over those that were slower
	Hours    float64 // total standstill
	Scrap    float64
	Index    float64 // like for like, 100 = as fast as everyone together
	IndexN   int     // changeovers behind the index
}

func group(id int64, label string, rows []ChangeoverRow, ref map[change]float64) Group {
	g := Group{ID: id, Label: label, N: len(rows)}
	var times []float64
	kept, sum, own, usual := 0, 0.0, 0.0, 0.0
	for _, r := range rows {
		m := r.Minutes()
		times = append(times, m)
		sum += m
		g.Scrap += r.Scrap
		if r.Target > 0 {
			g.Targets++
			g.Lost += max(0, r.Over())
			if r.OnTarget() {
				kept++
			}
		}
		if v := ref[changeOf(r.Changeover)]; v > 0 {
			own += m
			usual += v
			g.IndexN++
		}
	}
	if len(times) > 0 {
		g.Median, g.Mean, g.Best, g.Worst = median(times), sum/float64(len(times)), slices.Min(times), slices.Max(times)
	}
	g.Hours, g.OnTarget, g.Index = sum/60, percent(float64(kept), float64(g.Targets)), percent(own, usual)
	return g
}

// change names what was done: the machine and the two products.
type change struct{ machine, from, to int64 }

func changeOf(c Changeover) change { return change{c.MachineID, c.FromID, c.ToID} }

// references gives the median time of every change that at least two crews have
// done. Crews get different work: one may do all the easy changes. Comparing
// each changeover with the median of the same change takes that out.
func references(rows []ChangeoverRow) map[change]float64 {
	times := make(map[change][]float64)
	crews := make(map[change]map[int64]bool)
	for _, r := range rows {
		k := changeOf(r.Changeover)
		times[k] = append(times[k], r.Minutes())
		if crews[k] == nil {
			crews[k] = make(map[int64]bool)
		}
		crews[k][r.CrewID] = true
	}
	out := make(map[change]float64)
	for k, v := range times {
		if len(crews[k]) > 1 {
			out[k] = median(v)
		}
	}
	return out
}

// split groups rows by a key, sorted by the most standstill.
func split(rows []ChangeoverRow, ref map[change]float64, key func(ChangeoverRow) (int64, string)) []Group {
	type bucket struct {
		id    int64
		label string
		rows  []ChangeoverRow
	}
	var order []*bucket
	at := make(map[string]*bucket)
	for _, r := range rows {
		id, label := key(r)
		b := at[label]
		if b == nil {
			b = &bucket{id: id, label: label}
			at[label] = b
			order = append(order, b)
		}
		b.rows = append(b.rows, r)
	}
	out := make([]Group, 0, len(order))
	for _, b := range order {
		out = append(out, group(b.id, b.label, b.rows, ref))
	}
	slices.SortStableFunc(out, func(a, b Group) int { return cmp.Or(cmp.Compare(b.Hours, a.Hours), cmp.Compare(a.Label, b.Label)) })
	return out
}

// CrossCell is one product done by one crew.
type CrossCell struct {
	N      int
	Median float64
	Best   bool // fastest crew for the product, when several have done it
}

// CrossRow is one new product over all crews.
type CrossRow struct {
	Product Product
	Cells   []CrossCell
}

// Comparison is the report by product, crew, machine and change.
type Comparison struct {
	Total    Group
	Crews    []Group
	Products []Group
	Families []Group
	Machines []Group
	Changes  []Group
	Months   []Group // oldest first
	CrewList []Crew  // columns of Cross
	Cross    []CrossRow
}

// Compare builds the comparison over the changeovers of a filter. The index of
// a crew uses all crews in the period, even if the filter names one.
func (s *Service) Compare(f Filter) (Comparison, error) {
	var v Comparison
	f.CountedOnly = true
	err := s.db.View(func(tx *store.Tx) error {
		rows := s.find(tx, f)
		ref := references(s.find(tx, Filter{From: f.From, To: f.To, CountedOnly: true}))
		v.Total = group(0, "All", rows, ref)
		v.Crews = split(rows, ref, func(r ChangeoverRow) (int64, string) { return r.CrewID, r.Crew.Name })
		v.Products = split(rows, ref, func(r ChangeoverRow) (int64, string) { return r.ToID, r.To.Label() })
		v.Machines = split(rows, ref, func(r ChangeoverRow) (int64, string) { return r.MachineID, r.Machine.Label() })
		v.Changes = split(rows, ref, func(r ChangeoverRow) (int64, string) {
			return 0, r.Machine.Code + ": " + r.From.Code + " → " + r.To.Code
		})
		v.Families = split(rows, ref, func(r ChangeoverRow) (int64, string) {
			if r.From.Family != "" && strings.EqualFold(r.From.Family, r.To.Family) {
				return 1, "Within a family"
			}
			return 2, "To another family"
		})
		v.Months = split(rows, ref, func(r ChangeoverRow) (int64, string) { return 0, r.StoppedAt.Local().Format("2006-01") })
		slices.SortFunc(v.Months, func(a, b Group) int { return cmp.Compare(a.Label, b.Label) })
		v.cross(rows)
		return nil
	})
	return v, err
}

func (v *Comparison) cross(rows []ChangeoverRow) {
	times := make(map[[2]int64][]float64)
	products := make(map[int64]Product)
	crews := make(map[int64]Crew)
	for _, r := range rows {
		k := [2]int64{r.ToID, r.CrewID}
		times[k] = append(times[k], r.Minutes())
		products[r.ToID], crews[r.CrewID] = r.To, r.Crew
	}
	for _, c := range crews {
		v.CrewList = append(v.CrewList, c)
	}
	slices.SortFunc(v.CrewList, func(a, b Crew) int { return cmp.Compare(a.Name, b.Name) })
	for id, p := range products {
		row := CrossRow{Product: p}
		fastest, seen := -1, 0
		for i, c := range v.CrewList {
			t := times[[2]int64{id, c.ID}]
			row.Cells = append(row.Cells, CrossCell{N: len(t), Median: median(t)})
			if len(t) == 0 {
				continue
			}
			seen++
			if fastest < 0 || row.Cells[i].Median < row.Cells[fastest].Median {
				fastest = i
			}
		}
		if seen > 1 {
			row.Cells[fastest].Best = true
		}
		v.Cross = append(v.Cross, row)
	}
	slices.SortFunc(v.Cross, func(a, b CrossRow) int { return cmp.Compare(a.Product.Code, b.Product.Code) })
}

// Expected is the time to plan with for one change.
type Expected struct {
	Minutes float64
	N       int    // changeovers behind it
	Source  string // measured, target, assumed or ""
}

// Known reports whether there is any figure.
func (e Expected) Known() bool { return e.Source != "" }

// Sources of an expected time.
const (
	FromRuns    = "measured" // median of the last ten
	FromSheet   = "target"
	FromMachine = "assumed" // median of all changeovers on the machine
)

func (s *Service) expected(tx *store.Tx, machineID int64, from, to Product) Expected {
	list := s.changeovers.List(tx, func(c Changeover) bool {
		return c.MachineID == machineID && c.FromID == from.ID && c.ToID == to.ID && c.Counts()
	})
	if len(list) > 0 {
		slices.SortFunc(list, func(a, b Changeover) int { return b.GoodAt.Compare(a.GoodAt) })
		var times []float64
		for _, c := range list[:min(len(list), 10)] {
			times = append(times, c.Minutes())
		}
		return Expected{Minutes: median(times), N: len(times), Source: FromRuns}
	}
	if x, ok := s.sheetFor(tx, machineID, from, to); ok {
		return Expected{Minutes: x.Target, Source: FromSheet}
	}
	return Expected{}
}

// MatrixCell is one change in the matrix.
type MatrixCell struct {
	Expected
	Same  bool
	Shade int // 0 to 4, the slowest known change is 4
}

// MatrixRow is one old product.
type MatrixRow struct {
	From  Product
	Cells []MatrixCell
}

// Matrix is the from-to table of a machine.
type Matrix struct {
	Machine  Machine
	Products []Product
	Rows     []MatrixRow
}

// Matrix builds the from-to table over the products that have been on the
// machine or have a sheet of their own there.
func (s *Service) Matrix(machineID int64) (Matrix, error) {
	var v Matrix
	err := s.db.View(func(tx *store.Tx) error {
		m, err := s.machines.Get(tx, machineID)
		if err != nil {
			return err
		}
		v.Machine = m
		used := make(map[int64]bool)
		for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.MachineID == machineID && c.Status != StateCancelled }) {
			used[c.FromID], used[c.ToID] = true, true
		}
		for _, x := range s.sheets.List(tx, func(x Sheet) bool { return x.MachineID == machineID && x.Active }) {
			used[x.FromProduct], used[x.ToProduct] = true, true
		}
		v.Products = s.products.List(tx, func(p Product) bool { return used[p.ID] && p.Active })
		slices.SortFunc(v.Products, func(a, b Product) int { return cmp.Compare(a.Code, b.Code) })
		top := 0.0
		for _, from := range v.Products {
			row := MatrixRow{From: from}
			for _, to := range v.Products {
				cell := MatrixCell{Same: from.ID == to.ID}
				if !cell.Same {
					cell.Expected = s.expected(tx, machineID, from, to)
					top = max(top, cell.Minutes)
				}
				row.Cells = append(row.Cells, cell)
			}
			v.Rows = append(v.Rows, row)
		}
		for _, r := range v.Rows {
			for i := range r.Cells {
				if r.Cells[i].Known() && top > 0 {
					r.Cells[i].Shade = int(math.Ceil(r.Cells[i].Minutes / top * 4))
				}
			}
		}
		return nil
	})
	return v, err
}

// Leg is one changeover in an order of products.
type Leg struct {
	From, To Product
	Expected
}

// Order is a sequence with its total.
type Order struct {
	Legs    []Leg
	Minutes float64
	Assumed int // legs without a time of their own
}

// Advice compares the order as planned with the best one.
type Advice struct {
	Machine Machine
	Start   Product
	Given   Order
	Best    Order
}

// Saved is the difference between both orders in minutes.
func (a Advice) Saved() float64 { return a.Given.Minutes - a.Best.Minutes }

// MaxOrder is the largest number of products for BestOrder.
const MaxOrder = 12

// BestOrder finds the order of products with the least changeover time after
// the product that is on the machine. codes is the order planned now; start
// may be empty if the last changeover is known.
func (s *Service) BestOrder(machineID int64, start string, codes []string) (Advice, error) {
	var v Advice
	err := s.db.View(func(tx *store.Tx) error {
		m, err := s.machines.Get(tx, machineID)
		if err != nil {
			return fault.Invalid("machine", "Choose a machine.")
		}
		v.Machine = m
		find := func(field, text string) (Product, error) {
			p, ok := s.products.First(tx, func(p Product) bool { return p.Code == code(text) })
			if !ok {
				return p, fault.Invalid(field, "There is no product %s.", text)
			}
			return p, nil
		}
		if start != "" {
			if v.Start, err = find("start", start); err != nil {
				return err
			}
		} else if last, ok := s.last(tx, machineID); ok {
			v.Start, _ = s.products.Get(tx, last.ToID)
		} else {
			return fault.Invalid("start", "No changeover is known on %s. Enter the product that is on it now.", m.Code)
		}
		stops := []Product{v.Start}
		for _, c := range codes {
			p, err := find("products", c)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(stops, func(o Product) bool { return o.ID == p.ID }) {
				return fault.Invalid("products", "%s is in the list twice or already on the machine.", p.Code)
			}
			stops = append(stops, p)
		}
		if len(stops) < 3 || len(stops) > MaxOrder+1 {
			return fault.Invalid("products", "Enter 2 to %d products.", MaxOrder)
		}
		cost, err := s.costs(tx, m, stops)
		if err != nil {
			return err
		}
		given := make([]int, len(stops))
		for i := range given {
			given[i] = i
		}
		v.Given, v.Best = legs(stops, cost, given), legs(stops, cost, shortest(cost))
		return nil
	})
	return v, err
}

// costs is the expected time between all products. Where nothing is known, the
// median of the machine stands in.
func (s *Service) costs(tx *store.Tx, m Machine, stops []Product) ([][]Expected, error) {
	var all []float64
	for _, c := range s.changeovers.List(tx, func(c Changeover) bool { return c.MachineID == m.ID && c.Counts() }) {
		all = append(all, c.Minutes())
	}
	cost := make([][]Expected, len(stops))
	for i := range stops {
		cost[i] = make([]Expected, len(stops))
		for k := range stops {
			if i == k || k == 0 {
				continue
			}
			e := s.expected(tx, m.ID, stops[i], stops[k])
			if !e.Known() {
				if len(all) == 0 {
					return nil, fault.Invalid("products", "No time is known from %s to %s on %s. Add a setup sheet or record a changeover.", stops[i].Code, stops[k].Code, m.Code)
				}
				e = Expected{Minutes: median(all), Source: FromMachine}
			}
			cost[i][k] = e
		}
	}
	return cost, nil
}

func legs(stops []Product, cost [][]Expected, order []int) Order {
	var o Order
	for i := 1; i < len(order); i++ {
		l := Leg{From: stops[order[i-1]], To: stops[order[i]], Expected: cost[order[i-1]][order[i]]}
		o.Minutes += l.Minutes
		if l.Source == FromMachine {
			o.Assumed++
		}
		o.Legs = append(o.Legs, l)
	}
	return o
}

// shortest finds the order through all stops with the smallest sum, starting at
// stop 0 and ending anywhere. It tries every order by dynamic programming over
// sets of visited stops (Held and Karp), so the result is exact.
func shortest(cost [][]Expected) []int {
	n := len(cost)
	full := 1 << n
	best := make([][]float64, full)
	prev := make([][]int, full)
	for set := range best {
		best[set] = make([]float64, n)
		prev[set] = make([]int, n)
		for i := range best[set] {
			best[set][i] = math.Inf(1)
		}
	}
	best[1][0] = 0
	for set := 1; set < full; set++ {
		for i := range n {
			if math.IsInf(best[set][i], 1) {
				continue
			}
			for k := 1; k < n; k++ {
				if set&(1<<k) != 0 {
					continue
				}
				next := set | 1<<k
				if sum := best[set][i] + cost[i][k].Minutes; sum < best[next][k]-1e-9 {
					best[next][k], prev[next][k] = sum, i
				}
			}
		}
	}
	end := 0
	for i := 1; i < n; i++ {
		if end == 0 || best[full-1][i] < best[full-1][end]-1e-9 {
			end = i
		}
	}
	order := make([]int, 0, n)
	for set, at := full-1, end; ; {
		order = append(order, at)
		if at == 0 {
			break
		}
		set, at = set&^(1<<at), prev[set][at]
	}
	slices.Reverse(order)
	return order
}

// ReasonLoss is the time lost for one delay reason.
type ReasonLoss struct {
	Name    string
	N       int
	Minutes float64
	Share   float64 // percent of all delays
	Running float64 // cumulated percent
}

// StepLoss is external work done while the machine stood.
type StepLoss struct {
	SheetID int64
	Sheet   string
	Machine string
	Step    string
	N       int
	Minutes float64
}

// Losses says where the standstill went.
type Losses struct {
	N        int
	Minutes  float64 // total standstill
	Over     float64 // above target
	Delayed  float64
	Standing float64 // external work while standing
	Cost     float64
	Reasons  []ReasonLoss
	Steps    []StepLoss
}

// LossReport adds up delays and external work done while standing.
func (s *Service) LossReport(f Filter) (Losses, error) {
	var v Losses
	f.CountedOnly = true
	err := s.db.View(func(tx *store.Tx) error {
		rows := make(map[int64]ChangeoverRow)
		for _, r := range s.find(tx, f) {
			rows[r.ID] = r
			v.N++
			v.Minutes += r.Minutes()
			v.Over += max(0, r.Over())
			v.Cost += r.Minutes() / 60 * r.Machine.HourCost
		}
		reasons := make(map[int64]*ReasonLoss)
		for _, d := range s.delays.List(tx, func(d Delay) bool { _, ok := rows[d.ChangeoverID]; return ok && !d.EndedAt.IsZero() }) {
			x := reasons[d.ReasonID]
			if x == nil {
				reason, _ := s.reasons.Get(tx, d.ReasonID)
				x = &ReasonLoss{Name: reason.Name}
				reasons[d.ReasonID] = x
			}
			m := d.EndedAt.Sub(d.StartedAt).Minutes()
			x.N++
			x.Minutes += m
			v.Delayed += m
		}
		for _, x := range reasons {
			v.Reasons = append(v.Reasons, *x)
		}
		slices.SortFunc(v.Reasons, func(a, b ReasonLoss) int {
			return cmp.Or(cmp.Compare(b.Minutes, a.Minutes), cmp.Compare(a.Name, b.Name))
		})
		sum := 0.0
		for i := range v.Reasons {
			sum += v.Reasons[i].Minutes
			v.Reasons[i].Share, v.Reasons[i].Running = percent(v.Reasons[i].Minutes, v.Delayed), percent(sum, v.Delayed)
		}
		type key struct {
			sheet int64
			step  string
		}
		steps := make(map[key]*StepLoss)
		for _, r := range s.runs.List(tx, func(r Run) bool { _, ok := rows[r.ChangeoverID]; return ok && r.External }) {
			c := rows[r.ChangeoverID]
			m := inStop(c.Changeover, r)
			if m <= 0 {
				continue
			}
			k := key{c.SheetID, r.Name}
			if steps[k] == nil {
				x, _ := s.sheets.Get(tx, c.SheetID)
				steps[k] = &StepLoss{SheetID: c.SheetID, Sheet: x.Name, Machine: c.Machine.Code, Step: r.Name}
			}
			steps[k].N++
			steps[k].Minutes += m
			v.Standing += m
		}
		for _, x := range steps {
			v.Steps = append(v.Steps, *x)
		}
		slices.SortFunc(v.Steps, func(a, b StepLoss) int { return cmp.Or(cmp.Compare(b.Minutes, a.Minutes), cmp.Compare(a.Step, b.Step)) })
		return nil
	})
	return v, err
}

// Dashboard is the start page.
type Dashboard struct {
	Running  []ChangeoverRow
	Next     []ChangeoverRow
	Machines int
	Last30   Group
	Prior30  Group // the 30 days before
	Months   []Group
	Reasons  []ReasonLoss
	Ideas    int
	LateIdea int
}

// Overview fills the start page.
func (s *Service) Overview() (Dashboard, error) {
	var v Dashboard
	from := Today().AddDate(0, 0, -29)
	losses, err := s.LossReport(Filter{From: from})
	if err != nil {
		return v, err
	}
	v.Reasons = losses.Reasons[:min(len(losses.Reasons), 5)]
	y, m, _ := time.Now().Date()
	half, err := s.Compare(Filter{From: time.Date(y, m-5, 1, 0, 0, 0, 0, time.Local)})
	if err != nil {
		return v, err
	}
	v.Months = half.Months
	err = s.db.View(func(tx *store.Tx) error {
		v.Running = s.find(tx, Filter{Status: StateRunning})
		v.Next = s.find(tx, Filter{Status: StatePlanned})
		byPlan(v.Next)
		v.Next = v.Next[:min(len(v.Next), 10)]
		v.Machines = s.machines.Count(tx, func(m Machine) bool { return m.Active })
		v.Last30 = group(0, "", s.find(tx, Filter{From: from, CountedOnly: true}), nil)
		v.Prior30 = group(0, "", s.find(tx, Filter{From: from.AddDate(0, 0, -30), To: from, CountedOnly: true}), nil)
		v.Ideas = s.ideas.Count(tx, func(i Idea) bool { return i.Status == IdeaOpen })
		v.LateIdea = s.ideas.Count(tx, func(i Idea) bool { return i.Late() })
		return nil
	})
	return v, err
}
