package handlers

import (
	"fmt"
	"strconv"
	"strings"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/domain"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/web"
)

var statusOptions = []web.Option{
	{Value: domain.StatusBuilding, Label: "Building"},
	{Value: domain.StatusComplete, Label: "Complete"},
	{Value: domain.StatusHold, Label: "On hold"},
	{Value: domain.StatusShipped, Label: "Shipped"},
	{Value: domain.StatusScrapped, Label: "Scrapped"},
}

func unitFilter(c *web.Ctx) domain.UnitFilter {
	partID, _ := strconv.ParseInt(c.Query("part"), 10, 64) // a bad value means no filter
	return domain.UnitFilter{Search: c.Query("q"), Status: c.Query("status"), PartID: partID, Loose: c.Query("loose") == "on"}
}

func (h *handler) unitList(c *web.Ctx) error {
	filter := unitFilter(c)
	units, err := h.svc.Units(filter)
	if err != nil {
		return err
	}
	parts, err := h.svc.Parts("", false)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, units, 25)
	return c.Render("units", "Units", struct {
		Filter   domain.UnitFilter
		Part     string
		Units    []domain.UnitRow
		Pager    web.Pager
		Statuses []web.Option
		Parts    []web.Option
		Export   string
	}{filter, web.IDString(filter.PartID), items, pager, statusOptions,
		partOptions(parts, func(p domain.Part) bool { return p.Tracking == domain.TrackSerial }),
		"/units.csv?" + c.R.URL.Query().Encode()})
}

func (h *handler) unitCSV(c *web.Ctx) error {
	units, err := h.svc.Units(unitFilter(c))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(units))
	for _, u := range units {
		rows = append(rows, []string{u.Unit.Serial, u.Part.Number, u.Part.Name, u.Unit.Revision, u.Unit.Status, u.Parent.Serial,
			strconv.Itoa(u.Missing), u.Unit.WorkOrder, u.Unit.Supplier, u.Unit.SupplierLot, web.FormatDateTime(u.Unit.BuiltAt),
			web.FormatDateTime(u.Unit.ShippedAt), u.Unit.Customer, u.Unit.ShipRef})
	}
	return c.CSV("units.csv", []string{"Serial", "Part", "Name", "Revision", "Status", "Fitted in", "Open BOM lines", "Work order", "Supplier",
		"Supplier lot", "Completed at", "Shipped at", "Customer", "Shipping reference"}, rows)
}

type unitNewData struct {
	F     *web.Form
	Parts []web.Option
}

func (h *handler) unitNewData(f *web.Form) (unitNewData, error) {
	parts, err := h.svc.Parts("", true)
	if err != nil {
		return unitNewData{}, err
	}
	return unitNewData{F: f, Parts: partOptions(parts, func(p domain.Part) bool { return p.Tracking == domain.TrackSerial })}, nil
}

func (h *handler) unitNew(c *web.Ctx) error {
	d, err := h.unitNewData(web.NewForm(map[string]string{"part_id": c.Query("part")}))
	if err != nil {
		return err
	}
	return c.Render("unit_new", "Register serial numbers", d)
}

