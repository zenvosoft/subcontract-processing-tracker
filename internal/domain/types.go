// Package domain follows parts that leave the plant for plating, heat treatment
// or another outside process: which lots wait, what is at which processor, what
// came back, what passed inspection and what it cost. It knows nothing about HTTP.
package domain

import (
	"fmt"
	"math"
	"strings"
	"time"

	"zenvosoft.com/subcontract-processing-tracker/internal/platform/audit"
	"zenvosoft.com/subcontract-processing-tracker/internal/platform/store"
)

// Shipment states.
const (
	ShipDraft     = "draft"
	ShipSent      = "sent"
	ShipPartial   = "partial"
	ShipComplete  = "complete"
	ShipShort     = "short" // closed although pieces are missing
	ShipCancelled = "cancelled"
)

// Price bases.
const (
	PerPiece = "piece"
	PerKilo  = "kg"
	PerLot   = "lot"
)

// What happens to rejected pieces.
const (
	DoRework = "rework"
	DoScrap  = "scrap"
	DoUse    = "use"
)

// Invoice states.
const (
	InvoiceMatched  = "matched"
	InvoiceQuery    = "query"
	InvoiceApproved = "approved"
	InvoiceRejected = "rejected"
)

// Settings apply to the whole site. There is one record.
type Settings struct {
	store.Meta
	Company       string  `json:"company"`
	Address       string  `json:"address"`
	Workdays      []bool  `json:"workdays"` // Sunday first
	Holidays      string  `json:"holidays"` // one YYYY-MM-DD per line
	InvoiceTol    float64 `json:"invoice_tol"`
	ApprovalWarn  int64   `json:"approval_warn"`  // days
	InspectionMax int64   `json:"inspection_max"` // days a receipt may wait
}

func defaultSettings() Settings {
	return Settings{
		Company: "Our company", Workdays: []bool{false, true, true, true, true, true, false},
		InvoiceTol: 2, ApprovalWarn: 30, InspectionMax: 2,
	}
}

// Processor is a company that treats parts for us.
type Processor struct {
	store.Meta
	Code    string `json:"code"`
	Name    string `json:"name"`
	Contact string `json:"contact"`
	Email   string `json:"email"`
	Phone   string `json:"phone"`
	Address string `json:"address"`
	Transit int64  `json:"transit"` // working days one way
	Note    string `json:"note"`
	Active  bool   `json:"active"`
}

// Label is code and name.
func (p Processor) Label() string { return p.Code + " " + p.Name }

// Process is a treatment as it is called out on the drawing.
type Process struct {
	store.Meta
	Code         string  `json:"code"`
	Name         string  `json:"name"`
	Spec         string  `json:"spec"`
	Instructions string  `json:"instructions"` // printed on the delivery note
	NeedsCert    bool    `json:"needs_cert"`
	Unit         string  `json:"unit"`     // of the measured value, such as µm or HRC
	Low          float64 `json:"low"`      // limits of the measured value
	High         float64 `json:"high"`     // 0 = nothing is measured
	Readings     int64   `json:"readings"` // least number of readings per receipt
	Active       bool    `json:"active"`
}

// Label is code and name.
func (p Process) Label() string { return p.Code + " " + p.Name }

// Measured reports whether incoming inspection needs readings.
func (p Process) Measured() bool { return p.High > 0 }

// Limits prints the limits.
func (p Process) Limits() string {
	if !p.Measured() {
		return "Not measured"
	}
	return fmt.Sprintf("%g to %g %s", p.Low, p.High, p.Unit)
}

// Approval allows one processor to run one process, with the agreed terms.
type Approval struct {
	store.Meta
	ProcessorID int64     `json:"processor_id"`
	ProcessID   int64     `json:"process_id"`
	Reference   string    `json:"reference"`
	ValidUntil  time.Time `json:"valid_until"` // local date, the day itself included
	LeadDays    int64     `json:"lead_days"`   // working days at the processor
	Basis       string    `json:"basis"`
	Price       float64   `json:"price"`
	MinCharge   float64   `json:"min_charge"` // per line
	Withdrawn   bool      `json:"withdrawn"`
	Reason      string    `json:"reason"`
}

