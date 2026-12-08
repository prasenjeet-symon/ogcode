package server

import (
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/usage"
)

// activityDefaultDays is how far back the series reaches when ?from is absent:
// one year of calendar days, so a heatmap always has a year to draw.
const activityDefaultDays = 366

// activityCacheTTL bounds how stale a memoized series may be. A turn adds at
// most a few seconds of spend, and the client keeps its own copy for a minute,
// so a short server-side memo costs a reader nothing they could notice.
const activityCacheTTL = 30 * time.Second

// activityCache memoizes one server's assembled heatmap series, keyed by the
// requested range. The card mounts on the home page and again in every new
// session, and each mount would otherwise walk the transcript index and the
// whole spend ledger; holding the lock across the read also makes concurrent
// mounts share one query instead of queueing several.
type activityCache struct {
	mu     sync.Mutex
	key    string
	at     time.Time
	series activitySeries
}

func (c *activityCache) do(key string, compute func() (activitySeries, error)) (activitySeries, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && c.key == key && time.Since(c.at) <= activityCacheTTL {
		return c.series, nil
	}
	series, err := compute()
	if err != nil {
		return activitySeries{}, err
	}
	c.key, c.at, c.series = key, time.Now(), series
	return series, nil
}

// activityDay is one local day of the activity series: how many distinct
// sessions worked in this workspace that day and the tokens they spent.
type activityDay struct {
	Day      string `json:"day"` // YYYY-MM-DD, local time
	Sessions int    `json:"sessions"`
	Tokens   int    `json:"tokens"`
}

// activitySeries is the sparse per-day activity behind the web heatmap: only
// days with any activity appear, in ascending day order.
type activitySeries struct {
	From int64         `json:"from"`
	To   int64         `json:"to"`
	Days []activityDay `json:"days"`
}

// handleActivity returns this workspace's per-day activity between ?from and ?to
// (unix ms, from inclusive and to exclusive; both optional, defaulting to the
// last 366 days up to now). Sessions are counted from the project's own
// database and tokens from the global spend ledger, both scoped to this
// workspace — the ledger rows written under the workspace directory, its task
// worktrees included.
func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	from, err := msParam(r, "from")
	if err != nil {
		writeError(w, http.StatusBadRequest, "from: "+err.Error())
		return
	}
	to, err := msParam(r, "to")
	if err != nil {
		writeError(w, http.StatusBadRequest, "to: "+err.Error())
		return
	}
	if to <= 0 {
		to = time.Now().UnixMilli()
	}
	if from <= 0 {
		from = time.UnixMilli(to).AddDate(0, 0, -activityDefaultDays).UnixMilli()
	}

	key := strconv.FormatInt(from, 10) + ":" + strconv.FormatInt(to, 10)
	series, err := s.activityCache.do(key, func() (activitySeries, error) {
		return s.buildActivity(from, to)
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, series)
}

// buildActivity assembles the series from the two stores. The token side is
// usage.DailyEffective rather than usage.Summarize: the heatmap reads one
// figure per day, and Summarize would price every model and count the sessions
// behind each one to produce totals nothing here looks at.
func (s *Server) buildActivity(from, to int64) (activitySeries, error) {
	active, err := s.store.ActiveDays(s.dir, from, to)
	if err != nil {
		return activitySeries{}, err
	}
	spent, err := usage.DailyEffective(s.usage.DB(), from, to, s.dir)
	if err != nil {
		return activitySeries{}, err
	}

	days := make(map[string]*activityDay, len(active))
	for day, sessions := range active {
		days[day] = &activityDay{Day: day, Sessions: sessions}
	}
	// A ledger day can exist without a session row — usage from a session
	// since deleted — so the token days are merged in their own right.
	for day, tokens := range spent {
		if a := days[day]; a != nil {
			a.Tokens = tokens
			continue
		}
		days[day] = &activityDay{Day: day, Tokens: tokens}
	}

	out := make([]activityDay, 0, len(days))
	for _, d := range days {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	return activitySeries{From: from, To: to, Days: out}, nil
}
