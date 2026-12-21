package domain

import (
	"strings"
	"time"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/store"
)

// graph is an in-memory index of all links, built once per operation so that
// walks at any depth do not rescan the tables.
type graph struct {
	parts  map[int64]Part
	units  map[int64]Unit
	lots   map[int64]Lot
	down   map[int64][]Install // by parent unit, including removed links
	up     map[int64][]Install // by child unit, including removed links
	lotUse map[int64][]Install // by lot, including removed links
}

func (s *Service) load(tx *store.Tx) *graph {
	g := &graph{
		parts:  map[int64]Part{},
		units:  map[int64]Unit{},
		lots:   map[int64]Lot{},
		down:   map[int64][]Install{},
		up:     map[int64][]Install{},
		lotUse: map[int64][]Install{},
	}
	for _, p := range s.parts.List(tx, nil) {
		g.parts[p.ID] = p
	}
	for _, u := range s.units.List(tx, nil) {
		g.units[u.ID] = u
	}
	for _, l := range s.lots.List(tx, nil) {
		g.lots[l.ID] = l
	}
	for _, i := range s.installs.List(tx, nil) {
		g.down[i.ParentID] = append(g.down[i.ParentID], i)
		if i.ChildID != 0 {
			g.up[i.ChildID] = append(g.up[i.ChildID], i)
		} else {
			g.lotUse[i.LotID] = append(g.lotUse[i.LotID], i)
		}
	}
	return g
}

// parentLink returns the link that currently holds a unit, if any.
func (g *graph) parentLink(unitID int64) (Install, bool) {
	for _, i := range g.up[unitID] {
		if i.Fitted() {
			return i, true
		}
	}
	return Install{}, false
}

// ancestors returns the current parents of a unit from nearest to furthest.
func (g *graph) ancestors(unitID int64) []int64 {
	var out []int64
	seen := map[int64]bool{unitID: true}
	for {
		link, ok := g.parentLink(unitID)
		if !ok || seen[link.ParentID] {
			return out
		}
		unitID = link.ParentID
		seen[unitID] = true
		out = append(out, unitID)
	}
}

// inService reports whether a unit, or anything it is fitted in, has left the
// normal build. Component changes then need a quality lead.
func (g *graph) inService(unitID int64) bool {
	for _, id := range append([]int64{unitID}, g.ancestors(unitID)...) {
		if g.units[id].Status != StatusBuilding {
			return true
		}
	}
	return false
}

func (g *graph) fittedQty(unitID, partID int64) float64 {
	total := 0.0
	for _, i := range g.down[unitID] {
		if i.Fitted() && i.PartID == partID {
			total += i.Qty
		}
	}
	return roundQty(total)
}

func (g *graph) lotBalance(l Lot) float64 {
	left := l.Received
	for _, i := range g.lotUse[l.ID] {
		if consumes(i) {
			left -= i.Qty
		}
	}
	return roundQty(left)
}

// below calls visit for every fitted link under a unit, at any depth.
func (g *graph) below(unitID int64, visit func(Install)) {
	seen := map[int64]bool{}
	var walk func(id int64)
	walk = func(id int64) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, i := range g.down[id] {
			if !i.Fitted() {
				continue
			}
			visit(i)
			if i.ChildID != 0 {
				walk(i.ChildID)
			}
		}
	}
	walk(unitID)
}

// Shortage is a component missing from a unit.
type Shortage struct {
	Unit    Unit
	Part    Part
	Need    float64
	Have    float64
	Missing float64
}

// shortages compares a unit, and every subassembly in it, with its BOM.
func (g *graph) shortages(unitID int64) []Shortage {
	var out []Shortage
	check := func(id int64) {
		u := g.units[id]
		for _, r := range u.BOM {
			have := g.fittedQty(id, r.PartID)
			if have+epsilon < r.Qty {
				out = append(out, Shortage{Unit: u, Part: g.parts[r.PartID], Need: r.Qty, Have: have, Missing: roundQty(r.Qty - have)})
			}
		}
	}
	check(unitID)
	g.below(unitID, func(i Install) {
		if i.ChildID != 0 {
			check(i.ChildID)
		}
	})
	return out
}

