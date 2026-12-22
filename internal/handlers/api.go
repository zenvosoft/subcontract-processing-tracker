package handlers

import (
	"time"
	"unicode/utf8"

	"zenvosoft.com/subcontract-processing-tracker/internal/domain"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/fault"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/web"
)

type apiLotOut struct {
	ID       int64  `json:"id"`
	Number   string `json:"number"`
	Ref      string `json:"ref,omitempty"`
	Job      string `json:"job"`
	Part     string `json:"part"`
	Revision string `json:"revision"`
	Process  string `json:"process"`
	Status   string `json:"status"`
	NeedBy   string `json:"need_by"`
	SendBy   string `json:"send_by,omitempty"`
	Late     bool   `json:"late"`
	Qty      int64  `json:"qty"`
	ToSend   int64  `json:"to_send"`
	ToRework int64  `json:"rework_to_send"`
	Out      int64  `json:"at_processor"`
	Inspect  int64  `json:"to_inspect"`
	Hold     int64  `json:"rejected"`
	Good     int64  `json:"good"`
	Scrapped int64  `json:"scrapped"`
	Lost     int64  `json:"lost"`
}

func lotOut(r domain.LotRow) apiLotOut {
	return apiLotOut{
		ID: r.ID, Number: r.Number(), Ref: r.Ref, Job: r.Job, Part: r.Part, Revision: r.Revision, Process: r.Process.Code, Status: r.StatusText(),
		NeedBy: web.FormatDate(r.NeedBy), SendBy: web.FormatDate(r.SendBy), Late: r.Late(), Qty: r.Qty, ToSend: r.ToSend, ToRework: r.ToRework,
		Out: r.Out, Inspect: r.Inspect, Hold: r.Hold, Good: r.Good, Scrapped: r.Scrapped, Lost: r.Lost,
	}
}

func (s *server) sendLot(c *web.Ctx, status int, id int64) error {
	v, err := s.svc.LotByID(id)
	if err != nil {
		return err
	}
	return c.JSON(status, lotOut(v.LotRow))
}

func (s *server) apiLot(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.sendLot(c, 200, id)
}

// apiLots lists lots. Filters: job, state and q as on the page.
func (s *server) apiLots(c *web.Ctx) error {
	rows, err := s.svc.Lots(lotFilter(c))
	if err != nil {
		return err
	}
	out := make([]apiLotOut, 0, len(rows))
	for _, r := range rows {
		out = append(out, lotOut(r))
	}
	return c.JSON(200, map[string]any{"lots": out})
}

// apiLotCreate announces parts, for example when the operation before the
// outside process is reported as finished. 201 for a new lot, 200 for a repeated ref.
func (s *server) apiLotCreate(c *web.Ctx) error {
	var in struct {
		Ref         string  `json:"ref"`
		Job         string  `json:"job"`
		Part        string  `json:"part"`
		Revision    string  `json:"revision"`
		Description string  `json:"description"`
		Process     string  `json:"process"`
		Qty         int64   `json:"qty"`
		Grams       float64 `json:"grams"`
		Value       float64 `json:"value"`
		NeedBy      string  `json:"need_by"`
		Note        string  `json:"note"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	for _, t := range []struct {
		name, value string
		max         int
		required    bool
	}{{"ref", in.Ref, 80, false}, {"job", in.Job, 40, true}, {"part", in.Part, 60, true}, {"revision", in.Revision, 12, false},
		{"description", in.Description, 200, false}, {"note", in.Note, 1000, false}} {
		if t.required && t.value == "" || utf8.RuneCountInString(t.value) > t.max {
			return fault.Invalid(t.name, "Send %s with at most %d characters.", t.name, t.max)
		}
	}
	if in.Qty < 1 || in.Qty > maxQty || in.Grams < 0 || in.Grams > 1e8 || in.Value < 0 || in.Value > maxMoney {
		return fault.Invalid("", "qty must be at least 1, and grams and value cannot be negative or extremely large.")
	}
	need, err := time.ParseInLocation("2006-01-02", in.NeedBy, time.Local)
	if err != nil {
		return fault.Invalid("need_by", "Send need_by as YYYY-MM-DD.")
	}
	p, err := s.svc.ProcessByCode(in.Process)
	if err != nil {
		return err
	}
	id, repeated, err := s.svc.AddLot(c.Actor(), domain.Lot{
		Ref: in.Ref, Job: in.Job, Part: in.Part, Revision: in.Revision, Description: in.Description, ProcessID: p.ID,
		Qty: in.Qty, Grams: in.Grams, Value: in.Value, NeedBy: need, Note: in.Note,
	})
	if err != nil {
		return err
	}
	if repeated {
		return s.sendLot(c, 200, id)
	}
	return s.sendLot(c, 201, id)
}

// apiShipments lists shipments. Filter: state as on the page, such as away or late.
func (s *server) apiShipments(c *web.Ctx) error {
	rows, err := s.svc.Shipments(c.Query("state"), 0)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{
			"number": r.Number(), "processor": r.Processor.Code, "status": r.Status, "sent": web.FormatDate(r.SentOn), "first_due": web.FormatDate(r.FirstDue),
			"due": web.FormatDate(r.Due), "days_late": r.DaysLate(), "pieces": r.Pieces, "missing": r.Missing, "value_out": r.Value,
		})
	}
	return c.JSON(200, map[string]any{"shipments": out})
}

func (s *server) apiScorecard(c *web.Ctx) error {
	f, from, to := period(c)
	if err := formFault(f); err != nil {
		return err
	}
	rows, _, err := s.svc.Scorecard(from, to)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{
			"processor": r.Processor.Code, "lines_due": r.Due, "on_time": r.OnTime, "on_time_pct": r.OnTimePct(), "turnaround_days": r.Turnaround(),
			"inspected": r.Inspected, "rejected": r.Rejected, "reject_pct": r.RejectPct(), "lost": r.Lost, "invoiced": r.Spend,
		})
	}
	return c.JSON(200, map[string]any{"processors": out})
}
