// Package handlers connects HTTP routes to the genealogy service.
package handlers

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/serial-number-genealogy-tracker/internal/domain"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/auth"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/fault"
	"zenvosoft.com/serial-number-genealogy-tracker/internal/platform/web"
)

type handler struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, h.dashboard)
	app.Page("GET /find", auth.Viewer, h.find)
	app.Page("GET /station", auth.Operator, h.station)

	app.Page("GET /parts", auth.Viewer, h.partList)
	app.Page("GET /parts/new", auth.Supervisor, h.partNew)
	app.Page("POST /parts/new", auth.Supervisor, h.partSave)
	app.Page("GET /parts/{id}", auth.Viewer, h.partShow)
	app.Page("GET /parts/{id}/edit", auth.Supervisor, h.partEdit)
	app.Page("POST /parts/{id}/edit", auth.Supervisor, h.partSave)
	app.Page("POST /parts/{id}/bom", auth.Supervisor, h.bomAdd)
	app.Page("POST /bom/{id}/delete", auth.Supervisor, h.bomDelete)

	app.Page("GET /units", auth.Viewer, h.unitList)
	app.Page("GET /units.csv", auth.Viewer, h.unitCSV)
	app.Page("GET /units/new", auth.Operator, h.unitNew)
	app.Page("POST /units/new", auth.Operator, h.unitRegister)
	app.Page("GET /units/{id}", auth.Viewer, h.unitShow)
	app.Page("GET /units/{id}/tree.csv", auth.Viewer, h.unitTreeCSV)
	app.Page("GET /units/{id}/edit", auth.Operator, h.unitEdit)
	app.Page("POST /units/{id}/edit", auth.Operator, h.unitSave)
	app.Page("GET /units/{id}/build", auth.Operator, h.build)
	app.Page("POST /units/{id}/build", auth.Operator, h.install)
	app.Page("POST /units/{id}/complete", auth.Operator, h.complete)
	app.Page("POST /units/{id}/hold", auth.Operator, h.hold)
	app.Page("POST /units/{id}/release", auth.Supervisor, h.release)
	app.Page("GET /units/{id}/ship", auth.Operator, h.shipForm)
	app.Page("POST /units/{id}/ship", auth.Operator, h.ship)
	app.Page("POST /units/{id}/return", auth.Supervisor, h.returned)
	app.Page("POST /units/{id}/scrap", auth.Supervisor, h.scrap)
	app.Page("POST /units/{id}/refresh-bom", auth.Supervisor, h.refreshBOM)
	app.Page("GET /installs/{id}/remove", auth.Operator, h.removeForm)
	app.Page("POST /installs/{id}/remove", auth.Operator, h.remove)

	app.Page("GET /lots", auth.Viewer, h.lotList)
	app.Page("GET /lots/new", auth.Operator, h.lotNew)
	app.Page("POST /lots/new", auth.Operator, h.lotSave)
	app.Page("GET /lots/{id}", auth.Viewer, h.lotShow)
	app.Page("GET /lots/{id}/edit", auth.Supervisor, h.lotEdit)
	app.Page("POST /lots/{id}/edit", auth.Supervisor, h.lotSave)
	app.Page("POST /lots/{id}/hold", auth.Operator, h.lotHold)
	app.Page("POST /lots/{id}/release", auth.Supervisor, h.lotRelease)

	app.Page("GET /trace", auth.Viewer, h.trace)
	app.Page("GET /trace.csv", auth.Viewer, h.traceCSV)
	app.Page("POST /trace/hold", auth.Supervisor, h.traceHold)
	app.Page("GET /reports", auth.Viewer, h.reports)
	app.Page("GET /reports/replacements.csv", auth.Viewer, h.replacementsCSV)

	h.registerAPI(app)
}

func actor(c *web.Ctx) domain.Actor {
	return domain.Actor{Name: c.Actor(), Supervisor: c.User.Can(auth.Supervisor)}
}

// formFault turns the errors of a small form into one message, for buttons
// and scan boxes that have no page of their own to redisplay.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func unitPath(id int64) string { return fmt.Sprintf("/units/%d", id) }

func partOptions(parts []domain.Part, keep func(domain.Part) bool) []web.Option {
	var out []web.Option
	for _, p := range parts {
		if keep(p) {
			out = append(out, web.Option{Value: web.IDString(p.ID), Label: p.Label()})
		}
	}
	return out
}

func options(values ...string) []web.Option {
	out := make([]web.Option, 0, len(values))
	for _, v := range values {
		out = append(out, web.Option{Value: v, Label: v})
	}
	return out
}

func (h *handler) dashboard(c *web.Ctx) error {
	d, err := h.svc.Dashboard()
	if err != nil {
		return err
	}
	return c.Render("dashboard", "Dashboard", d)
}

type findData struct {
	Q       string
	Matches []domain.Match
}

// find opens the only match directly, or lists the choices.
func (h *handler) find(c *web.Ctx) error {
	q := c.Query("q")
	matches, err := h.svc.Find(q)
	if err != nil {
		return err
	}
	if len(matches) == 1 {
		m := matches[0]
		switch {
		case m.Kind == domain.KindLot:
			return c.Redirect(fmt.Sprintf("/lots/%d", m.ID), "", "")
		case c.Query("to") == "build" && c.User.Can(auth.Operator):
			return c.Redirect(unitPath(m.ID)+"/build", "", "")
		default:
			return c.Redirect(unitPath(m.ID), "", "")
		}
	}
	return c.Render("find", "Find", findData{Q: q, Matches: matches})
}