// Valid reports whether the approval covers a day.
func (a Approval) Valid(day time.Time) bool { return !a.Withdrawn && !a.ValidUntil.Before(day) }

// StatusText is the status in words.
func (a Approval) StatusText() string {
	switch {
	case a.Withdrawn:
		return "Withdrawn"
	case !a.Valid(Today()):
		return "Expired"
	}
	return "Approved"
}

// StatusKind is the badge colour.
func (a Approval) StatusKind() string {
	switch a.StatusText() {
	case "Approved":
		return "good"
	case "Expired":
		return "bad"
	}
	return "muted"
}

// PriceText prints the agreed price.
func (a Approval) PriceText() string {
	unit := map[string]string{PerPiece: "piece", PerKilo: "kg", PerLot: "line"}[a.Basis]
	t := fmt.Sprintf("%g per %s", a.Price, unit)
	if a.MinCharge > 0 {
		t += fmt.Sprintf(", at least %g", a.MinCharge)
	}
	return t
}

// Lot is a quantity of one part from one job that needs one outside process.
// Every piece is in exactly one of the eight places, so they add up to Qty.
type Lot struct {
	store.Meta
	Ref         string    `json:"ref"` // of the calling system, unique when set
	Job         string    `json:"job"`
	Part        string    `json:"part"`
	Revision    string    `json:"revision"`
	Description string    `json:"description"`
	ProcessID   int64     `json:"process_id"`
	Qty         int64     `json:"qty"`
	Grams       float64   `json:"grams"` // weight of one piece
	Value       float64   `json:"value"` // cost of one piece so far
	NeedBy      time.Time `json:"need_by"`
	Note        string    `json:"note"`
	Cancelled   bool      `json:"cancelled"`

	ToSend   int64 `json:"to_send"`
	ToRework int64 `json:"to_rework"` // rejected, waiting to go back to a processor
	Out      int64 `json:"out"`
	Inspect  int64 `json:"inspect"`
	Hold     int64 `json:"hold"` // rejected, no decision yet
	Good     int64 `json:"good"`
	Scrapped int64 `json:"scrapped"`
	Lost     int64 `json:"lost"`
}

// Number is the printed lot number.
func (l Lot) Number() string { return fmt.Sprintf("L-%05d", l.ID) }

// Balanced reports whether the places add up to the lot quantity.
func (l Lot) Balanced() bool {
	return l.ToSend+l.ToRework+l.Out+l.Inspect+l.Hold+l.Good+l.Scrapped+l.Lost == l.Qty
}

// Open reports whether pieces still need attention.
func (l Lot) Open() bool { return !l.Cancelled && l.Good+l.Scrapped+l.Lost < l.Qty }

// Late reports whether pieces are still missing after the date they are needed.
func (l Lot) Late() bool { return l.Open() && l.NeedBy.Before(Today()) }

// StatusText names the place that needs attention first.
func (l Lot) StatusText() string {
	switch {
	case l.Cancelled:
		return "Cancelled"
	case !l.Open():
		return "Finished"
	case l.Hold > 0:
		return "Rejected, decide"
	case l.Inspect > 0:
		return "To inspect"
	case l.ToSend > 0:
		return "To send"
	case l.ToRework > 0:
		return "Rework to send"
	}
	return "At processor"
}

// StatusKind is the badge colour.
func (l Lot) StatusKind() string {
	switch l.StatusText() {
	case "Cancelled":
		return "muted"
	case "Finished":
		return "good"
	case "Rejected, decide":
		return "bad"
	case "At processor":
		return "info"
	}
	return "warn"
}

// Shipment is one delivery note to one processor.
type Shipment struct {
	store.Meta
	ProcessorID int64     `json:"processor_id"`
	Status      string    `json:"status"`
	SentOn      time.Time `json:"sent_on"`
	FirstDue    time.Time `json:"first_due"` // agreed when sent; the scorecard uses this
	Due         time.Time `json:"due"`       // latest promise
	Carrier     string    `json:"carrier"`
	Packages    int64     `json:"packages"`
	OrderNo     string    `json:"order_no"` // purchase order for the processor
	Note        string    `json:"note"`
	SentBy      string    `json:"sent_by"`
	EndReason   string    `json:"end_reason"`
}

