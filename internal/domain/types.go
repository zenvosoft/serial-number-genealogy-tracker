// Package domain holds the genealogy records and the rules that protect them.
package domain

import (
	"math"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/store"
)

// How a part is identified on the floor.
const (
	TrackSerial = "serial" // every piece has its own serial number
	TrackLot    = "lot"    // pieces are known only by the lot they came from
)

// Unit states.
//
//	building -> complete -> shipped -> (returned) hold
//	building, complete <-> hold
//	building, complete, hold -> scrapped
const (
	StatusBuilding = "building"
	StatusComplete = "complete"
	StatusHold     = "hold"
	StatusShipped  = "shipped"
	StatusScrapped = "scrapped"
)

// When a component was installed relative to the first build.
const (
	PhaseBuild   = "build"
	PhaseService = "service"
)

// What happens to a component that is taken out.
const (
	ToStock = "stock"
	ToHold  = "hold"
	ToScrap = "scrap"
)

// ReasonScanError marks a correction. It is not counted as a replacement.
const ReasonScanError = "Scan error"

// RemoveReasons lists the accepted removal reasons.
var RemoveReasons = []string{ReasonScanError, "Failed test", "Damaged", "Wrong part", "Supplier recall", "Field failure", "Upgrade", "Other"}

// Part is an item number.
type Part struct {
	store.Meta
	Number        string `json:"number"`
	Name          string `json:"name"`
	Revision      string `json:"revision"`
	Tracking      string `json:"tracking"`
	Finished      bool   `json:"finished"`       // may be shipped to a customer
	SerialPattern string `json:"serial_pattern"` // optional regular expression
	Active        bool   `json:"active"`
}

// Label is the number and name together.
func (p Part) Label() string { return p.Number + " " + p.Name }

// BomLine says that one parent part contains Qty of a component part.
type BomLine struct {
	store.Meta
	ParentID   int64   `json:"parent_id"`
	PartID     int64   `json:"part_id"`
	Qty        float64 `json:"qty"`
	References string  `json:"references"`
}

// Requirement is a BOM line copied to a unit when it is registered, so that a
// later BOM change does not alter what older units were built to.
type Requirement struct {
	PartID     int64   `json:"part_id"`
	Qty        float64 `json:"qty"`
	References string  `json:"references"`
}

// Unit is one serialised piece: a finished unit, a subassembly or a component.
type Unit struct {
	store.Meta
	Serial      string        `json:"serial"`
	PartID      int64         `json:"part_id"`
	Revision    string        `json:"revision"`
	WorkOrder   string        `json:"work_order"`
	Supplier    string        `json:"supplier"`
	SupplierLot string        `json:"supplier_lot"`
	BOM         []Requirement `json:"bom"` // replaced whole, never edited in place
	Status      string        `json:"status"`
	HeldFrom    string        `json:"held_from"`
	HoldReason  string        `json:"hold_reason"`
	BuiltAt     time.Time     `json:"built_at"`
	ShippedAt   time.Time     `json:"shipped_at"`
	Customer    string        `json:"customer"`
	ShipRef     string        `json:"ship_ref"`
}

// Lot is a received or produced batch of a lot-tracked part.
type Lot struct {
	store.Meta
	Number      string    `json:"number"`
	PartID      int64     `json:"part_id"`
	Supplier    string    `json:"supplier"`
	SupplierLot string    `json:"supplier_lot"`
	Received    float64   `json:"received"`
	ReceivedAt  time.Time `json:"received_at"`
	ExpiresAt   time.Time `json:"expires_at"` // last usable day; zero = none
	OnHold      bool      `json:"on_hold"`
	HoldReason  string    `json:"hold_reason"`
}

// Expired reports whether the last usable day has passed.
func (l Lot) Expired(now time.Time) bool {
	return !l.ExpiresAt.IsZero() && !now.Before(l.ExpiresAt.Local().AddDate(0, 0, 1))
}

// Install is one component link. Exactly one of ChildID and LotID is set.
// Removing a component closes the link; links are never deleted.
type Install struct {
	store.Meta
	ParentID    int64     `json:"parent_id"`
	PartID      int64     `json:"part_id"`
	ChildID     int64     `json:"child_id"`
	LotID       int64     `json:"lot_id"`
	Qty         float64   `json:"qty"`
	Phase       string    `json:"phase"`
	Station     string    `json:"station"`
	InstalledBy string    `json:"installed_by"`
	InstalledAt time.Time `json:"installed_at"`
	ReplacesID  int64     `json:"replaces_id"`
	RemovedBy   string    `json:"removed_by"`
	RemovedAt   time.Time `json:"removed_at"`
	Reason      string    `json:"reason"`
	Note        string    `json:"note"`
	SentTo      string    `json:"sent_to"`
}

// Fitted reports whether the component is still in place.
func (i Install) Fitted() bool { return i.RemovedAt.IsZero() }

// fittedAt reports whether the component was in place at a moment. A zero
// time means now.
func (i Install) fittedAt(at time.Time) bool {
	if at.IsZero() {
		return i.Fitted()
	}
	return !i.InstalledAt.After(at) && (i.RemovedAt.IsZero() || i.RemovedAt.After(at))
}

// Actor is the person or machine doing something.
type Actor struct {
	Name       string
	Supervisor bool
}

const epsilon = 1e-6

func roundQty(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func qtyText(v float64) string { return strconv.FormatFloat(roundQty(v), 'f', -1, 64) }

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

// splitCode reads a scan. Labels may hold "PART|SERIAL" to avoid confusion
// when two parts use the same serial number.
func splitCode(code string) (partNumber, rest string) {
	code = strings.TrimSpace(code)
	if before, after, found := strings.Cut(code, "|"); found {
		return strings.TrimSpace(before), strings.TrimSpace(after)
	}
	return "", code
}
