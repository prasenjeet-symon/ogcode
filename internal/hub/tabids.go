package hub

// tabOwner names the browser (extension origin) and its raw tab id behind one
// hub-wide tab id.
type tabOwner struct {
	origin string
	raw    int64
}

// tabTable maps every browser's raw tab ids onto one hub-wide namespace, so
// Chrome and Firefox can both hold the hub and a project's single tab list
// never has two tabs claiming the same id. A raw id is kept verbatim when it
// is still free (a lone browser sees exactly what it announced); a collision
// gets an id from the high range. Mappings are keyed by extension origin, so a
// browser that reconnects finds its tabs under the same ids.
type tabTable struct {
	next  int64
	bySyn map[int64]tabOwner
	byExt map[string]map[int64]int64
}

func newTabTable() *tabTable {
	return &tabTable{
		next:  1,
		bySyn: map[int64]tabOwner{},
		byExt: map[string]map[int64]int64{},
	}
}

// synthetic returns the hub-wide id for one browser's raw tab id, allocating
// it on first sight.
func (t *tabTable) synthetic(origin string, raw int64) int64 {
	if ids := t.byExt[origin]; ids != nil {
		if id, ok := ids[raw]; ok {
			return id
		}
	}
	id := raw
	if _, taken := t.bySyn[id]; taken || id <= 0 {
		id = t.freeID()
	}
	t.bySyn[id] = tabOwner{origin: origin, raw: raw}
	if t.byExt[origin] == nil {
		t.byExt[origin] = map[int64]int64{}
	}
	t.byExt[origin][raw] = id
	return id
}

// freeID hands out an id from 1e6 upward that no browser owns yet.
func (t *tabTable) freeID() int64 {
	if t.next < 1_000_000 {
		t.next = 1_000_000
	}
	for {
		id := t.next
		t.next++
		if _, taken := t.bySyn[id]; !taken {
			return id
		}
	}
}

// removeOrigin drops every mapping for one browser, so its hub-wide ids
// become available again (and stop answering ops). A browser that reconnects
// simply re-announces its tabs and mints fresh ids.
func (t *tabTable) removeOrigin(origin string) {
	ids, ok := t.byExt[origin]
	if !ok {
		return
	}
	for _, syn := range ids {
		delete(t.bySyn, syn)
	}
	delete(t.byExt, origin)
}

// owner reports which browser and raw id a hub-wide tab id belongs to.
func (t *tabTable) owner(synthetic int64) (tabOwner, bool) {
	o, ok := t.bySyn[synthetic]
	return o, ok
}
