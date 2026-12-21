package domain

import (
	"sort"
	"strings"
	"time"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/audit"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/fault"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/store"
)

// UnitRow is a unit in a list.
type UnitRow struct {
	Unit    Unit
	Part    Part
	Parent  Unit // zero when the unit is not fitted in anything
	Missing int  // open BOM lines at any depth
}

// UnitFilter narrows the unit list.
type UnitFilter struct {
	Search string
	Status string
	PartID int64
	Loose  bool // only units not fitted in another unit
}

// Units lists units, newest first.
func (s *Service) Units(f UnitFilter) ([]UnitRow, error) {
	search := strings.ToLower(strings.TrimSpace(f.Search))
	var out []UnitRow
	err := s.db.View(func(tx *store.Tx) error {
		g := s.load(tx)
		for _, u := range s.units.List(tx, nil) {
			if (f.Status != "" && u.Status != f.Status) || (f.PartID != 0 && u.PartID != f.PartID) {
				continue
			}
			part := g.parts[u.PartID]
			text := strings.ToLower(u.Serial + " " + part.Label() + " " + u.WorkOrder + " " + u.Customer + " " + u.ShipRef + " " + u.SupplierLot)
			if !strings.Contains(text, search) {
				continue
			}
			row := UnitRow{Unit: u, Part: part}
			if link, fitted := g.parentLink(u.ID); fitted {
				if f.Loose {
					continue
				}
				row.Parent = g.units[link.ParentID]
			}
			if u.Status != StatusScrapped {
				row.Missing = len(g.shortages(u.ID))
			}
			out = append(out, row)
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Unit.ID > out[j].Unit.ID })
	return out, err
}

// Need is the progress of one BOM line of a unit.
type Need struct {
	Part       Part
	References string
	Qty        float64
	Have       float64
}

// Done reports whether the line is satisfied.
func (n Need) Done() bool { return n.Have+epsilon >= n.Qty }

// LinkRow is one entry of the component history of a unit.
type LinkRow struct {
	Link Install
	Part Part
	Code string
}

// UnitView is everything shown on a unit page.
type UnitView struct {
	UnitRow
	Tree      []TreeRow
	Needs     []Need
	Shortages []Shortage
	Blockers  []string
	Links     []LinkRow // newest first, including removed components
	Used      []UpRow
	InService bool
	History   []audit.Entry
}

// UnitDetail loads a unit page. asBuilt lists the structure at the moment the
// unit was first completed instead of the structure now.
func (s *Service) UnitDetail(id int64, asBuilt bool) (UnitView, error) {
	var v UnitView
	err := s.db.View(func(tx *store.Tx) error {
		g := s.load(tx)
		u, ok := g.units[id]
		if !ok {
			return store.ErrNotFound
		}
		v.Unit, v.Part = u, g.parts[u.PartID]
		if link, fitted := g.parentLink(id); fitted {
			v.Parent = g.units[link.ParentID]
		}
		at := time.Time{}
		if asBuilt {
			if u.BuiltAt.IsZero() {
				return fault.Invalid("", "Unit %s has not been completed, so it has no as-built record yet.", u.Serial)
			}
			at = u.BuiltAt
		}
		v.Tree = g.tree(id, at)
		for _, r := range u.BOM {
			v.Needs = append(v.Needs, Need{Part: g.parts[r.PartID], References: r.References, Qty: r.Qty, Have: g.fittedQty(id, r.PartID)})
		}
		v.Shortages = g.shortages(id)
		v.Missing = len(v.Shortages)
		v.Blockers = g.blockers(id)
		for _, i := range g.down[id] {
			v.Links = append(v.Links, g.linkRow(i))
		}
		sort.SliceStable(v.Links, func(i, j int) bool { return v.Links[i].Link.ID > v.Links[j].Link.ID })
		v.Used = g.whereUsed(g.up[id])
		v.InService = g.inService(id)
		v.History = s.log.For(tx, "unit", id)
		return nil
	})
	return v, err
}

func (g *graph) linkRow(i Install) LinkRow {
	row := LinkRow{Link: i, Part: g.parts[i.PartID], Code: g.lots[i.LotID].Number}
	if i.ChildID != 0 {
		row.Code = g.units[i.ChildID].Serial
	}
	return row
}

// LinkDetail loads one component link and its parent unit.
func (s *Service) LinkDetail(id int64) (LinkRow, Unit, error) {
	var row LinkRow
	var parent Unit
	err := s.db.View(func(tx *store.Tx) error {
		i, err := s.installs.Get(tx, id)
		if err != nil {
			return err
		}
		g := s.load(tx)
		row, parent = g.linkRow(i), g.units[i.ParentID]
		return nil
	})
	return row, parent, err
}

// Match is a unit or lot found by a scan.
type Match struct {
	Kind        string
	ID          int64
	Code        string
	Part        Part
	Status      string
	SupplierLot string
}

// Find looks up a scanned code: serial number, lot number or supplier lot.
func (s *Service) Find(scan string) ([]Match, error) {
	number, code := splitCode(scan)
	var out []Match
	if code == "" {
		return out, nil
	}
	err := s.db.View(func(tx *store.Tx) error {
		partFor := func(id int64) (Part, bool) {
			p, err := s.parts.Get(tx, id)
			return p, err == nil && (number == "" || same(number, p.Number))
		}
		for _, u := range s.units.List(tx, func(u Unit) bool { return same(u.Serial, code) || (u.SupplierLot != "" && same(u.SupplierLot, code)) }) {
			if p, ok := partFor(u.PartID); ok {
				out = append(out, Match{KindUnit, u.ID, u.Serial, p, u.Status, u.SupplierLot})
			}
		}
		for _, l := range s.lots.List(tx, func(l Lot) bool { return same(l.Number, code) || (l.SupplierLot != "" && same(l.SupplierLot, code)) }) {
			if p, ok := partFor(l.PartID); ok {
				status := ""
				if l.OnHold {
					status = StatusHold
				}
				out = append(out, Match{KindLot, l.ID, l.Number, p, status, l.SupplierLot})
			}
		}
		return nil
	})
	return out, err
}

// UnitBySerial resolves a serial number for a station. partNumber may be
// empty when only one part uses the serial number.
func (s *Service) UnitBySerial(serial, partNumber string) (int64, error) {
	if number, code := splitCode(serial); number != "" {
		partNumber, serial = number, code
	}
	matches, err := s.Find(serial)
	if err != nil {
		return 0, err
	}
	var id int64
	for _, m := range matches {
		if m.Kind != KindUnit || !same(m.Code, serial) || (partNumber != "" && !same(m.Part.Number, partNumber)) {
			continue
		}
		if id != 0 {
			return 0, fault.Invalid("part", "More than one part uses serial %s. State the part number.", serial)
		}
		id = m.ID
	}
	if id == 0 {
		return 0, store.ErrNotFound
	}
	return id, nil
}

// PartByNumber finds an active part for the API.
func (s *Service) PartByNumber(number string) (Part, error) {
	var p Part
	err := s.db.View(func(tx *store.Tx) error {
		found := false
		p, found = s.parts.First(tx, func(x Part) bool { return x.Active && same(x.Number, number) })
		if !found {
			return fault.Invalid("part", "Part %q is not known or not active.", number)
		}
		return nil
	})
	return p, err
}

// Trace runs a recall search.
func (s *Service) Trace(q TraceQuery) (TraceResult, error) {
	var res TraceResult
	err := s.db.View(func(tx *store.Tx) error {
		res = s.load(tx).trace(tx, s, q)
		return nil
	})
	return res, err
}

// HoldTraced places all matching lots, loose component units and affected
// units still in house on hold, in one transaction. It returns how many
// lots and units were newly held.
func (s *Service) HoldTraced(a Actor, q TraceQuery, reason string) (lots, units int, err error) {
	if !a.Supervisor {
		return 0, 0, fault.Denied("Only a quality lead can hold everything found.")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return 0, 0, fault.Invalid("reason", "Enter the recall reference or reason.")
	}
	if q.Empty() {
		return 0, 0, fault.Invalid("", "Search for a lot first.")
	}
	err = s.db.Update(func(tx *store.Tx) error {
		g := s.load(tx)
		res := g.trace(tx, s, q)
		done := map[int64]bool{}
		holdUnit := func(id int64) error {
			u := g.units[id]
			if done[id] || (u.Status != StatusBuilding && u.Status != StatusComplete) {
				return nil
			}
			done[id] = true
			units++
			return s.hold(tx, a.Name, &u, reason)
		}
		for _, src := range res.Sources {
			if src.Kind == KindUnit {
				if err := holdUnit(src.ID); err != nil {
					return err
				}
				continue
			}
			l := g.lots[src.ID]
			if l.OnHold {
				continue
			}
			l.OnHold, l.HoldReason = true, reason
			if err := s.lots.Update(tx, &l); err != nil {
				return err
			}
			if err := s.log.Add(tx, a.Name, "held", "lot", l.ID, l.Number+": "+reason); err != nil {
				return err
			}
			lots++
		}
		for _, hit := range res.Affected {
			if err := holdUnit(hit.Unit.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return lots, units, nil
}

// Dashboard is the live summary.
type Dashboard struct {
	Building    int
	Complete    int // finished products ready to ship
	Blocked     int // finished products complete but short or containing held material
	Hold        int
	Shipped30   int
	LotsHeld    int
	Oldest      []UnitRow // units longest in building
	Held        []UnitRow
	Expiring    []LotRow // stock that expires within 30 days or has expired
	RecentLinks []RecentLink
}

// RecentLink is a recent component change.
type RecentLink struct {
	LinkRow
	Parent Unit
}

// Dashboard computes the live summary.
func (s *Service) Dashboard() (Dashboard, error) {
	var d Dashboard
	now := time.Now()
	err := s.db.View(func(tx *store.Tx) error {
		g := s.load(tx)
		for _, u := range s.units.List(tx, nil) {
			part := g.parts[u.PartID]
			row := UnitRow{Unit: u, Part: part}
			if link, fitted := g.parentLink(u.ID); fitted {
				row.Parent = g.units[link.ParentID]
			}
			switch u.Status {
			case StatusBuilding:
				d.Building++
				if len(d.Oldest) < 8 { // List is in ID order, so oldest first
					row.Missing = len(g.shortages(u.ID))
					d.Oldest = append(d.Oldest, row)
				}
			case StatusHold:
				d.Hold++
				d.Held = append(d.Held, row)
			case StatusShipped:
				if now.Sub(u.ShippedAt) <= 30*24*time.Hour {
					d.Shipped30++
				}
			case StatusComplete:
				if !part.Finished || row.Parent.ID != 0 {
					break
				}
				if len(g.shortages(u.ID)) > 0 || len(g.blockers(u.ID)) > 0 {
					d.Blocked++
				} else {
					d.Complete++
				}
			}
		}
		sort.SliceStable(d.Held, func(i, j int) bool { return d.Held[i].Unit.UpdatedAt.After(d.Held[j].Unit.UpdatedAt) })
		if len(d.Held) > 8 {
			d.Held = d.Held[:8]
		}
		for _, l := range s.lots.List(tx, nil) {
			if l.OnHold {
				d.LotsHeld++
			}
			if l.ExpiresAt.IsZero() || l.ExpiresAt.After(now.AddDate(0, 0, 30)) {
				continue
			}
			if left := g.lotBalance(l); left > epsilon {
				d.Expiring = append(d.Expiring, LotRow{Lot: l, Part: g.parts[l.PartID], Balance: left, Expired: l.Expired(now)})
			}
		}
		sort.SliceStable(d.Expiring, func(i, j int) bool { return d.Expiring[i].Lot.ExpiresAt.Before(d.Expiring[j].Lot.ExpiresAt) })
		if len(d.Expiring) > 8 {
			d.Expiring = d.Expiring[:8]
		}
		links := s.installs.List(tx, nil)
		for n := len(links) - 1; n >= 0 && len(d.RecentLinks) < 10; n-- {
			d.RecentLinks = append(d.RecentLinks, RecentLink{g.linkRow(links[n]), g.units[links[n].ParentID]})
		}
		return nil
	})
	return d, err
}

// ReplaceRow is the replacement record of one component part.
type ReplaceRow struct {
	Part      Part
	Installed float64
	Removed   float64
	Rate      float64 // removed / installed x 100
}

// Count is a label with a number.
type Count struct {
	Label string
	N     int
}

// Report covers a period [From, To).
type Report struct {
	Completed int
	Shipped   int
	Full      int     // completed units that still have a full genealogy now
	Coverage  float64 // Full / Completed x 100
	HasUnits  bool
	Replaced  []ReplaceRow
	Reasons   []Count
}

// Report computes output, genealogy coverage and component replacement.
// Scan-error corrections are excluded from both sides of the replacement
// rate because the component was never really fitted.
func (s *Service) Report(from, to time.Time) (Report, error) {
	var r Report
	in := func(t time.Time) bool { return !t.IsZero() && !t.Before(from) && t.Before(to) }
	err := s.db.View(func(tx *store.Tx) error {
		g := s.load(tx)
		for _, u := range s.units.List(tx, nil) {
			if in(u.ShippedAt) {
				r.Shipped++
			}
			if len(u.BOM) == 0 || !in(u.BuiltAt) {
				continue
			}
			r.Completed++
			if len(g.shortages(u.ID)) == 0 {
				r.Full++
			}
		}
		if r.Completed > 0 {
			r.HasUnits = true
			r.Coverage = float64(r.Full) / float64(r.Completed) * 100
		}
		rows := map[int64]*ReplaceRow{}
		reasons := map[string]int{}
		for _, i := range s.installs.List(tx, nil) {
			if in(i.RemovedAt) {
				reasons[i.Reason]++
			}
			if i.Reason == ReasonScanError {
				continue
			}
			row := rows[i.PartID]
			if row == nil {
				row = &ReplaceRow{Part: g.parts[i.PartID]}
				rows[i.PartID] = row
			}
			if in(i.InstalledAt) {
				row.Installed += i.Qty
			}
			if in(i.RemovedAt) {
				row.Removed += i.Qty
			}
		}
		for _, row := range rows {
			if row.Installed == 0 && row.Removed == 0 {
				continue
			}
			if row.Installed > 0 {
				row.Rate = row.Removed / row.Installed * 100
			}
			r.Replaced = append(r.Replaced, *row)
		}
		for label, n := range reasons {
			r.Reasons = append(r.Reasons, Count{label, n})
		}
		return nil
	})
	sort.Slice(r.Replaced, func(i, j int) bool {
		if r.Replaced[i].Removed != r.Replaced[j].Removed {
			return r.Replaced[i].Removed > r.Replaced[j].Removed
		}
		return r.Replaced[i].Part.Number < r.Replaced[j].Part.Number
	})
	sort.Slice(r.Reasons, func(i, j int) bool {
		if r.Reasons[i].N != r.Reasons[j].N {
			return r.Reasons[i].N > r.Reasons[j].N
		}
		return r.Reasons[i].Label < r.Reasons[j].Label
	})
	return r, err
}
