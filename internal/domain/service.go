package domain

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/audit"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/fault"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/store"
)

// Service is the entry point to all genealogy operations.
type Service struct {
	db       *store.DB
	log      *audit.Log
	parts    *store.Table[Part, *Part]
	bom      *store.Table[BomLine, *BomLine]
	units    *store.Table[Unit, *Unit]
	lots     *store.Table[Lot, *Lot]
	installs *store.Table[Install, *Install]
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db:       db,
		log:      log,
		parts:    store.NewTable[Part](db, "parts"),
		bom:      store.NewTable[BomLine](db, "bom_lines"),
		units:    store.NewTable[Unit](db, "units"),
		lots:     store.NewTable[Lot](db, "lots"),
		installs: store.NewTable[Install](db, "installs"),
	}
}

// SavePart adds a part when p.ID is zero and changes it otherwise.
func (s *Service) SavePart(actor string, p Part) (int64, error) {
	if strings.Contains(p.Number, "|") {
		return 0, fault.Invalid("number", "The part number must not contain the | character.")
	}
	if p.Tracking != TrackSerial && p.Tracking != TrackLot {
		return 0, fault.Invalid("tracking", "Choose how the part is tracked.")
	}
	if p.Finished && p.Tracking != TrackSerial {
		return 0, fault.Invalid("finished", "Only a serialised part can be shipped as a finished unit.")
	}
	if p.SerialPattern != "" {
		if _, err := regexp.Compile(p.SerialPattern); err != nil {
			return 0, fault.Invalid("serial_pattern", "The serial pattern is not a valid regular expression.")
		}
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.parts.First(tx, func(x Part) bool { return x.ID != p.ID && same(x.Number, p.Number) }); dup {
			return fault.Invalid("number", "Part %s already exists.", p.Number)
		}
		if p.ID == 0 {
			p.Active = true
			if err := s.parts.Insert(tx, &p); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "created", "part", p.ID, p.Label())
		}
		old, err := s.parts.Get(tx, p.ID)
		if err != nil {
			return err
		}
		if old.Tracking != p.Tracking {
			used := s.units.Count(tx, func(u Unit) bool { return u.PartID == p.ID }) +
				s.lots.Count(tx, func(l Lot) bool { return l.PartID == p.ID }) +
				s.bom.Count(tx, func(b BomLine) bool { return b.ParentID == p.ID })
			if used > 0 {
				return fault.Invalid("tracking", "Tracking cannot change once the part has units, lots or a bill of material.")
			}
		}
		p.Meta = old.Meta
		if err := s.parts.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "part", p.ID, p.Label()+" rev "+p.Revision)
	})
	return p.ID, err
}

// AddBomLine adds a component to a part.
func (s *Service) AddBomLine(actor string, line BomLine) error {
	return s.db.Update(func(tx *store.Tx) error {
		parent, err := s.parts.Get(tx, line.ParentID)
		if err != nil {
			return err
		}
		child, err := s.parts.Get(tx, line.PartID)
		if err != nil {
			return fault.Invalid("part_id", "Choose a component part.")
		}
		if parent.Tracking != TrackSerial {
			return fault.Invalid("", "Only a serialised part can have a bill of material here.")
		}
		if !child.Active {
			return fault.Invalid("part_id", "Part %s is not active.", child.Number)
		}
		if line.Qty <= 0 {
			return fault.Invalid("qty", "Quantity must be more than zero.")
		}
		if child.Tracking == TrackSerial && line.Qty != math.Trunc(line.Qty) {
			return fault.Invalid("qty", "Part %s is serialised, so the quantity must be a whole number.", child.Number)
		}
		if _, dup := s.bom.First(tx, func(b BomLine) bool { return b.ParentID == line.ParentID && b.PartID == line.PartID }); dup {
			return fault.Invalid("part_id", "Part %s is already on this bill of material. Remove the line and add it with the new quantity.", child.Number)
		}
		if line.PartID == line.ParentID || s.partContains(tx, line.PartID, line.ParentID) {
			return fault.Invalid("part_id", "Part %s already contains %s. A part cannot contain itself.", child.Number, parent.Number)
		}
		line.Qty = roundQty(line.Qty)
		if err := s.bom.Insert(tx, &line); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added BOM line", "part", parent.ID, qtyText(line.Qty)+" x "+child.Number)
	})
}