// blockers lists held material inside a unit, at any depth.
func (g *graph) blockers(unitID int64) []string {
	var out []string
	seen := map[int64]bool{}
	g.below(unitID, func(i Install) {
		if i.ChildID != 0 {
			if u := g.units[i.ChildID]; u.Status == StatusHold {
				out = append(out, "Unit "+u.Serial+" ("+g.parts[u.PartID].Number+") is on hold: "+u.HoldReason)
			}
			return
		}
		if l := g.lots[i.LotID]; l.OnHold && !seen[l.ID] {
			seen[l.ID] = true
			out = append(out, "Lot "+l.Number+" ("+g.parts[l.PartID].Number+") is on hold: "+l.HoldReason)
		}
	})
	return out
}

// Kinds of rows in a structure listing.
const (
	KindUnit    = "unit"
	KindLot     = "lot"
	KindMissing = "missing"
)

// TreeRow is one line of an indented structure. Depth 0 is the unit itself.
type TreeRow struct {
	Depth       int
	Kind        string
	ID          int64 // unit or lot ID
	Code        string
	Part        Part
	Qty         float64
	Status      string
	Supplier    string
	SupplierLot string
	Link        Install
}

// Indent is the left padding of the row in rem.
func (r TreeRow) Indent() float64 { return 0.8 + 1.6*float64(r.Depth) }

// tree lists the structure of a unit at a moment; zero time means now. Missing
// components are shown only for the current structure.
func (g *graph) tree(unitID int64, at time.Time) []TreeRow {
	root := g.units[unitID]
	out := []TreeRow{{
		Kind: KindUnit, ID: root.ID, Code: root.Serial, Part: g.parts[root.PartID], Qty: 1,
		Status: root.Status, Supplier: root.Supplier, SupplierLot: root.SupplierLot,
	}}
	path := map[int64]bool{}
	var walk func(id int64, depth int)
	walk = func(id int64, depth int) {
		if path[id] {
			return
		}
		path[id] = true
		defer delete(path, id)
		for _, i := range g.down[id] {
			if !i.fittedAt(at) {
				continue
			}
			row := TreeRow{Depth: depth, Part: g.parts[i.PartID], Qty: i.Qty, Link: i}
			if i.ChildID != 0 {
				u := g.units[i.ChildID]
				row.Kind, row.ID, row.Code, row.Status = KindUnit, u.ID, u.Serial, u.Status
				row.Supplier, row.SupplierLot = u.Supplier, u.SupplierLot
				out = append(out, row)
				walk(u.ID, depth+1)
				continue
			}
			l := g.lots[i.LotID]
			row.Kind, row.ID, row.Code = KindLot, l.ID, l.Number
			row.Supplier, row.SupplierLot = l.Supplier, l.SupplierLot
			if l.OnHold {
				row.Status = StatusHold
			}
			out = append(out, row)
		}
		if !at.IsZero() {
			return
		}
		for _, r := range g.units[id].BOM {
			if have := g.fittedQty(id, r.PartID); have+epsilon < r.Qty {
				out = append(out, TreeRow{Depth: depth, Kind: KindMissing, Part: g.parts[r.PartID], Qty: roundQty(r.Qty - have)})
			}
		}
	}
	walk(unitID, 1)
	return out
}

// UpRow is one line of a where-used listing.
type UpRow struct {
	Depth   int
	Unit    Unit
	Part    Part
	Link    Install
	Current bool // every link from the start to this unit is still in place
}

// Indent is the left padding of the row in rem.
func (r UpRow) Indent() float64 { return 0.8 + 1.6*float64(r.Depth) }

// whereUsed follows links upwards, including links that were removed.
func (g *graph) whereUsed(links []Install) []UpRow {
	var out []UpRow
	path := map[int64]bool{}
	var walk func(links []Install, depth int, current bool)
	walk = func(links []Install, depth int, current bool) {
		for _, i := range links {
			if path[i.ParentID] {
				continue
			}
			now := current && i.Fitted()
			u := g.units[i.ParentID]
			out = append(out, UpRow{Depth: depth, Unit: u, Part: g.parts[u.PartID], Link: i, Current: now})
			path[u.ID] = true
			walk(g.up[u.ID], depth+1, now)
			delete(path, u.ID)
		}
	}
	walk(links, 0, true)
	return out
}