// Number is the printed delivery note number.
func (s Shipment) Number() string { return fmt.Sprintf("SP-%05d", s.ID) }

// Away reports whether pieces are still expected.
func (s Shipment) Away() bool { return s.Status == ShipSent || s.Status == ShipPartial }

// Late reports whether the latest promise has passed.
func (s Shipment) Late() bool { return s.Away() && s.Due.Before(Today()) }

// DaysLate counts calendar days after the latest promise.
func (s Shipment) DaysLate() int {
	if !s.Late() {
		return 0
	}
	return days(s.Due, Today())
}

// StatusText is the status in words.
func (s Shipment) StatusText() string {
	return map[string]string{ShipDraft: "Draft", ShipSent: "At processor", ShipPartial: "Partly back",
		ShipComplete: "All back", ShipShort: "Closed short", ShipCancelled: "Cancelled"}[s.Status]
}

// StatusKind is the badge colour.
func (s Shipment) StatusKind() string {
	switch s.Status {
	case ShipDraft, ShipSent:
		return "info"
	case ShipPartial:
		return "warn"
	case ShipComplete:
		return "good"
	case ShipShort:
		return "bad"
	}
	return "muted"
}

// Line is part of one lot on a shipment, with the terms at the time of sending.
type Line struct {
	store.Meta
	ShipmentID int64     `json:"shipment_id"`
	LotID      int64     `json:"lot_id"`
	Rework     bool      `json:"rework"` // repeated free of charge
	Qty        int64     `json:"qty"`
	Received   int64     `json:"received"`
	Lost       int64     `json:"lost"`
	Grams      float64   `json:"grams"`
	Basis      string    `json:"basis"`
	Price      float64   `json:"price"`
	MinCharge  float64   `json:"min_charge"`
	BackOn     time.Time `json:"back_on"` // when the last piece arrived
}

// Missing is what the processor still has.
func (l Line) Missing() int64 { return l.Qty - l.Received - l.Lost }

// Kilos is the weight of a number of pieces.
func (l Line) Kilos(pieces int64) float64 { return float64(pieces) * l.Grams / 1000 }

// Charge is the agreed price for pieces that came back: pieces x price, kilos x
// price or one price per line, but never less than the minimum charge. Rework
// is free, and nothing is owed before anything has come back.
func (l Line) Charge(pieces int64) float64 {
	if pieces <= 0 || l.Rework {
		return 0
	}
	amount := l.Price
	switch l.Basis {
	case PerPiece:
		amount = float64(pieces) * l.Price
	case PerKilo:
		amount = l.Kilos(pieces) * l.Price
	}
	return round2(math.Max(amount, l.MinCharge))
}

// Receipt is one counted return of a shipment line and its inspection.
type Receipt struct {
	store.Meta
	ShipmentID  int64     `json:"shipment_id"`
	LineID      int64     `json:"line_id"`
	LotID       int64     `json:"lot_id"`
	On          time.Time `json:"on"`
	Qty         int64     `json:"qty"`    // counted here
	Stated      int64     `json:"stated"` // on the processor's delivery note
	TheirNote   string    `json:"their_note"`
	Certificate string    `json:"certificate"`
	By          string    `json:"by"`

	Inspected   bool      `json:"inspected"`
	InspectedAt time.Time `json:"inspected_at"`
	InspectedBy string    `json:"inspected_by"`
	Accepted    int64     `json:"accepted"`
	Rejected    int64     `json:"rejected"`
	Reason      string    `json:"reason"`
	Readings    []float64 `json:"readings"`
	Concession  string    `json:"concession"`
	Remark      string    `json:"remark"`
}

// CountDiff is counted minus stated.
func (r Receipt) CountDiff() int64 { return r.Qty - r.Stated }

// Waiting is how many days the receipt has waited for inspection.
func (r Receipt) Waiting() int {
	if r.Inspected {
		return 0
	}
	return days(r.On, Today())
}

