package handlers

import (
	"fmt"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/domain"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/web"
)

var trackingOptions = []web.Option{
	{Value: domain.TrackSerial, Label: "Serial number on every piece"},
	{Value: domain.TrackLot, Label: "Lot number only"},
}

func (h *handler) partList(c *web.Ctx) error {
	q := c.Query("q")
	parts, err := h.svc.Parts(q, false)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, parts, 25)
	return c.Render("parts", "Parts and BOMs", struct {
		Q     string
		Parts []domain.Part
		Pager web.Pager
	}{q, items, pager})
}

type partForm struct {
	F        *web.Form
	New      bool
	Back     string
	Tracking []web.Option
}

func (h *handler) partNew(c *web.Ctx) error {
	return c.Render("part_form", "Add part", partForm{F: web.NewForm(map[string]string{"tracking": domain.TrackSerial}), New: true, Back: "/parts", Tracking: trackingOptions})
}

func (h *handler) partEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := h.svc.Part(id)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{
		"number": p.Number, "name": p.Name, "revision": p.Revision, "tracking": p.Tracking,
		"serial_pattern": p.SerialPattern, "finished": web.Checked(p.Finished), "active": web.Checked(p.Active),
	})
	return c.Render("part_form", "Edit part", partForm{F: f, Back: fmt.Sprintf("/parts/%d", id), Tracking: trackingOptions})
}

// partSave serves both the add and the edit form.
func (h *handler) partSave(c *web.Ctx) error {
	d := partForm{F: c.Form(), New: c.R.PathValue("id") == "", Back: "/parts", Tracking: trackingOptions}
	title := "Add part"
	var p domain.Part
	if !d.New {
		id, err := c.PathID()
		if err != nil {
			return err
		}
		p.ID, title, d.Back = id, "Edit part", fmt.Sprintf("/parts/%d", id)
	}
	f := d.F
	p.Number = f.Text("number", "Part number", 40, true)
	p.Name = f.Text("name", "Name", 100, true)
	p.Revision = f.Text("revision", "Revision", 20, false)
	p.Tracking = f.Choice("tracking", "Tracking", trackingOptions, true)
	p.SerialPattern = f.Text("serial_pattern", "Serial pattern", 200, false)
	p.Finished = f.Bool("finished")
	p.Active = f.Bool("active")
	if f.OK() {
		id, err := h.svc.SavePart(c.Actor(), p)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/parts/%d", id), "ok", "Part saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("part_form", title, d)
}

func (h *handler) partShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.PartDetail(id)
	if err != nil {
		return err
	}
	parts, err := h.svc.Parts("", true)
	if err != nil {
		return err
	}
	return c.Render("part", v.Part.Number, struct {
		domain.PartView
		F     *web.Form
		Parts []web.Option
	}{v, web.NewForm(map[string]string{"qty": "1"}), partOptions(parts, func(p domain.Part) bool { return p.ID != id })})
}

func (h *handler) bomAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	line := domain.BomLine{
		ParentID:   id,
		PartID:     f.ID("part_id", "Component", true),
		Qty:        f.Float("qty", "Quantity", 0.000001, 1e9, true),
		References: f.Text("references", "Positions", 200, false),
	}
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.AddBomLine(c.Actor(), line); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/parts/%d", id), "ok", "Component added.")
}

func (h *handler) bomDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	parentID, err := h.svc.RemoveBomLine(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/parts/%d", parentID), "ok", "Component removed from the bill of material.")
}

func (h *handler) lotList(c *web.Ctx) error {
	q, state := c.Query("q"), c.Query("state")
	lots, err := h.svc.Lots(q, state)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, lots, 25)
	return c.Render("lots", "Lots", struct {
		Q     string
		State string
		Lots  []domain.LotRow
		Pager web.Pager
	}{q, state, items, pager})
}

type lotForm struct {
	F     *web.Form
	New   bool
	Back  string
	Part  string
	Parts []web.Option
}

func (h *handler) lotParts() ([]web.Option, error) {
	parts, err := h.svc.Parts("", true)
	if err != nil {
		return nil, err
	}
	return partOptions(parts, func(p domain.Part) bool { return p.Tracking == domain.TrackLot }), nil
}

func (h *handler) lotNew(c *web.Ctx) error {
	parts, err := h.lotParts()
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"part_id": c.Query("part")})
	return c.Render("lot_form", "Receive lot", lotForm{F: f, New: true, Back: "/lots", Parts: parts})
}

func (h *handler) lotEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.LotDetail(id)
	if err != nil {
		return err
	}
	l := v.Lot
	f := web.NewForm(map[string]string{
		"number": l.Number, "supplier": l.Supplier, "supplier_lot": l.SupplierLot,
		"received": web.FormatFloat(l.Received), "received_at": web.FormatDate(l.ReceivedAt), "expires_at": web.FormatDate(l.ExpiresAt),
	})
	return c.Render("lot_form", "Edit lot", lotForm{F: f, Back: fmt.Sprintf("/lots/%d", id), Part: v.Part.Label()})
}

// lotSave serves both the receive and the edit form.
func (h *handler) lotSave(c *web.Ctx) error {
	d := lotForm{F: c.Form(), New: c.R.PathValue("id") == "", Back: "/lots"}
	title := "Receive lot"
	f := d.F
	var l domain.Lot
	if d.New {
		parts, err := h.lotParts()
		if err != nil {
			return err
		}
		d.Parts = parts
		l.PartID = f.ID("part_id", "Part", true)
	} else {
		id, err := c.PathID()
		if err != nil {
			return err
		}
		v, err := h.svc.LotDetail(id)
		if err != nil {
			return err
		}
		l.ID, title, d.Back, d.Part = id, "Edit lot", fmt.Sprintf("/lots/%d", id), v.Part.Label()
	}
	l.Number = f.Text("number", "Lot number", 60, true)
	l.Supplier = f.Text("supplier", "Supplier", 100, false)
	l.SupplierLot = f.Text("supplier_lot", "Supplier lot", 60, false)
	l.Received = f.Float("received", "Received quantity", 0.000001, 1e12, true)
	l.ReceivedAt = f.Date("received_at", "Received on", true)
	l.ExpiresAt = f.Date("expires_at", "Expires on", false)
	if f.OK() {
		id, err := h.svc.SaveLot(c.Actor(), l)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/lots/%d", id), "ok", "Lot saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("lot_form", title, d)
}

func (h *handler) lotShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.LotDetail(id)
	if err != nil {
		return err
	}
	return c.Render("lot", "Lot "+v.Lot.Number, v)
}

func (h *handler) lotHold(c *web.Ctx) error    { return h.setLotHold(c, true, "Lot placed on hold.") }
func (h *handler) lotRelease(c *web.Ctx) error { return h.setLotHold(c, false, "Lot released.") }

func (h *handler) setLotHold(c *web.Ctx, hold bool, message string) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.SetLotHold(actor(c), id, hold, reason); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/lots/%d", id), "ok", message)
}