// TraceQuery describes suspect material.
type TraceQuery struct {
	Code     string // lot number, supplier lot or serial number
	Supplier string
	PartID   int64
	History  bool // include units the material was already removed from
}

// Empty reports whether nothing was asked.
func (q TraceQuery) Empty() bool { return q.Code == "" && q.Supplier == "" }

// TraceSource is suspect material that matches a query.
type TraceSource struct {
	Kind        string
	ID          int64
	Code        string
	Part        Part
	Supplier    string
	SupplierLot string
	Status      string
	Received    float64
	Balance     float64
	Affected    int
}

// Affected is an outermost unit that contains suspect material.
type Affected struct {
	Unit    Unit
	Part    Part
	Source  string
	Path    string
	Qty     float64
	Current bool
}

// TraceResult answers a recall search. The counts are distinct units.
type TraceResult struct {
	Sources  []TraceSource
	Affected []Affected
	Units    int
	Shipped  int
	InHouse  int
	Held     int
	Scrapped int
}

// trace finds suspect material and every outermost unit that contains it.
func (g *graph) trace(tx *store.Tx, s *Service, q TraceQuery) TraceResult {
	var res TraceResult
	if q.Empty() {
		return res
	}
	matches := func(partID int64, supplier string, codes ...string) bool {
		if q.PartID != 0 && q.PartID != partID {
			return false
		}
		if q.Supplier != "" && !strings.Contains(strings.ToLower(supplier), strings.ToLower(q.Supplier)) {
			return false
		}
		if q.Code == "" {
			return true
		}
		for _, code := range codes {
			if code != "" && same(code, q.Code) {
				return true
			}
		}
		return false
	}
	counted := map[int64]bool{}
	follow := func(src *TraceSource, links []Install) {
		hit := map[int64]bool{}
		path := map[int64]bool{}
		var walk func(links []Install, trail string, qty float64, current bool)
		walk = func(links []Install, trail string, qty float64, current bool) {
			for _, i := range links {
				if (!i.Fitted() && !q.History) || path[i.ParentID] {
					continue
				}
				u := g.units[i.ParentID]
				now := current && i.Fitted()
				amount := qty
				if amount == 0 {
					amount = i.Qty // quantity of the suspect item itself
				}
				line := u.Serial + " > " + trail
				if _, inside := g.parentLink(u.ID); !inside {
					res.Affected = append(res.Affected, Affected{Unit: u, Part: g.parts[u.PartID], Source: src.Code, Path: line, Qty: amount, Current: now})
					hit[u.ID] = true
					if !counted[u.ID] {
						counted[u.ID] = true
						res.Units++
						switch u.Status {
						case StatusShipped:
							res.Shipped++
						case StatusScrapped:
							res.Scrapped++
						case StatusHold:
							res.Held++
							res.InHouse++
						default:
							res.InHouse++
						}
					}
				}
				path[u.ID] = true
				walk(g.up[u.ID], line, amount, now)
				delete(path, u.ID)
			}
		}
		walk(links, src.Code, 0, true)
		src.Affected = len(hit)
	}
	for _, l := range s.lots.List(tx, func(l Lot) bool { return matches(l.PartID, l.Supplier, l.Number, l.SupplierLot) }) {
		src := TraceSource{Kind: KindLot, ID: l.ID, Code: l.Number, Part: g.parts[l.PartID], Supplier: l.Supplier,
			SupplierLot: l.SupplierLot, Received: l.Received, Balance: g.lotBalance(l)}
		if l.OnHold {
			src.Status = StatusHold
		}
		follow(&src, g.lotUse[l.ID])
		res.Sources = append(res.Sources, src)
	}
	for _, u := range s.units.List(tx, func(u Unit) bool { return matches(u.PartID, u.Supplier, u.Serial, u.SupplierLot) }) {
		src := TraceSource{Kind: KindUnit, ID: u.ID, Code: u.Serial, Part: g.parts[u.PartID], Supplier: u.Supplier,
			SupplierLot: u.SupplierLot, Status: u.Status, Received: 1}
		if _, inside := g.parentLink(u.ID); !inside && u.Status != StatusScrapped && u.Status != StatusShipped {
			src.Balance = 1
		}
		follow(&src, g.up[u.ID])
		res.Sources = append(res.Sources, src)
	}
	return res
}
