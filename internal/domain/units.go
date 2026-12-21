package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/fault"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/store"
)

// MaxBatch is the most serial numbers accepted in one registration.
const MaxBatch = 500

// NewUnits describes serial numbers to register together.
type NewUnits struct {
	PartID      int64
	Serials     []string
	WorkOrder   string
	Supplier    string
	SupplierLot string
}

// RegisterUnits adds serial numbers. A part with a bill of material starts in
// building; a part without one is a purchased component and is ready to fit.
func (s *Service) RegisterUnits(actor string, in NewUnits) ([]int64, error) {
	if len(in.Serials) == 0 {
		return nil, fault.Invalid("serials", "Enter at least one serial number.")
	}
	if len(in.Serials) > MaxBatch {
		return nil, fault.Invalid("serials", "Register at most %d serial numbers at a time.", MaxBatch)
	}
	var ids []int64
	err := s.db.Update(func(tx *store.Tx) error {
		part, err := s.parts.Get(tx, in.PartID)
		if err != nil {
			return fault.Invalid("part_id", "Choose a part.")
		}
		if !part.Active {
			return fault.Invalid("part_id", "Part %s is not active.", part.Number)
		}
		if part.Tracking != TrackSerial {
			return fault.Invalid("part_id", "Part %s is tracked by lot. Receive a lot instead.", part.Number)
		}
		taken := map[string]bool{}
		for _, u := range s.units.List(tx, func(u Unit) bool { return u.PartID == part.ID }) {
			taken[strings.ToUpper(u.Serial)] = true
		}
		bom := s.requirements(tx, part.ID)
		for _, raw := range in.Serials {
			serial, err := checkSerial(part, raw)
			if err != nil {
				return err
			}
			key := strings.ToUpper(serial)
			if taken[key] {
				return fault.Invalid("serials", "Serial %s of part %s is already registered or listed twice.", serial, part.Number)
			}
			taken[key] = true
			u := Unit{Serial: serial, PartID: part.ID, Revision: part.Revision, WorkOrder: in.WorkOrder,
				Supplier: in.Supplier, SupplierLot: in.SupplierLot, BOM: bom, Status: StatusBuilding}
			if len(bom) == 0 {
				u.Status = StatusComplete
				u.BuiltAt = time.Now().UTC()
			}
			if err := s.units.Insert(tx, &u); err != nil {
				return err
			}
			if err := s.log.Add(tx, actor, "registered", "unit", u.ID, part.Number+" serial "+serial); err != nil {
				return err
			}
			ids = append(ids, u.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func checkSerial(part Part, raw string) (string, error) {
	prefix, serial := splitCode(raw)
	if prefix != "" && !same(prefix, part.Number) {
		return "", fault.Invalid("serials", "%s belongs to part %s, not %s.", raw, prefix, part.Number)
	}
	if serial == "" || strings.Contains(serial, "|") || utf8.RuneCountInString(serial) > 60 {
		return "", fault.Invalid("serials", "%q is not a usable serial number (1 to 60 characters, no | inside).", raw)
	}
	if part.SerialPattern != "" {
		re, err := regexp.Compile("^(?:" + part.SerialPattern + ")$")
		if err != nil {
			return "", fault.Invalid("part_id", "The serial pattern of part %s is not valid.", part.Number)
		}
		if !re.MatchString(serial) {
			return "", fault.Invalid("serials", "Serial %s does not match the pattern for part %s.", serial, part.Number)
		}
	}
	return serial, nil
}

// EditUnit changes descriptive fields. The serial number and part are fixed.
func (s *Service) EditUnit(actor string, id int64, workOrder, supplier, supplierLot string) error {
	return s.db.Update(func(tx *store.Tx) error {
		u, err := s.units.Get(tx, id)
		if err != nil {
			return err
		}
		detail := fmt.Sprintf("work order %q to %q, supplier %q to %q, supplier lot %q to %q",
			u.WorkOrder, workOrder, u.Supplier, supplier, u.SupplierLot, supplierLot)
		u.WorkOrder, u.Supplier, u.SupplierLot = workOrder, supplier, supplierLot
		if err := s.units.Update(tx, &u); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "unit", id, detail)
	})
}

// InstallInput is one scan at a build station.
type InstallInput struct {
	UnitID  int64
	Code    string
	Qty     float64 // zero = 1 for a serial, or what is still needed for a lot
	Station string
}

// InstallComponent fits a scanned component to a unit.
func (s *Service) InstallComponent(a Actor, in InstallInput) (string, error) {
	var text string
	err := s.db.Update(func(tx *store.Tx) error {
		link, t, err := s.install(tx, a, in, 0)
		if err != nil {
			return err
		}
		text = t
		return s.log.Add(tx, a.Name, "installed", "unit", link.ParentID, t)
	})
	return text, err
}

// install runs inside a transaction. It returns the link and a description.
func (s *Service) install(tx *store.Tx, a Actor, in InstallInput, replaces int64) (Install, string, error) {
	var none Install
	bad := func(format string, args ...any) (Install, string, error) {
		return none, "", fault.Invalid("code", format, args...)
	}
	g := s.load(tx)
	parent, ok := g.units[in.UnitID]
	if !ok {
		return none, "", store.ErrNotFound
	}
	if parent.Status == StatusScrapped {
		return bad("Unit %s is scrapped.", parent.Serial)
	}
	if len(parent.BOM) == 0 {
		return bad("Unit %s has no bill of material, so nothing can be fitted to it.", parent.Serial)
	}
	service := g.inService(parent.ID)
	if service && !a.Supervisor {
		return none, "", fault.Denied("Unit %s, or the unit it is fitted in, is no longer in its normal build. A quality lead must change its components.", parent.Serial)
	}
	wantPart, code := splitCode(in.Code)
	if code == "" {
		return bad("Scan a component serial or lot number.")
	}

	// Only parts on this unit's own BOM are candidates.
	required := map[int64]Requirement{}
	for _, r := range parent.BOM {
		if wantPart == "" || same(wantPart, g.parts[r.PartID].Number) {
			required[r.PartID] = r
		}
	}
	var children []Unit
	for _, u := range s.units.List(tx, func(u Unit) bool { return same(u.Serial, code) }) {
		if _, wanted := required[u.PartID]; wanted {
			children = append(children, u)
		}
	}
	var lots []Lot
	for _, l := range s.lots.List(tx, func(l Lot) bool { return same(l.Number, code) }) {
		if _, wanted := required[l.PartID]; wanted {
			lots = append(lots, l)
		}
	}
	switch len(children) + len(lots) {
	case 0:
		if u, found := s.units.First(tx, func(u Unit) bool { return same(u.Serial, code) }); found {
			return bad("%s is part %s, which is not on the bill of material of unit %s.", code, g.parts[u.PartID].Number, parent.Serial)
		}
		if l, found := s.lots.First(tx, func(l Lot) bool { return same(l.Number, code) }); found {
			return bad("Lot %s is part %s, which is not on the bill of material of unit %s.", code, g.parts[l.PartID].Number, parent.Serial)
		}
		return bad("%s is not a known serial or lot number. Register it first.", code)
	case 1:
	default:
		return bad("%s exists for more than one part. Enter it as PART|%s.", code, code)
	}

	link := Install{ParentID: parent.ID, Phase: PhaseBuild, Station: in.Station, InstalledBy: a.Name,
		InstalledAt: time.Now().UTC(), ReplacesID: replaces}
	if service {
		link.Phase = PhaseService
	}
	var part Part
	if len(children) == 1 {
		child := children[0]
		part = g.parts[child.PartID]
		if in.Qty != 0 && in.Qty != 1 {
			return none, "", fault.Invalid("qty", "A serial number is always quantity 1.")
		}
		if child.ID == parent.ID {
			return bad("A unit cannot contain itself.")
		}
		for _, id := range g.ancestors(parent.ID) {
			if id == child.ID {
				return bad("Unit %s already contains unit %s.", child.Serial, parent.Serial)
			}
		}
		if at, fitted := g.parentLink(child.ID); fitted {
			return bad("%s is already fitted in unit %s. Remove it there first.", child.Serial, g.units[at.ParentID].Serial)
		}
		switch child.Status {
		case StatusComplete:
		case StatusBuilding:
			return bad("%s is still being built. Complete it before fitting it.", child.Serial)
		case StatusHold:
			return bad("%s is on hold: %s", child.Serial, child.HoldReason)
		default:
			return bad("%s is %s and cannot be fitted.", child.Serial, child.Status)
		}
		if held := g.blockers(child.ID); len(held) > 0 {
			return bad("%s contains held material. %s", child.Serial, held[0])
		}
		if short := g.shortages(child.ID); len(short) > 0 {
			return bad("%s is missing %s.", child.Serial, short[0].Part.Number)
		}
		link.ChildID, link.Qty = child.ID, 1
	} else {
		lot := lots[0]
		part = g.parts[lot.PartID]
		if lot.OnHold {
			return bad("Lot %s is on hold: %s", lot.Number, lot.HoldReason)
		}
		if lot.Expired(time.Now()) {
			return bad("Lot %s has passed its expiry date.", lot.Number)
		}
		balance := g.lotBalance(lot)
		link.LotID, link.Qty = lot.ID, roundQty(in.Qty)
		if link.Qty == 0 {
			need := roundQty(required[part.ID].Qty - g.fittedQty(parent.ID, part.ID))
			link.Qty = min(need, max(balance, 0))
			if need > epsilon && link.Qty <= 0 {
				return bad("Lot %s has nothing left.", lot.Number)
			}
		}
		if link.Qty > balance+epsilon {
			return none, "", fault.Invalid("qty", "Lot %s has only %s left.", lot.Number, qtyText(balance))
		}
	}
	link.PartID = part.ID
	have, need := g.fittedQty(parent.ID, part.ID), required[part.ID].Qty
	if have+epsilon >= need {
		return bad("Unit %s already has all %s of part %s.", parent.Serial, qtyText(need), part.Number)
	}
	if link.Qty < 0 || have+link.Qty > need+epsilon {
		return none, "", fault.Invalid("qty", "Unit %s needs only %s more of part %s.", parent.Serial, qtyText(need-have), part.Number)
	}
	if err := s.installs.Insert(tx, &link); err != nil {
		return none, "", err
	}
	return link, qtyText(link.Qty) + " x " + part.Number + ", " + code, nil
}

// Removal describes taking a component out, and optionally what goes in.
type Removal struct {
	InstallID   int64
	Reason      string
	Note        string
	SentTo      string
	Replacement string // scanned code; empty = remove only
	Qty         float64
	Station     string
}

// RemoveComponent closes a link and, when a replacement is given, fits it in
// the same transaction so the unit is never recorded half-changed. It
// returns the parent unit ID.
func (s *Service) RemoveComponent(a Actor, r Removal) (int64, error) {
	var parentID int64
	err := s.db.Update(func(tx *store.Tx) error {
		link, err := s.installs.Get(tx, r.InstallID)
		if err != nil {
			return err
		}
		parentID = link.ParentID
		if !link.Fitted() {
			return fault.Invalid("", "This component was already removed.")
		}
		if !contains(RemoveReasons, r.Reason) {
			return fault.Invalid("reason", "Choose a reason.")
		}
		if r.Reason == "Other" && r.Note == "" {
			return fault.Invalid("note", "Describe the reason.")
		}
		g := s.load(tx)
		parent := g.units[link.ParentID]
		if g.inService(parent.ID) && !a.Supervisor {
			return fault.Denied("Unit %s, or the unit it is fitted in, is no longer in its normal build. A quality lead must change its components.", parent.Serial)
		}
		if parent.Status == StatusScrapped && r.Replacement != "" {
			return fault.Invalid("code", "Unit %s is scrapped. Components can be salvaged from it but not added.", parent.Serial)
		}
		part := g.parts[link.PartID]
		code := g.lots[link.LotID].Number
		if link.ChildID != 0 {
			code = g.units[link.ChildID].Serial
		}

		switch r.SentTo {
		case ToStock, ToScrap:
		case ToHold:
			if link.LotID != 0 {
				return fault.Invalid("sent_to", "Pieces from a lot cannot be held on their own. Return them to stock or scrap them, or hold the whole lot.")
			}
		default:
			return fault.Invalid("sent_to", "Choose where the component goes.")
		}
		link.RemovedAt, link.RemovedBy = time.Now().UTC(), a.Name
		link.Reason, link.Note, link.SentTo = r.Reason, r.Note, r.SentTo
		if err := s.installs.Update(tx, &link); err != nil {
			return err
		}
		if link.ChildID != 0 {
			child := g.units[link.ChildID]
			why := "Removed from " + parent.Serial + ": " + r.Reason
			switch {
			case r.SentTo == ToScrap:
				child.Status = StatusScrapped
				err = s.saveUnit(tx, a.Name, "scrapped", &child, why)
			case r.SentTo == ToHold && child.Status != StatusHold:
				child.HeldFrom, child.Status, child.HoldReason = child.Status, StatusHold, why
				err = s.saveUnit(tx, a.Name, "held", &child, why)
			default:
				err = s.log.Add(tx, a.Name, "removed", "unit", child.ID, why)
			}
			if err != nil {
				return err
			}
		}
		detail := qtyText(link.Qty) + " x " + part.Number + ", " + code + ", to " + r.SentTo + ": " + r.Reason
		if r.Note != "" {
			detail += ". " + r.Note
		}
		if err := s.log.Add(tx, a.Name, "removed component", "unit", parent.ID, detail); err != nil {
			return err
		}
		if r.Replacement == "" {
			return nil
		}
		fitted, text, err := s.install(tx, a, InstallInput{UnitID: parent.ID, Code: r.Replacement, Qty: r.Qty, Station: r.Station}, link.ID)
		if err != nil {
			return err
		}
		if fitted.PartID != link.PartID {
			return fault.Invalid("code", "The replacement must be the same part, %s.", part.Number)
		}
		return s.log.Add(tx, a.Name, "fitted replacement", "unit", parent.ID, text+" in place of "+code)
	})
	return parentID, err
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// saveUnit stores a unit and records the change.
func (s *Service) saveUnit(tx *store.Tx, actor, action string, u *Unit, detail string) error {
	if err := s.units.Update(tx, u); err != nil {
		return err
	}
	return s.log.Add(tx, actor, action, "unit", u.ID, detail)
}

// change runs one state change on one unit in its own transaction.
func (s *Service) change(id int64, fn func(tx *store.Tx, g *graph, u *Unit) error) error {
	return s.db.Update(func(tx *store.Tx) error {
		g := s.load(tx)
		u, ok := g.units[id]
		if !ok {
			return store.ErrNotFound
		}
		return fn(tx, g, &u)
	})
}

// CompleteUnit closes the build and fixes the as-built record.
func (s *Service) CompleteUnit(a Actor, id int64) error {
	return s.change(id, func(tx *store.Tx, g *graph, u *Unit) error {
		if u.Status != StatusBuilding {
			return fault.Invalid("", "Only a unit in building can be completed. This one is %s.", u.Status)
		}
		if err := ready(g, u); err != nil {
			return err
		}
		u.Status, u.BuiltAt = StatusComplete, time.Now().UTC()
		return s.saveUnit(tx, a.Name, "completed", u, "All components fitted")
	})
}

// ready checks completeness and held material at every level.
func ready(g *graph, u *Unit) error {
	if short := g.shortages(u.ID); len(short) > 0 {
		first := short[0]
		return fault.Invalid("", "Unit %s is not complete. %s needs %s more of part %s (%d open lines in total).",
			u.Serial, first.Unit.Serial, qtyText(first.Missing), first.Part.Number, len(short))
	}
	if held := g.blockers(u.ID); len(held) > 0 {
		return fault.Invalid("", "Unit %s contains held material. %s", u.Serial, held[0])
	}
	return nil
}

// HoldUnit stops a unit. Anyone who finds a problem may do this.
func (s *Service) HoldUnit(a Actor, id int64, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fault.Invalid("reason", "Enter a reason for the hold.")
	}
	return s.change(id, func(tx *store.Tx, _ *graph, u *Unit) error {
		return s.hold(tx, a.Name, u, reason)
	})
}

func (s *Service) hold(tx *store.Tx, actor string, u *Unit, reason string) error {
	if u.Status != StatusBuilding && u.Status != StatusComplete {
		return fault.Invalid("", "A unit that is %s cannot be placed on hold.", u.Status)
	}
	u.HeldFrom, u.Status, u.HoldReason = u.Status, StatusHold, reason
	return s.saveUnit(tx, actor, "held", u, reason)
}

// ReleaseUnit ends a hold and returns the unit to its earlier state.
func (s *Service) ReleaseUnit(a Actor, id int64, reason string) error {
	if !a.Supervisor {
		return fault.Denied("Only a quality lead can release a unit.")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fault.Invalid("reason", "Enter why the unit may be released.")
	}
	return s.change(id, func(tx *store.Tx, _ *graph, u *Unit) error {
		if u.Status != StatusHold {
			return fault.Invalid("", "Unit %s is not on hold.", u.Serial)
		}
		u.Status, u.HeldFrom, u.HoldReason = u.HeldFrom, "", ""
		return s.saveUnit(tx, a.Name, "released", u, reason)
	})
}

// ShipUnit sends a finished unit to a customer.
func (s *Service) ShipUnit(a Actor, id int64, customer, reference string) error {
	return s.change(id, func(tx *store.Tx, g *graph, u *Unit) error {
		if !g.parts[u.PartID].Finished {
			return fault.Invalid("", "Part %s is not marked as a finished product.", g.parts[u.PartID].Number)
		}
		if u.Status != StatusComplete {
			return fault.Invalid("", "Only a complete unit can be shipped. This one is %s.", u.Status)
		}
		if link, fitted := g.parentLink(u.ID); fitted {
			return fault.Invalid("", "Unit %s is fitted in unit %s.", u.Serial, g.units[link.ParentID].Serial)
		}
		if err := ready(g, u); err != nil {
			return err
		}
		u.Status, u.ShippedAt, u.Customer, u.ShipRef = StatusShipped, time.Now().UTC(), customer, reference
		detail := "To " + customer
		if reference != "" {
			detail += ", reference " + reference
		}
		return s.saveUnit(tx, a.Name, "shipped", u, detail)
	})
}

// ReturnUnit takes a shipped unit back. It starts on hold until inspected.
func (s *Service) ReturnUnit(a Actor, id int64, reason string) error {
	if !a.Supervisor {
		return fault.Denied("Only a quality lead can receive a returned unit.")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fault.Invalid("reason", "Enter why the unit came back.")
	}
	return s.change(id, func(tx *store.Tx, _ *graph, u *Unit) error {
		if u.Status != StatusShipped {
			return fault.Invalid("", "Unit %s has not been shipped.", u.Serial)
		}
		u.Status, u.HeldFrom, u.HoldReason = StatusHold, StatusComplete, "Returned: "+reason
		return s.saveUnit(tx, a.Name, "returned", u, "From "+u.Customer+": "+reason)
	})
}

// ScrapUnit ends the life of a unit. Good components inside can still be
// removed afterwards by a quality lead.
func (s *Service) ScrapUnit(a Actor, id int64, reason string) error {
	if !a.Supervisor {
		return fault.Denied("Only a quality lead can scrap a unit.")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fault.Invalid("reason", "Enter why the unit is scrapped.")
	}
	return s.change(id, func(tx *store.Tx, g *graph, u *Unit) error {
		if u.Status == StatusShipped || u.Status == StatusScrapped {
			return fault.Invalid("", "A unit that is %s cannot be scrapped.", u.Status)
		}
		if link, fitted := g.parentLink(u.ID); fitted {
			return fault.Invalid("", "Unit %s is fitted in unit %s. Remove it there first.", u.Serial, g.units[link.ParentID].Serial)
		}
		u.Status, u.HeldFrom, u.HoldReason = StatusScrapped, "", ""
		return s.saveUnit(tx, a.Name, "scrapped", u, reason)
	})
}

// RefreshBOM replaces the BOM copy of a unit in building with the current one.
func (s *Service) RefreshBOM(a Actor, id int64) error {
	if !a.Supervisor {
		return fault.Denied("Only a quality lead can change what a unit is built to.")
	}
	return s.change(id, func(tx *store.Tx, g *graph, u *Unit) error {
		if u.Status != StatusBuilding {
			return fault.Invalid("", "Only a unit in building can move to the current bill of material.")
		}
		next := s.requirements(tx, u.PartID)
		if len(next) == 0 {
			return fault.Invalid("", "The part has no bill of material now.")
		}
		allowed := map[int64]float64{}
		for _, r := range next {
			allowed[r.PartID] = r.Qty
		}
		for _, i := range g.down[u.ID] {
			if i.Fitted() && g.fittedQty(u.ID, i.PartID) > allowed[i.PartID]+epsilon {
				return fault.Invalid("", "More of part %s is fitted than the current bill of material allows. Remove it first.", g.parts[i.PartID].Number)
			}
		}
		u.BOM, u.Revision = next, g.parts[u.PartID].Revision
		return s.saveUnit(tx, a.Name, "moved to current BOM", u, "Revision "+u.Revision)
	})
}