func (h *handler) station(c *web.Ctx) error {
	open, err := h.svc.Units(domain.UnitFilter{Status: domain.StatusBuilding})
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, open, 15)
	return c.Render("station", "Build station", struct {
		Units []domain.UnitRow
		Pager web.Pager
	}{items, pager})
}

type traceData struct {
	F      *web.Form
	Query  domain.TraceQuery
	Result domain.TraceResult
	Rows   []domain.Affected
	Pager  web.Pager
	Export string
	Asked  bool
}

func traceQuery(get func(string) string) (domain.TraceQuery, *web.Form) {
	f := web.NewForm(map[string]string{
		"code": get("code"), "supplier": get("supplier"), "history": get("history"),
	})
	return domain.TraceQuery{
		Code:     f.Text("code", "Lot or serial number", 80, false),
		Supplier: f.Text("supplier", "Supplier", 100, false),
		History:  f.Bool("history"),
	}, f
}

func (h *handler) trace(c *web.Ctx) error {
	q, f := traceQuery(c.Query)
	d := traceData{F: f, Query: q, Asked: !q.Empty()}
	res, err := h.svc.Trace(q)
	if err != nil {
		return err
	}
	d.Result = res
	d.Rows, d.Pager = web.Paginate(c, res.Affected, 50)
	export := url.Values{"code": {q.Code}, "supplier": {q.Supplier}, "history": {f.Get("history")}}
	d.Export = "/trace.csv?" + export.Encode()
	return c.Render("trace", "Recall search", d)
}

func (h *handler) traceCSV(c *web.Ctx) error {
	q, _ := traceQuery(c.Query)
	res, err := h.svc.Trace(q)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(res.Affected))
	for _, a := range res.Affected {
		current := "removed"
		if a.Current {
			current = "fitted"
		}
		rows = append(rows, []string{a.Unit.Serial, a.Part.Number, a.Part.Name, yesNo(a.Part.Finished), a.Unit.Status, a.Source, web.FormatFloat(a.Qty),
			current, a.Path, a.Unit.Customer, a.Unit.ShipRef, web.FormatDateTime(a.Unit.ShippedAt), a.Unit.WorkOrder})
	}
	return c.CSV("recall-trace.csv", []string{"Outer unit", "Part", "Part name", "Finished product", "Status", "Suspect item", "Suspect quantity",
		"Suspect item is", "Path", "Customer", "Shipping reference", "Shipped at", "Work order"}, rows)
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func (h *handler) traceHold(c *web.Ctx) error {
	form := c.Form()
	q, f := traceQuery(form.Get)
	reason := form.Text("reason", "Reason", 300, true)
	if !form.OK() {
		return formFault(form)
	}
	if !f.OK() {
		return formFault(f)
	}
	lots, units, err := h.svc.HoldTraced(actor(c), q, reason)
	if err != nil {
		return err
	}
	back := url.Values{"code": {q.Code}, "supplier": {q.Supplier}, "history": {f.Get("history")}}
	return c.Redirect("/trace?"+back.Encode(), "ok", fmt.Sprintf("Placed on hold: %d lots and %d units. Shipped units are not changed; contact those customers.", lots, units))
}

type reportData struct {
	F       *web.Form
	Report  domain.Report
	Reasons []web.Point
	Export  string
}

// period reads from and to dates, defaulting to the last 30 days. The end
// date is included.
func period(c *web.Ctx) (from, to time.Time, f *web.Form) {
	now := time.Now()
	f = web.NewForm(map[string]string{"from": c.Query("from"), "to": c.Query("to")})
	if f.Get("from") == "" {
		f.Values.Set("from", web.FormatDate(now.AddDate(0, 0, -29)))
	}
	if f.Get("to") == "" {
		f.Values.Set("to", web.FormatDate(now))
	}
	from = f.Date("from", "From", true)
	to = f.Date("to", "To", true)
	if f.OK() && to.Before(from) {
		f.Fail("to", "The end date is before the start date.")
	}
	return from, to.AddDate(0, 0, 1), f
}

func (h *handler) reports(c *web.Ctx) error {
	from, to, f := period(c)
	d := reportData{F: f}
	if !f.OK() {
		return c.RenderInvalid("reports", "Reports", d)
	}
	r, err := h.svc.Report(from, to)
	if err != nil {
		return err
	}
	d.Report = r
	for _, x := range r.Reasons {
		d.Reasons = append(d.Reasons, web.Point{Label: x.Label, Value: float64(x.N)})
	}
	d.Export = "/reports/replacements.csv?" + url.Values{"from": {f.Get("from")}, "to": {f.Get("to")}}.Encode()
	return c.Render("reports", "Reports", d)
}

func (h *handler) replacementsCSV(c *web.Ctx) error {
	from, to, f := period(c)
	if !f.OK() {
		return formFault(f)
	}
	r, err := h.svc.Report(from, to)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(r.Replaced))
	for _, x := range r.Replaced {
		rate := ""
		if x.Installed > 0 {
			rate = fmt.Sprintf("%.2f", x.Rate)
		}
		rows = append(rows, []string{x.Part.Number, x.Part.Name, web.FormatFloat(x.Installed), web.FormatFloat(x.Removed), rate})
	}
	return c.CSV("component-replacements.csv", []string{"Part", "Name", "Installed", "Removed", "Removed percent"}, rows)
}