// ReadingText prints the readings.
func (r Receipt) ReadingText() string {
	out := make([]string, len(r.Readings))
	for i, v := range r.Readings {
		out[i] = fmt.Sprintf("%g", v)
	}
	return strings.Join(out, ", ")
}

// Average is the mean of the readings, 0 without readings.
func (r Receipt) Average() float64 {
	if len(r.Readings) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range r.Readings {
		sum += v
	}
	return sum / float64(len(r.Readings))
}

// Decision is what was done with rejected pieces of a lot.
type Decision struct {
	store.Meta
	LotID  int64  `json:"lot_id"`
	Kind   string `json:"kind"`
	Qty    int64  `json:"qty"`
	Reason string `json:"reason"`
	By     string `json:"by"`
}

// KindText is the decision in words.
func (d Decision) KindText() string {
	return map[string]string{DoRework: "Back to a processor", DoScrap: "Scrapped", DoUse: "Used as it is"}[d.Kind]
}

// Invoice is a processor's bill for one shipment.
type Invoice struct {
	store.Meta
	ShipmentID  int64     `json:"shipment_id"`
	ProcessorID int64     `json:"processor_id"`
	Number      string    `json:"number"`
	On          time.Time `json:"on"`
	Amount      float64   `json:"amount"`
	Expected    float64   `json:"expected"` // still to be billed when it was entered
	Status      string    `json:"status"`
	Note        string    `json:"note"`
	DecidedBy   string    `json:"decided_by"`
}

// Difference is amount minus expected.
func (i Invoice) Difference() float64 { return round2(i.Amount - i.Expected) }

// StatusText is the status in words.
func (i Invoice) StatusText() string {
	return map[string]string{InvoiceMatched: "Matches", InvoiceQuery: "Differs, decide",
		InvoiceApproved: "Approved", InvoiceRejected: "Rejected"}[i.Status]
}

// StatusKind is the badge colour.
func (i Invoice) StatusKind() string {
	return map[string]string{InvoiceMatched: "good", InvoiceQuery: "bad", InvoiceApproved: "good", InvoiceRejected: "muted"}[i.Status]
}

// Service holds the tables and applies the rules.
type Service struct {
	db    *store.DB
	audit *audit.Log

	settings   *store.Table[Settings, *Settings]
	processors *store.Table[Processor, *Processor]
	processes  *store.Table[Process, *Process]
	approvals  *store.Table[Approval, *Approval]
	lots       *store.Table[Lot, *Lot]
	shipments  *store.Table[Shipment, *Shipment]
	lines      *store.Table[Line, *Line]
	receipts   *store.Table[Receipt, *Receipt]
	decisions  *store.Table[Decision, *Decision]
	invoices   *store.Table[Invoice, *Invoice]
}

// New registers the tables. Call it before the application runs.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db: db, audit: log,
		settings:   store.NewTable[Settings](db, "settings"),
		processors: store.NewTable[Processor](db, "processors"),
		processes:  store.NewTable[Process](db, "processes"),
		approvals:  store.NewTable[Approval](db, "approvals"),
		lots:       store.NewTable[Lot](db, "lots"),
		shipments:  store.NewTable[Shipment](db, "shipments"),
		lines:      store.NewTable[Line](db, "shipment_lines"),
		receipts:   store.NewTable[Receipt](db, "receipts"),
		decisions:  store.NewTable[Decision](db, "decisions"),
		invoices:   store.NewTable[Invoice](db, "invoices"),
	}
}

// Today is local midnight at the start of the current day.
func Today() time.Time { return midnight(time.Now()) }

func midnight(t time.Time) time.Time {
	y, m, d := t.Local().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// days counts calendar days between two dates, also across clock changes.
func days(from, to time.Time) int {
	return int(math.Round(midnight(to).Sub(midnight(from)).Hours() / 24))
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// code normalises codes and part numbers.
func code(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

func has(text, q string) bool {
	return q == "" || strings.Contains(strings.ToLower(text), strings.ToLower(q))
}

func day(t time.Time) string { return t.Local().Format("2 Jan 2006") }
