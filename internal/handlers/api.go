package handlers

import (
	"net/http"
	"net/url"
	"time"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/domain"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/auth"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/fault"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/web"
)

func (h *handler) registerAPI(app *web.App) {
	app.API("POST /api/v1/units", auth.Operator, h.apiRegister)
	app.API("GET /api/v1/units/{serial}", auth.Viewer, h.apiUnit)
	app.API("POST /api/v1/units/{serial}/components", auth.Operator, h.apiInstall)
	app.API("POST /api/v1/units/{serial}/complete", auth.Operator, h.apiComplete)
	app.API("POST /api/v1/units/{serial}/hold", auth.Operator, h.apiHold)
	app.API("GET /api/v1/trace", auth.Viewer, h.apiTrace)
}

func buildPath(id int64, station string) string {
	path := unitPath(id) + "/build"
	if station != "" {
		path += "?" + url.Values{"station": {station}}.Encode()
	}
	return path
}

type apiMissing struct {
	Unit    string  `json:"unit"`
	Part    string  `json:"part"`
	Missing float64 `json:"missing"`
}

type apiNode struct {
	Level       int     `json:"level"`
	Kind        string  `json:"kind"`
	Code        string  `json:"code"`
	Part        string  `json:"part"`
	Qty         float64 `json:"qty"`
	Status      string  `json:"status,omitempty"`
	SupplierLot string  `json:"supplier_lot,omitempty"`
}

type apiUnit struct {
	ID        int64        `json:"id"`
	Serial    string       `json:"serial"`
	Part      string       `json:"part"`
	Revision  string       `json:"revision"`
	Status    string       `json:"status"`
	FittedIn  string       `json:"fitted_in,omitempty"`
	Hold      string       `json:"hold_reason,omitempty"`
	Complete  bool         `json:"complete"`
	Missing   []apiMissing `json:"missing"`
	Blockers  []string     `json:"blockers"`
	Structure []apiNode    `json:"structure"`
}

func (h *handler) unitJSON(c *web.Ctx, status int, id int64) error {
	v, err := h.svc.UnitDetail(id, false)
	if err != nil {
		return err
	}
	out := apiUnit{
		ID: v.Unit.ID, Serial: v.Unit.Serial, Part: v.Part.Number, Revision: v.Unit.Revision, Status: v.Unit.Status,
		FittedIn: v.Parent.Serial, Hold: v.Unit.HoldReason, Complete: len(v.Shortages) == 0,
		Missing: []apiMissing{}, Blockers: append([]string{}, v.Blockers...), Structure: []apiNode{},
	}
	for _, m := range v.Shortages {
		out.Missing = append(out.Missing, apiMissing{m.Unit.Serial, m.Part.Number, m.Missing})
	}
	for _, r := range v.Tree {
		if r.Kind == domain.KindMissing {
			continue // listed in missing
		}
		out.Structure = append(out.Structure, apiNode{r.Depth, r.Kind, r.Code, r.Part.Number, r.Qty, r.Status, r.SupplierLot})
	}
	return c.JSON(status, out)
}

func (h *handler) apiSerial(c *web.Ctx) (int64, error) {
	return h.svc.UnitBySerial(c.R.PathValue("serial"), c.Query("part"))
}

func tooLong(max int, values ...string) error {
	for _, v := range values {
		if len([]rune(v)) > max {
			return fault.Invalid("", "A value is longer than %d characters.", max)
		}
	}
	return nil
}

func (h *handler) apiRegister(c *web.Ctx) error {
	var in struct {
		Part        string `json:"part"`
		Serial      string `json:"serial"`
		WorkOrder   string `json:"work_order"`
		Supplier    string `json:"supplier"`
		SupplierLot string `json:"supplier_lot"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if err := tooLong(100, in.WorkOrder, in.Supplier, in.SupplierLot); err != nil {
		return err
	}
	part, err := h.svc.PartByNumber(in.Part)
	if err != nil {
		return err
	}
	ids, err := h.svc.RegisterUnits(c.Actor(), domain.NewUnits{PartID: part.ID, Serials: []string{in.Serial},
		WorkOrder: in.WorkOrder, Supplier: in.Supplier, SupplierLot: in.SupplierLot})
	if err != nil {
		return err
	}
	return h.unitJSON(c, http.StatusCreated, ids[0])
}

func (h *handler) apiUnit(c *web.Ctx) error {
	id, err := h.apiSerial(c)
	if err != nil {
		return err
	}
	return h.unitJSON(c, http.StatusOK, id)
}

func (h *handler) apiInstall(c *web.Ctx) error {
	id, err := h.apiSerial(c)
	if err != nil {
		return err
	}
	var in struct {
		Code    string  `json:"code"`
		Qty     float64 `json:"qty"`
		Station string  `json:"station"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if err := tooLong(120, in.Code, in.Station); err != nil {
		return err
	}
	if in.Qty < 0 {
		return fault.Invalid("qty", "Quantity must not be negative.")
	}
	if _, err := h.svc.InstallComponent(actor(c), domain.InstallInput{UnitID: id, Code: in.Code, Qty: in.Qty, Station: in.Station}); err != nil {
		return err
	}
	return h.unitJSON(c, http.StatusCreated, id)
}

func (h *handler) apiComplete(c *web.Ctx) error {
	id, err := h.apiSerial(c)
	if err != nil {
		return err
	}
	if err := h.svc.CompleteUnit(actor(c), id); err != nil {
		return err
	}
	return h.unitJSON(c, http.StatusOK, id)
}

func (h *handler) apiHold(c *web.Ctx) error {
	id, err := h.apiSerial(c)
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if err := tooLong(300, in.Reason); err != nil {
		return err
	}
	if err := h.svc.HoldUnit(actor(c), id, in.Reason); err != nil {
		return err
	}
	return h.unitJSON(c, http.StatusOK, id)
}

type apiAffected struct {
	Serial    string     `json:"serial"`
	Part      string     `json:"part"`
	Finished  bool       `json:"finished_product"`
	Status    string     `json:"status"`
	Suspect   string     `json:"suspect"`
	Path      string     `json:"path"`
	Fitted    bool       `json:"still_fitted"`
	Customer  string     `json:"customer,omitempty"`
	ShippedAt *time.Time `json:"shipped_at,omitempty"`
}

func (h *handler) apiTrace(c *web.Ctx) error {
	q := domain.TraceQuery{Code: c.Query("code"), Supplier: c.Query("supplier")}
	switch history := c.Query("history"); history {
	case "", "false":
	case "true":
		q.History = true
	default:
		return fault.Invalid("history", "history must be true or false, not %q.", history)
	}
	if q.Empty() {
		return fault.Invalid("code", "Give a code or a supplier.")
	}
	res, err := h.svc.Trace(q)
	if err != nil {
		return err
	}
	list := make([]apiAffected, 0, len(res.Affected))
	for _, a := range res.Affected {
		row := apiAffected{Serial: a.Unit.Serial, Part: a.Part.Number, Finished: a.Part.Finished, Status: a.Unit.Status,
			Suspect: a.Source, Path: a.Path, Fitted: a.Current, Customer: a.Unit.Customer}
		if !a.Unit.ShippedAt.IsZero() {
			at := a.Unit.ShippedAt
			row.ShippedAt = &at
		}
		list = append(list, row)
	}
	return c.JSON(http.StatusOK, map[string]any{
		"matches": len(res.Sources), "units": res.Units, "shipped": res.Shipped, "in_house": res.InHouse, "affected": list,
	})
}
