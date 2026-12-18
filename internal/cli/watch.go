package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/michaelklapper/hcloud-metrics/internal/selector"
	"github.com/michaelklapper/hcloud-metrics/internal/watch"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func init() { extraCommands = append(extraCommands, newWatchCmd) }

const (
	watchWindow     = 5 * time.Minute
	watchMinPeriod  = 5 * time.Second
	watchMaxPeriod  = 2 * time.Minute
	watchLowRate    = 300 // below this many requests left, slow down
	watchEventsKept = 20
)

func newWatchCmd(env *Env) *cobra.Command {
	var interval time.Duration
	var ticks int
	var selFlag string
	cmd := &cobra.Command{
		Use:   "watch [project]",
		Short: "Live view for deploys and server rotations (refreshes until Ctrl-C)",
		Long: `Redraws the project's state every --interval until you press Ctrl-C (the
project can be left out when only one is registered):

  - every server with its labels and status, CPU/disk/network averaged over
    the last 5 minutes, traffic
  - which server each floating IP points at and each volume is attached to
  - an event log of what changed between refreshes: servers appearing
    (e.g. app=myapp-pending during a rotation), labels or status changing,
    servers being deleted, the floating IP and volume moving

Servers are followed by what the project contains, not by ID, so the new
server of a rotation shows up on its own. -l limits the table to matching
servers (e.g. app=myapp: whichever server holds the role right now); the
event log still covers every server, so the whole rotation stays visible.

Each refresh costs about 4 + (number of servers) API requests. Hetzner
allows a fixed number per hour (typically 3600) and refills them evenly
(then one per second) until the reset time it reports. When fewer than 300
are left, the interval doubles (up to 2 minutes); when too few are left for
a refresh, watch waits until Hetzner has refilled enough and shows until
when. The footer says which.

Watch reads live from Hetzner; it does not write to the history database.
Run "sync" afterwards to keep the rotation in the history.

-o json prints one JSON object per refresh, one per line (no screen
clearing): the project state, the events new in that refresh, and the rate
limit (rate_wait_until while it waits for the budget). Handy for scripts and for Claude Code.`,
		Example: `  hcloud-metrics watch myapp-staging
  hcloud-metrics watch myapp-production --interval 30s
  hcloud-metrics watch myapp-staging -l app=myapp
  hcloud-metrics watch myapp-staging --ticks 6 -o json`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeProjects(env),
		RunE: func(cmd *cobra.Command, args []string) error {
			if f := strings.ToLower(env.Format); f != "table" && f != "json" {
				return fmt.Errorf("watch prints table or json, not %q", env.Format)
			}
			if interval < watchMinPeriod {
				return fmt.Errorf("--interval must be at least %s", watchMinPeriod)
			}
			sel, err := parseSelector(selFlag)
			if err != nil {
				return err
			}
			project, err := oneProject("watch", args, env.registry())
			if err != nil {
				return err
			}
			c, err := clientFor(env, project)
			if err != nil {
				return err
			}
			return runWatch(cmd.Context(), env, c, project, interval, ticks, sel)
		},
	}
	addSelectorFlag(cmd, &selFlag)
	cmd.Flags().DurationVar(&interval, "interval", 15*time.Second, "time between refreshes (at least 5s)")
	cmd.Flags().IntVar(&ticks, "ticks", 0, "stop after this many refreshes (0 = until Ctrl-C)")
	return cmd
}

