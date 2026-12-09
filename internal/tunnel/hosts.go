package tunnel

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/portmap"
)

// portAll reads the port registry Entries joins against. It is a package
// variable so tests join against a fixed registry without touching the
// real ~/.ogcode/ports.json.
var portAll = portmap.All

// Entry is one allocated project: its canonical dir, its stable public
// hostname, and the port its ogcode server is recorded on. Port 0 means
// portmap has no recorded port for the dir (the project has not been served
// here yet), so config rendering skips it and callers can warn.
type Entry struct {
	Dir      string
	Hostname string
	Port     int
}

// HostFor returns the stable public hostname for dir, allocating and
// persisting one on first sight. The same dir always gets the same hostname
// back — that stability is the point of the package. It needs a configured
// domain (LoadSettings, env overrides included) to mint new hosts from.
//
// Allocations store the FULL hostname, so changing the domain later does not
// rewrite existing allocations: a dir keeps the hostname (and domain) it was
// first allocated under, and only new projects mint under the new domain.
func HostFor(dir string) (string, error) {
	canon := canonicalDir(dir)
	allocs, err := loadAllocations()
	if err != nil {
		return "", err
	}
	if host, ok := allocs[canon]; ok && host != "" {
		return host, nil
	}
	s, err := LoadSettings()
	if err != nil {
		return "", err
	}
	domain, ok := normalizeDomain(s.Domain)
	if !ok {
		return "", errors.New("tunnel: no domain configured — run ogcode tunnel init --domain ...")
	}
	slug := slugify(filepath.Base(canon))
	host := slug + "." + domain
	// First dir to claim a slug gets <slug>.<domain>; a later DIFFERENT dir
	// with the same slug gets <slug>-2, -3, … The counter is implicit in the
	// map itself — hosts.json is the source of truth, and existing hosts are
	// never renumbered when a new collision arrives.
	used := make(map[string]bool, len(allocs))
	for _, h := range allocs {
		used[h] = true
	}
	for n := 2; used[host]; n++ {
		host = fmt.Sprintf("%s-%d.%s", slug, n, domain)
	}
	allocs[canon] = host
	if err := saveAllocations(allocs); err != nil {
		return "", err
	}
	return host, nil
}

// Allocations returns the persisted canonical-dir -> hostname map. A missing
// hosts.json reads as an empty map; corrupt JSON is an error.
func Allocations() (map[string]string, error) {
	return loadAllocations()
}

// Entries joins the allocations with portmap.All() — every allocated dir
// appears exactly once, with its recorded port or 0 when portmap has none —
// sorted by hostname so tables and the rendered config are deterministic.
func Entries() ([]Entry, error) {
	allocs, err := loadAllocations()
	if err != nil {
		return nil, err
	}
	ports := portAll()
	entries := make([]Entry, 0, len(allocs))
	for dir, host := range allocs {
		entries = append(entries, Entry{Dir: dir, Hostname: host, Port: ports[canonKey(dir)]})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Hostname != entries[j].Hostname {
			return entries[i].Hostname < entries[j].Hostname
		}
		return entries[i].Dir < entries[j].Dir
	})
	return entries, nil
}

// canonKey is the portmap registry key for a stored allocation dir. Stored
// dirs are already canonical, but re-canonicalizing keeps the join correct
// if hosts.json was ever written by hand with a different spelling.
func canonKey(dir string) string { return canonicalDir(dir) }

var _ = portmap.All // portAll's default; keeps the import on the named seam

// loadAllocations reads hosts.json. Missing -> empty map, nil error.
func loadAllocations() (map[string]string, error) {
	allocs := map[string]string{}
	path := hostsPath()
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return allocs, nil
	case err != nil:
		return nil, fmt.Errorf("tunnel: read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &allocs); err != nil {
		return nil, fmt.Errorf("tunnel: parse %s: %w", path, err)
	}
	if allocs == nil {
		allocs = map[string]string{}
	}
	return allocs, nil
}

func saveAllocations(allocs map[string]string) error {
	if tunnelDir() == "" {
		return errors.New("tunnel: cannot locate the tunnel directory (~/.ogcode/tunnel)")
	}
	data, err := json.MarshalIndent(allocs, "", "  ")
	if err != nil {
		return fmt.Errorf("tunnel: encode allocations: %w", err)
	}
	return writeFileAtomic(tunnelDir(), hostsFile, append(data, '\n'))
}

// slugify folds a directory base name into a DNS label: lowercased, every
// run of characters outside [a-z0-9-] collapsed to a single '-', leading and
// trailing '-' trimmed, truncated to 40 characters (then re-trimmed), and
// "project" when nothing usable remains.
func slugify(name string) string {
	lower := strings.ToLower(name)
	var b strings.Builder
	lastDash := true // trims leading separators for free
	for _, r := range lower {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	if slug == "" {
		return "project"
	}
	return slug
}