func (h *handler) unitRegister(c *web.Ctx) error {
	f := c.Form()
	in := domain.NewUnits{
		PartID:      f.ID("part_id", "Part", true),
		WorkOrder:   f.Text("work_order", "Work order", 60, false),
		Supplier:    f.Text("supplier", "Supplier", 100, false),
		SupplierLot: f.Text("supplier_lot", "Supplier lot", 60, false),
	}
	for _, line := range strings.Split(f.Text("serials", "Serial numbers", 40000, true), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			in.Serials = append(in.Serials, line)
		}
	}
	if f.OK() {
		ids, err := h.svc.RegisterUnits(c.Actor(), in)
		if err == nil {
			if len(ids) == 1 {
				return c.Redirect(unitPath(ids[0]), "ok", "Serial number registered.")
			}
			return c.Redirect("/units?part="+web.IDString(in.PartID), "ok", fmt.Sprintf("%d serial numbers registered.", len(ids)))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.unitNewData(f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("unit_new", "Register serial numbers", d)
}

// unitDetail loads the unit named in the path.
func (h *handler) unitDetail(c *web.Ctx, asBuilt bool) (domain.UnitView, error) {
	id, err := c.PathID()
	if err != nil {
		return domain.UnitView{}, err
	}
	return h.svc.UnitDetail(id, asBuilt)
}

func (h *handler) unitShow(c *web.Ctx) error {
	asBuilt := c.Query("view") == "built"
	v, err := h.unitDetail(c, asBuilt)
	if err != nil {
		return err
	}
	return c.Render("unit", "Unit "+v.Unit.Serial, struct {
		domain.UnitView
		AsBuilt bool
	}{v, asBuilt})
}

func (h *handler) unitTreeCSV(c *web.Ctx) error {
	v, err := h.unitDetail(c, c.Query("view") == "built")
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(v.Tree))
	for _, r := range v.Tree {
		rows = append(rows, []string{strconv.Itoa(r.Depth), r.Kind, r.Code, r.Part.Number, r.Part.Name, web.FormatFloat(r.Qty), r.Supplier,
			r.SupplierLot, r.Status, r.Link.Phase, r.Link.InstalledBy, web.FormatDateTime(r.Link.InstalledAt)})
	}
	return c.CSV("genealogy-"+web.IDString(v.Unit.ID)+".csv", []string{"Level", "Kind", "Serial or lot", "Part", "Name", "Quantity", "Supplier", "Supplier lot",
		"Status", "Phase", "Installed by", "Installed at"}, rows)
}

type unitEditData struct {
	F    *web.Form
	Unit domain.Unit
	Part domain.Part
}

func (h *handler) unitEdit(c *web.Ctx) error {
	v, err := h.unitDetail(c, false)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"work_order": v.Unit.WorkOrder, "supplier": v.Unit.Supplier, "supplier_lot": v.Unit.SupplierLot})
	return c.Render("unit_edit", "Edit unit", unitEditData{f, v.Unit, v.Part})
}