// partContains walks the bills of material looking for target below start.
func (s *Service) partContains(tx *store.Tx, start, target int64) bool {
	children := map[int64][]int64{}
	for _, b := range s.bom.List(tx, nil) {
		children[b.ParentID] = append(children[b.ParentID], b.PartID)
	}
	seen := map[int64]bool{}
	stack := []int64{start}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, child := range children[id] {
			if child == target {
				return true
			}
			stack = append(stack, child)
		}
	}
	return false
}

// RemoveBomLine deletes a BOM line and returns the parent part ID. Units that
// are already registered keep the BOM they were registered with.
func (s *Service) RemoveBomLine(actor string, id int64) (int64, error) {
	var parentID int64
	err := s.db.Update(func(tx *store.Tx) error {
		line, err := s.bom.Get(tx, id)
		if err != nil {
			return err
		}
		parentID = line.ParentID
		child, err := s.parts.Get(tx, line.PartID)
		if err != nil {
			return err
		}
		if err := s.bom.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed BOM line", "part", parentID, qtyText(line.Qty)+" x "+child.Number)
	})
	return parentID, err
}

// requirements copies the current BOM of a part.
func (s *Service) requirements(tx *store.Tx, partID int64) []Requirement {
	var out []Requirement
	for _, b := range s.bom.List(tx, func(b BomLine) bool { return b.ParentID == partID }) {
		out = append(out, Requirement{PartID: b.PartID, Qty: b.Qty, References: b.References})
	}
	return out
}

// SaveLot adds a lot when l.ID is zero and changes it otherwise. The hold
// state is changed only through SetLotHold.
func (s *Service) SaveLot(actor string, l Lot) (int64, error) {
	if strings.Contains(l.Number, "|") {
		return 0, fault.Invalid("number", "The lot number must not contain the | character.")
	}
	l.Received = roundQty(l.Received)
	if l.Received <= 0 {
		return 0, fault.Invalid("received", "Received quantity must be more than zero.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if l.ID != 0 {
			old, err := s.lots.Get(tx, l.ID)
			if err != nil {
				return err
			}
			l.Meta, l.PartID, l.OnHold, l.HoldReason = old.Meta, old.PartID, old.OnHold, old.HoldReason
			if used := s.lotUsed(tx, l.ID); l.Received+epsilon < used {
				return fault.Invalid("received", "%s have already been used from this lot.", qtyText(used))
			}
		}
		part, err := s.parts.Get(tx, l.PartID)
		if err != nil {
			return fault.Invalid("part_id", "Choose a part.")
		}
		if part.Tracking != TrackLot {
			return fault.Invalid("part_id", "Part %s is tracked by serial number, not by lot.", part.Number)
		}
		if l.ID == 0 && !part.Active {
			return fault.Invalid("part_id", "Part %s is not active.", part.Number)
		}
		if _, dup := s.lots.First(tx, func(x Lot) bool { return x.ID != l.ID && x.PartID == l.PartID && same(x.Number, l.Number) }); dup {
			return fault.Invalid("number", "Lot %s of part %s already exists.", l.Number, part.Number)
		}
		action := "changed"
		if l.ID == 0 {
			action = "received"
			err = s.lots.Insert(tx, &l)
		} else {
			err = s.lots.Update(tx, &l)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "lot", l.ID, l.Number+" of "+part.Number+", quantity "+qtyText(l.Received))
	})
	return l.ID, err
}

// lotUsed is the quantity no longer in stock: fitted now, or scrapped after
// removal. Quantity returned to stock is available again.
func (s *Service) lotUsed(tx *store.Tx, lotID int64) float64 {
	total := 0.0
	for _, i := range s.installs.List(tx, func(i Install) bool { return i.LotID == lotID }) {
		if consumes(i) {
			total += i.Qty
		}
	}
	return roundQty(total)
}

func consumes(i Install) bool { return i.Fitted() || i.SentTo == ToScrap }