func runWatch(ctx context.Context, env *Env, c *hetzner.Client, project string, interval time.Duration, ticks int, sel selector.Selector) error {
	jsonOut := strings.ToLower(env.Format) == "json"
	clear := !jsonOut && isTerminal(env.Out)
	var prev *watch.State
	var events []watch.Event
	period := interval
	if clear {
		fmt.Fprint(env.Out, "\033[2J") // start on an empty screen; frames then redraw in place
	}
	for i := 0; ticks == 0 || i < ticks; i++ {
		if stopped(ctx) {
			return nil
		}
		now := env.Now().UTC()
		before := c.Requests
		tctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		ps, err := collectLive(tctx, c, project, now, watchWindow, sel)
		cancel()
		if stopped(ctx) {
			return nil // Ctrl-C during a refresh
		}
		var problem string
		var fresh []watch.Event
		if err != nil {
			problem = describeErr(project, err).Error()
		} else {
			cur := stateOf(ps)
			if prev != nil {
				fresh = watch.Diff(*prev, cur, now)
				events = append(events, fresh...)
				if len(events) > watchEventsKept {
					events = events[len(events)-watchEventsKept:]
				}
			}
			prev = &cur
		}

		// Hetzner refills the budget evenly until Rate.Reset: wait until it
		// holds another refresh rather than fail again; below watchLowRate,
		// slow down so a long watch does not use it all up.
		wait := rateWait(c.Rate, c.Requests-before, now)
		if wait == 0 && hetzner.IsRateLimited(err) {
			wait = watchMaxPeriod // a 429 without headers
		}
		slow := c.Rate.Limit > 0 && c.Rate.Remaining < watchLowRate
		switch {
		case wait > 0:
			period = max(interval, wait)
		case slow:
			period = min(period*2, watchMaxPeriod)
		default:
			period = interval
		}
		var waitUntil time.Time
		if wait > 0 {
			waitUntil = now.Add(period)
		}

		if jsonOut {
			if fresh == nil {
				fresh = []watch.Event{}
			}
			tick := watchTick{CollectedAt: now.Format(time.RFC3339), Events: fresh, Error: problem,
				RateRemaining: c.Rate.Remaining, RateLimit: c.Rate.Limit, NextRefresh: period.String()}
			if !waitUntil.IsZero() {
				tick.RateWaitUntil = waitUntil.Format(time.RFC3339)
			}
			if err == nil {
				tick.Project = &ps
			}
			if err := json.NewEncoder(env.Out).Encode(tick); err != nil {
				return err
			}
		}
		draw := func(left time.Duration) {
			var b strings.Builder
			drawWatch(&b, project, now, ps, err == nil, events, problem, c.Rate, left, slow, waitUntil)
			out := b.String()
			if clear {
				out = terminalFrame(out)
			}
			fmt.Fprint(env.Out, out)
		}
		if !jsonOut {
			draw(period)
		}

		if ticks != 0 && i == ticks-1 {
			break
		}
		if clear {
			countdown(ctx, env.Sleep, period, draw)
		} else {
			env.Sleep(ctx, period)
		}
	}
	return nil
}

// countdown sleeps for d in steps of up to a second and calls show with the
// time left after each step but the last, so the footer can count down.
// The first step takes any fraction of a second, so every later number on
// screen is a whole second.
func countdown(ctx context.Context, sleep func(context.Context, time.Duration), d time.Duration, show func(left time.Duration)) {
	for left := d; left > 0; {
		step := left % time.Second
		if step == 0 {
			step = time.Second
		}
		sleep(ctx, step)
		left -= step
		if left <= 0 || stopped(ctx) {
			return
		}
		show(left)
	}
}

// secondsLeft rounds d up to whole seconds: a countdown shows 1s, not 0s,
// until the refresh starts.
func secondsLeft(d time.Duration) time.Duration {
	return (d + time.Second - 1).Truncate(time.Second)
}

// terminalFrame turns a drawn screen into one that overwrites the previous
// one in place: cursor home, each line cleared to its end (the countdown
// shortens the footer), and the rest of the screen cleared. Unlike clearing
// the whole screen each second, this does not flicker.
func terminalFrame(s string) string {
	return "\033[H" + strings.ReplaceAll(s, "\n", "\033[K\n") + "\033[J"
}