func (h *handler) unitSave(c *web.Ctx) error {
	v, err := h.unitDetail(c, false)
	if err != nil {
		return err
	}
	f := c.Form()
	workOrder := f.Text("work_order", "Work order", 60, false)
	supplier := f.Text("supplier", "Supplier", 100, false)
	supplierLot := f.Text("supplier_lot", "Supplier lot", 60, false)
	if f.OK() {
		err := h.svc.EditUnit(c.Actor(), v.Unit.ID, workOrder, supplier, supplierLot)
		if err == nil {
			return c.Redirect(unitPath(v.Unit.ID), "ok", "Unit saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("unit_edit", "Edit unit", unitEditData{f, v.Unit, v.Part})
}

type buildData struct {
	domain.UnitView
	F *web.Form
}

func (h *handler) build(c *web.Ctx) error {
	v, err := h.unitDetail(c, false)
	if err != nil {
		return err
	}
	return c.Render("build", "Build "+v.Unit.Serial, buildData{v, web.NewForm(map[string]string{"station": c.Query("station")})})
}

// install handles one scan. The page comes back ready for the next scan.
func (h *handler) install(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	in := domain.InstallInput{
		UnitID:  id,
		Code:    f.Text("code", "Component code", 120, true),
		Qty:     f.Float("qty", "Quantity", 0, 1e9, false),
		Station: f.Text("station", "Station", 40, false),
	}
	if f.OK() {
		text, err := h.svc.InstallComponent(actor(c), in)
		if err == nil {
			// Carry the station to the next scan. Escaped by the URL encoder.
			return c.Redirect(buildPath(id, in.Station), "ok", "Installed "+text+".")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	v, err := h.unitDetail(c, false)
	if err != nil {
		return err
	}
	f.Values.Del("code") // leave the box empty so the next scan is not appended to this one
	return c.RenderInvalid("build", "Build "+v.Unit.Serial, buildData{v, f})
}

func (h *handler) complete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.CompleteUnit(actor(c), id); err != nil {
		return err
	}
	return c.Redirect(unitPath(id), "ok", "Unit completed. The as-built record is fixed.")
}

// withReason runs a state change that needs a typed reason.
func (h *handler) withReason(c *web.Ctx, do func(a domain.Actor, id int64, reason string) error, message string) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	if !f.OK() {
		return formFault(f)
	}
	if err := do(actor(c), id, reason); err != nil {
		return err
	}
	return c.Redirect(unitPath(id), "ok", message)
}

func (h *handler) hold(c *web.Ctx) error {
	return h.withReason(c, h.svc.HoldUnit, "Unit placed on hold.")
}

func (h *handler) release(c *web.Ctx) error {
	return h.withReason(c, h.svc.ReleaseUnit, "Unit released.")
}

func (h *handler) returned(c *web.Ctx) error {
	return h.withReason(c, h.svc.ReturnUnit, "Return recorded. The unit is on hold until it is inspected.")
}

func (h *handler) scrap(c *web.Ctx) error {
	return h.withReason(c, h.svc.ScrapUnit, "Unit scrapped.")
}

func (h *handler) refreshBOM(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.RefreshBOM(actor(c), id); err != nil {
		return err
	}
	return c.Redirect(unitPath(id), "ok", "The unit now follows the current bill of material.")
}

func (h *handler) shipForm(c *web.Ctx) error {
	v, err := h.unitDetail(c, false)
	if err != nil {
		return err
	}
	return c.Render("ship", "Ship "+v.Unit.Serial, buildData{v, web.NewForm(nil)})
}

func (h *handler) ship(c *web.Ctx) error {
	v, err := h.unitDetail(c, false)
	if err != nil {
		return err
	}
	f := c.Form()
	customer := f.Text("customer", "Customer", 100, true)
	reference := f.Text("reference", "Shipping reference", 60, false)
	if f.OK() {
		err := h.svc.ShipUnit(actor(c), v.Unit.ID, customer, reference)
		if err == nil {
			return c.Redirect(unitPath(v.Unit.ID), "ok", "Unit shipped.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("ship", "Ship "+v.Unit.Serial, buildData{v, f})
}

type removeData struct {
	F       *web.Form
	Row     domain.LinkRow
	Parent  domain.Unit
	Reasons []web.Option
	SendTo  []web.Option
}

func (h *handler) removeData(c *web.Ctx, f *web.Form) (removeData, error) {
	id, err := c.PathID()
	if err != nil {
		return removeData{}, err
	}
	row, parent, err := h.svc.LinkDetail(id)
	if err != nil {
		return removeData{}, err
	}
	send := []web.Option{{Value: domain.ToStock, Label: "Back to stock, good"}, {Value: domain.ToScrap, Label: "Scrap"}}
	if row.Link.ChildID != 0 {
		send = append(send, web.Option{Value: domain.ToHold, Label: "Hold for analysis"})
	}
	return removeData{F: f, Row: row, Parent: parent, Reasons: options(domain.RemoveReasons...), SendTo: send}, nil
}

func (h *handler) removeForm(c *web.Ctx) error {
	d, err := h.removeData(c, web.NewForm(nil))
	if err != nil {
		return err
	}
	return c.Render("remove", "Remove component", d)
}

func (h *handler) remove(c *web.Ctx) error {
	d, err := h.removeData(c, c.Form())
	if err != nil {
		return err
	}
	f := d.F
	r := domain.Removal{
		InstallID:   d.Row.Link.ID,
		Reason:      f.Choice("reason", "Reason", d.Reasons, true),
		Note:        f.Text("note", "Note", 500, false),
		SentTo:      f.Choice("sent_to", "Destination", d.SendTo, true),
		Replacement: f.Text("code", "Replacement code", 120, false),
		Qty:         f.Float("qty", "Replacement quantity", 0, 1e9, false),
		Station:     f.Text("station", "Station", 40, false),
	}
	if f.OK() {
		parentID, err := h.svc.RemoveComponent(actor(c), r)
		if err == nil {
			message := "Component removed."
			if r.Replacement != "" {
				message = "Component replaced."
			}
			return c.Redirect(unitPath(parentID), "ok", message)
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("remove", "Remove component", d)
}