// SetLotHold places a lot on hold or releases it.
func (s *Service) SetLotHold(a Actor, id int64, hold bool, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fault.Invalid("reason", "Enter a reason.")
	}
	if !hold && !a.Supervisor {
		return fault.Denied("Only a quality lead can release a lot.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		if l.OnHold == hold {
			return fault.Invalid("", "The lot is already in that state.")
		}
		l.OnHold = hold
		action := "released"
		l.HoldReason = ""
		if hold {
			action = "held"
			l.HoldReason = reason
		}
		if err := s.lots.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, a.Name, action, "lot", l.ID, l.Number+": "+reason)
	})
}

// Parts lists parts matching a search, ordered by number.
func (s *Service) Parts(search string, activeOnly bool) ([]Part, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	var out []Part
	err := s.db.View(func(tx *store.Tx) error {
		out = s.parts.List(tx, func(p Part) bool {
			return (!activeOnly || p.Active) && strings.Contains(strings.ToLower(p.Label()), search)
		})
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, err
}

// Part returns one part.
func (s *Service) Part(id int64) (Part, error) {
	var p Part
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		p, err = s.parts.Get(tx, id)
		return err
	})
	return p, err
}

// BomRow is a BOM line with its component.
type BomRow struct {
	Line BomLine
	Part Part
}

// PartView is everything shown on a part page.
type PartView struct {
	Part    Part
	Lines   []BomRow
	UsedOn  []BomRow // Part is the parent here
	Units   int
	Lots    int
	History []audit.Entry
}

// PartDetail loads a part page.
func (s *Service) PartDetail(id int64) (PartView, error) {
	var v PartView
	err := s.db.View(func(tx *store.Tx) error {
		p, err := s.parts.Get(tx, id)
		if err != nil {
			return err
		}
		v.Part = p
		for _, b := range s.bom.List(tx, func(b BomLine) bool { return b.ParentID == id || b.PartID == id }) {
			other := b.PartID
			if b.PartID == id {
				other = b.ParentID
			}
			op, err := s.parts.Get(tx, other)
			if err != nil {
				return err
			}
			if b.ParentID == id {
				v.Lines = append(v.Lines, BomRow{b, op})
			} else {
				v.UsedOn = append(v.UsedOn, BomRow{b, op})
			}
		}
		v.Units = s.units.Count(tx, func(u Unit) bool { return u.PartID == id })
		v.Lots = s.lots.Count(tx, func(l Lot) bool { return l.PartID == id })
		v.History = s.log.For(tx, "part", id)
		return nil
	})
	return v, err
}

// LotRow is a lot in a list.
type LotRow struct {
	Lot     Lot
	Part    Part
	Balance float64
	Expired bool
}

// Lots lists lots, newest first. state is "", "hold", "expired" or "stock".
func (s *Service) Lots(search, state string) ([]LotRow, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	now := time.Now()
	var out []LotRow
	err := s.db.View(func(tx *store.Tx) error {
		g := s.load(tx)
		for _, l := range s.lots.List(tx, nil) {
			row := LotRow{Lot: l, Part: g.parts[l.PartID], Balance: g.lotBalance(l), Expired: l.Expired(now)}
			text := strings.ToLower(l.Number + " " + l.Supplier + " " + l.SupplierLot + " " + row.Part.Label())
			if !strings.Contains(text, search) {
				continue
			}
			switch state {
			case "hold":
				if !l.OnHold {
					continue
				}
			case "expired":
				if !row.Expired {
					continue
				}
			case "stock":
				if row.Balance <= epsilon {
					continue
				}
			}
			out = append(out, row)
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Lot.ID > out[j].Lot.ID })
	return out, err
}

// LotView is everything shown on a lot page.
type LotView struct {
	LotRow
	Used    []UpRow
	History []audit.Entry
}

// LotDetail loads a lot page with every unit that holds or held the lot.
func (s *Service) LotDetail(id int64) (LotView, error) {
	var v LotView
	err := s.db.View(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		g := s.load(tx)
		v.LotRow = LotRow{Lot: l, Part: g.parts[l.PartID], Balance: g.lotBalance(l), Expired: l.Expired(time.Now())}
		v.Used = g.whereUsed(g.lotUse[id])
		v.History = s.log.For(tx, "lot", id)
		return nil
	})
	return v, err
}