// stopped reports whether the user ended the watch (Ctrl-C): a normal end,
// not an error.
func stopped(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

// watchTick is one refresh in -o json.
type watchTick struct {
	CollectedAt   string         `json:"collected_at"`
	Project       *projectStatus `json:"project,omitempty"`
	Events        []watch.Event  `json:"events"`
	Error         string         `json:"error,omitempty"`
	RateRemaining int            `json:"rate_remaining"`
	RateLimit     int            `json:"rate_limit"`
	NextRefresh   string         `json:"next_refresh"`
	RateWaitUntil string         `json:"rate_wait_until,omitempty"` // set while the rate budget refills
}

// rateWait is how long until the rate budget holds need requests again.
// Hetzner refills it evenly until rate.Reset, when it is full (with a limit
// of 3600 per hour: one request per second). Zero when enough is left or the
// headers are missing.
func rateWait(rate hetzner.RateLimit, need int, now time.Time) time.Duration {
	need = max(need, 1)
	missing := rate.Limit - rate.Remaining
	untilFull := rate.Reset.Sub(now)
	if rate.Limit == 0 || rate.Remaining >= need || missing <= 0 || untilFull <= 0 {
		return 0
	}
	perRequest := untilFull / time.Duration(missing)
	return min(time.Duration(need-rate.Remaining)*perRequest, untilFull)
}

func stateOf(ps projectStatus) watch.State {
	st := watch.State{Servers: map[int64]hetzner.Server{}, Volumes: map[int64]hetzner.Volume{}, FloatingIPs: map[int64]hetzner.FloatingIP{}}
	for _, s := range ps.AllServers { // events cover every server, whatever -l shows
		st.Servers[s.ID] = hetzner.Server{ID: s.ID, Name: s.Name, Status: s.Status, Labels: s.Labels}
	}
	for _, v := range ps.Volumes {
		st.Volumes[v.ID] = hetzner.Volume{ID: v.ID, Name: v.Name, ServerID: v.ServerID}
	}
	for _, f := range ps.FloatingIPs {
		st.FloatingIPs[f.ID] = hetzner.FloatingIP{ID: f.ID, Name: f.Name, IP: f.IP, ServerID: f.ServerID}
	}
	return st
}

// drawWatch draws one screen of the watch; left is the time until the next
// refresh.
func drawWatch(w io.Writer, project string, now time.Time, ps projectStatus, ok bool, events []watch.Event, problem string, rate hetzner.RateLimit, left time.Duration, slow bool, waitUntil time.Time) {
	fmt.Fprintf(w, "watch %s · %s · metrics: last %s\n\n", project, now.Local().Format("15:04:05 MST"), watchWindow)
	if ok {
		if len(ps.Servers) == 0 {
			fmt.Fprintln(w, "no servers")
		} else {
			t := serverTable([]projectStatus{ps})
			t.Columns = append(t.Columns, "labels")
			for i, s := range ps.Servers {
				t.Rows[i] = append(t.Rows[i], labelString(s.Labels))
			}
			_ = Render(w, "table", t, nil)
			fmt.Fprintln(w, cpuNote)
		}
		fmt.Fprintln(w)
		for _, f := range ps.FloatingIPs {
			fmt.Fprintf(w, "floating ip %-15s → %s\n", f.IP, f.Server)
		}
		for _, v := range ps.Volumes {
			fmt.Fprintf(w, "volume %-20s → %s\n", v.Name, v.Server)
		}
		for _, f := range ps.Flags {
			fmt.Fprintf(w, "FLAG %s: %s\n", f.Resource, f.Reason)
		}
		for _, warn := range ps.Warnings {
			fmt.Fprintf(w, "WARN %s\n", warn)
		}
	}
	fmt.Fprintln(w, "\nEVENTS:")
	if len(events) == 0 {
		fmt.Fprintln(w, "  (none yet)")
	}
	for _, e := range events {
		fmt.Fprintf(w, "  %s  %s\n", e.At.Local().Format("15:04:05"), e.Text)
	}
	fmt.Fprintln(w)
	if problem != "" {
		fmt.Fprintf(w, "last refresh failed: %s\n", problem)
	}
	fmt.Fprintln(w, watchFooter(rate, left, slow, waitUntil))
}

// watchFooter is the last line of the watch, with the time left until the
// next refresh.
func watchFooter(rate hetzner.RateLimit, left time.Duration, slow bool, waitUntil time.Time) string {
	if !waitUntil.IsZero() {
		return fmt.Sprintf("rate limit used up — waiting until %s (%s), when Hetzner has refilled enough for a refresh · rate limit %d/%d · Ctrl-C to stop",
			waitUntil.Local().Format("15:04:05"), secondsLeft(left), rate.Remaining, rate.Limit)
	}
	footer := fmt.Sprintf("rate limit %d/%d · next refresh in %s · Ctrl-C to stop", rate.Remaining, rate.Limit, secondsLeft(left))
	if slow {
		footer = "rate limit low — slowing down · " + footer
	}
	return footer
}

func labelString(l map[string]string) string {
	s := ""
	for _, k := range sortedLabelKeys(l) {
		if s != "" {
			s += ","
		}
		s += k + "=" + l[k]
	}
	return s
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}
