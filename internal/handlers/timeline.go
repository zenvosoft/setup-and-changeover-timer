package handlers

import (
	"fmt"
	"html/template"
	"math"
	"strings"
	"time"

	"zenvosoft.com/setup-and-changeover-timer/internal/domain"
)

var esc = template.HTMLEscapeString

// timeline draws the timed steps and delays of a finished changeover against
// the standstill, which has a grey background.
func timeline(v domain.ChangeoverView) template.HTML {
	const left, plot, row, top = 210, 640, 26, 26
	type bar struct {
		name, class string
		from, to    time.Time
	}
	var bars []bar
	for _, list := range [][]domain.RunRow{v.External, v.Internal} {
		for _, r := range list {
			if r.Timed() {
				class := "t-internal"
				if r.External {
					class = "t-external"
				}
				bars = append(bars, bar{r.Name, class, r.StartedAt, r.EndedAt})
			}
		}
	}
	for _, d := range v.Delays {
		if !d.EndedAt.IsZero() {
			bars = append(bars, bar{"Delay: " + d.Reason, "t-delay", d.StartedAt, d.EndedAt})
		}
	}
	if len(bars) == 0 {
		return ""
	}
	first, last := v.StoppedAt, v.GoodAt
	for _, b := range bars {
		if b.from.Before(first) {
			first = b.from
		}
		if b.to.After(last) {
			last = b.to
		}
	}
	span := math.Max(last.Sub(first).Seconds(), 1)
	x := func(t time.Time) float64 { return left + t.Sub(first).Seconds()/span*plot }
	height := top + len(bars)*row + 8
	var s strings.Builder
	fmt.Fprintf(&s, `<svg class="timeline" viewBox="0 0 %d %d" width="%d" height="%d" role="img" aria-label="Steps over time">`, left+plot+70, height, left+plot+70, height)
	fmt.Fprintf(&s, `<rect class="t-stop" x="%.1f" y="0" width="%.1f" height="%d"/><text x="%.1f" y="16">Machine stands %.1f min</text>`,
		x(v.StoppedAt), math.Max(x(v.GoodAt)-x(v.StoppedAt), 1), height, x(v.StoppedAt)+4, v.Minutes())
	for i, b := range bars {
		y := top + i*row
		name := []rune(b.name)
		if len(name) > 30 {
			name = append(name[:29], '…')
		}
		took := b.to.Sub(b.from)
		fmt.Fprintf(&s, `<g><title>%s, %s</title><text x="0" y="%d">%s</text><rect class="%s" x="%.1f" y="%d" width="%.1f" height="18" rx="3"/><text x="%.1f" y="%d">%s</text></g>`,
			esc(b.name), domain.Stopwatch(took), y+14, esc(string(name)), b.class, x(b.from), y, math.Max(x(b.to)-x(b.from), 2), x(b.to)+5, y+14, domain.Stopwatch(took))
	}
	s.WriteString(`</svg>`)
	return template.HTML(s.String())
}
