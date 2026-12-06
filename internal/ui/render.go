// Package ui renders the 60x20 Linux console kiosk defined by UI-Spec-001.
//
// Rendering is a pure function of a ViewModel: given the same model it always
// produces the same frame, which is what makes the golden-screen tests
// meaningful and keeps redraws deterministic (UI-001 10).
//
// Every line is padded or truncated to exactly Cols cells and the frame is
// exactly Rows lines, so nothing can ever be written outside the 60x20 grid.
package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/galendai/homepi-mon/internal/protocol"
)

// Grid dimensions of the Phase 1 baseline screen (UI-001 3).
const (
	Cols = 60
	Rows = 20
	// inner is the usable width between the left and right border cells.
	inner = Cols - 2
	// barCells is the fixed progress-bar width (UI-001 4.2).
	barCells = 16
	// wideBarCells is the full-width bar of the Phase 3 CODING page card.
	wideBarCells = 34
	// maxProviderName is the display-name budget (UI-001 3).
	maxProviderName = 12
)

// cardDivider separates CODING page cards; the rich renderer redraws it as a
// box-drawing rule.
var cardDivider = " " + strings.Repeat("-", 54)

// Column layout, as 0-based offsets inside the 58-cell content area.
//
// UI-001 4 draws these positions by hand and is one cell inconsistent between
// its normal and empty footers; the constants below standardise them so every
// state stacks in the same columns. The golden screens are the authoritative
// rendering.
const (
	colName      = 1  // provider name, maxProviderName wide
	colBar       = 13 // "[" + 16 cells + "]"
	colReset     = 46 // reset column, left aligned
	colBadgeEnd  = 52 // status badge, right aligned to this offset
	colAlertEnd  = 54 // section alert count, right aligned
	colAmountEnd = 28 // balance amount, right aligned
	colFooterR   = 24 // footer right-hand column
	colFooterEnd = 54 // footer far-right token, right aligned

	colHeadNode  = 9
	colHeadPage  = 26
	colHeadLink  = 39
	colHeadClock = 50

	colDevCPU = 13
	colDevMem = 25
	colDevLAN = 38

	colFootKiosk   = 21
	colFootVersion = 39
)

// Card is one provider row in the CODING PLANS or API BALANCE section.
type Card struct {
	// Name is the provider display name. Over-long names are truncated with a
	// trailing '~' (UI-001 3).
	Name string
	// Provider identifies the source of an API balance independently of its metric label.
	Provider string
	// PercentLeft is the primary remaining percentage; nil renders an empty bar
	// and "--" rather than a fabricated value (UI-001 4.2).
	PercentLeft *int
	// WeekPercentLeft is the optional weekly window shown on the detail line.
	WeekPercentLeft *int
	// MonthPercentLeft is a subscription's optional monthly remaining quota.
	MonthPercentLeft *int
	// Monthly usage is formatted from exact quota values to one decimal place.
	MonthTotalUsed string
	MonthCodeUsed  string
	// ResetLabel is "RESET 2H", "ROLLING" or empty.
	ResetLabel string
	// ResetFine is the minute-precision reset countdown ("RESET 2H14M") shown
	// on the Phase 3 CODING page; the card layout falls back to ResetLabel
	// when it is empty.
	ResetFine string
	// A nonempty reset cell identifies a reported window, even if its deadline is unknown.
	FiveHourReset, WeekReset, MonthReset string
	// Amount is the pre-formatted balance, e.g. "CNY 8.20". Used by API cards.
	Amount string
	// Status is the badge printed in the status column.
	Status protocol.DisplayStatus
	// AlertDetail identifies the reading or collection error behind the badge.
	AlertDetail string
	// Estimated appends EST to the primary value (UI-001 4.2).
	Estimated bool
	// ActionHint replaces the detail line with a required user action, e.g. the
	// official-CLI re-authentication instruction (UI-001 5.2).
	ActionHint string
	// WeeklyOnly marks a quota card whose only available window is weekly.
	// Such a card keeps the standard two-line layout without fabricating a 5H
	// detail value; the second line contains only the status badge.
	WeeklyOnly bool
}

// PiHealth is the device status line.
type PiHealth struct {
	TempC      int
	CPUPercent int
	MemPercent int
	LANStatus  protocol.DisplayStatus
	// Known false renders "--" placeholders instead of misleading zeros.
	Known bool
}

type NodeCard struct {
	Name               string
	Online             *bool
	CPUPercent         *int
	MemoryPercent      *int
	DiskPercent        *int
	NetworkReceiveBPS  *int64
	NetworkTransmitBPS *int64
	Status             protocol.DisplayStatus
}

type ServiceCard struct {
	Name               string
	Kind               string
	Version            string
	Status             protocol.DisplayStatus
	Healthy            *bool
	FiringAlerts       *int
	EnvironmentsTotal  *int
	EnvironmentsOnline *int
	ContainersRunning  *int
	ContainersStopped  *int
	ContainersFailed   *int
	Stacks             *int
}

type ConnectorCard struct {
	Name     string
	Status   protocol.DisplayStatus
	Failures int
}

type RemoteNotice struct {
	Text     string
	Severity string
	Source   string
	ReturnIn time.Duration
}

// ViewModel is everything the renderer needs. It holds no provider secrets and
// no raw upstream payloads.
type ViewModel struct {
	// NodeLabel is the single bound node's alias (ADR-014).
	NodeLabel string
	// Page is the page name in the header, e.g. "CODING".
	Page string
	// Link is the header connection badge.
	Link protocol.LinkStatus
	Now  time.Time

	// Weather is optional so schema 1.0/1.1 snapshots remain displayable.
	Weather     *protocol.WeatherSummary
	Coding      []Card
	API         []Card
	Nodes       []NodeCard
	Services    []ServiceCard
	Connectors  []ConnectorCard
	OpenClash   *protocol.OpenClashReport
	HasSnapshot bool

	Pi PiHealth

	// AlertCount is the number of alerting cards shown in the header and footer.
	AlertCount int
	// SyncedAgo is the age of the displayed snapshot; nil means no snapshot yet.
	SyncedAgo *time.Duration
	// LastSyncAt is shown while offline (UI-001 5.1).
	LastSyncAt *time.Time
	// RetryIn is shown when there is no snapshot yet.
	RetryIn *time.Duration
	// Version is the footer build label, e.g. "V0.1.0".
	Version string
	// KioskLabel is the fixed footer text, defaulting to "KIOSK LOCKED".
	KioskLabel      string
	RotationEnabled bool
	PageNumber      int
	PageCount       int
	DwellSeconds    int
	RemoteNotice    *RemoteNotice
	compactFallback bool
}

// Render produces the ASCII fallback as exactly Rows lines of exactly Cols
// printable 7-bit ASCII characters. The rich renderer decorates this safe frame.
func Render(vm ViewModel) []string {
	page := Page(strings.ToUpper(vm.Page))
	if page == PageHome {
		return frame(vm.withRemoteNotice(vm.homeBody()), vm)
	}
	if vm.hasSnapshot() {
		return frame(vm.dataBody(), vm)
	}
	return frame(vm.emptyBody(), vm)
}

// RenderString joins the frame with newlines, for writing to a terminal.
func RenderString(vm ViewModel) string {
	return strings.Join(Render(vm), "\n")
}

func (vm ViewModel) hasSnapshot() bool {
	return vm.HasSnapshot || len(vm.Coding) > 0 || len(vm.API) > 0 || len(vm.Nodes) > 0 || len(vm.Services) > 0 || vm.OpenClash != nil
}

// frame assembles header, body, device line and footer into the fixed grid.
func frame(body []string, vm ViewModel) []string {
	// 5 border rows + 1 header + 1 device + 2 footer leaves 11 body rows.
	const bodyRows = Rows - 5 - 1 - 1 - 2

	out := make([]string, 0, Rows)
	out = append(out, border())
	out = append(out, content(vm.header()))
	out = append(out, border())
	for i := 0; i < bodyRows; i++ {
		if i < len(body) {
			out = append(out, content(body[i]))
		} else {
			out = append(out, content(""))
		}
	}
	out = append(out, border())
	out = append(out, content(vm.deviceLine()))
	out = append(out, border())
	for _, line := range vm.footer() {
		out = append(out, content(line))
	}
	out = append(out, border())
	return out
}

func border() string { return "+" + strings.Repeat("-", inner) + "+" }

// content wraps one body line in the side borders, forcing it to the exact
// inner width. Sanitising happens here so no upstream string can break the grid
// or inject a control sequence, whatever the caller passed in.
func content(s string) string {
	return "|" + fit(sanitize(s), inner) + "|"
}

// badged right-aligns a status badge at colBadgeEnd on an otherwise finished
// line.
func badged(line string, status protocol.DisplayStatus) string {
	s := string(status)
	if s == "" {
		return line
	}
	return padTo(line, colBadgeEnd-len(s)) + s
}

func (vm ViewModel) header() string {
	line := padTo(" HOMEPI", colHeadNode) + truncName(strings.ToUpper(vm.NodeLabel), maxProviderName)
	line = padTo(line, colHeadPage) + clamp(strings.ToUpper(vm.Page), 10)
	line = padTo(line, colHeadLink) + string(vm.Link)
	return padTo(line, colHeadClock) + vm.Now.Format("15:04")
}

func (vm ViewModel) dataBody() []string {
	if Page(strings.ToUpper(vm.Page)) == PageOpenClash {
		return vm.withRemoteNotice(vm.openClashBody())
	}
	if Page(strings.ToUpper(vm.Page)) == PageAPI {
		return vm.withRemoteNotice(vm.apiBody())
	}
	if vm.RotationEnabled || vm.PageCount > 1 || vm.compactFallback {
		switch Page(strings.ToUpper(vm.Page)) {
		case PageCoding:
			return vm.withRemoteNotice(vm.codingBody())
		case PageHomeLab:
			return vm.withRemoteNotice(vm.homeLabBody())
		case PageServices:
			return vm.withRemoteNotice(vm.servicesBody())
		case PageSystem:
			return vm.withRemoteNotice(vm.systemBody())
		}
	}
	const bodyRows = Rows - 5 - 1 - 1 - 2

	cards, subpage, subpages := codingWindow(vm.Coding, vm.Now, vm.DwellSeconds)
	coding := make([]string, 0, 1+len(cards)*2+1)

	title := " CODING PLANS"
	if subpages > 1 {
		title += " " + itoa(subpage) + "/" + itoa(subpages)
	}
	if label := vm.alertLabel(); label != "" {
		title = padTo(title, colAlertEnd-len(label)) + label
	}
	coding = append(coding, title)
	for _, c := range cards {
		coding = append(coding, c.quotaLines()...)
	}

	if subpages == 1 && len(cards) < 4 {
		coding = append(coding, "")
	}
	api := []string{" API BALANCE"}
	for _, c := range vm.API {
		api = append(api, c.balanceLine())
	}
	// A non-rotating legacy overview has the same fixed body budget as the
	// current page renderer. Keep the Coding section complete instead of
	// rendering a partial API section when four cards require two lines each.
	if len(coding)+len(api) > bodyRows {
		return vm.withRemoteNotice(coding)
	}
	out := append(coding, api...)
	return vm.withRemoteNotice(out)
}

func (vm ViewModel) withRemoteNotice(body []string) []string {
	if vm.RemoteNotice == nil {
		return body
	}
	notice := vm.RemoteNotice
	severity := strings.ToUpper(notice.Severity)
	if severity == "WARNING" {
		severity = "WARN"
	}
	line := padTo(" REMOTE NOTICE", 32) + clamp(severity, 8)
	line = padTo(line, colHeadClock) + vm.Now.Format("15:04")
	seconds := int((notice.ReturnIn + time.Second - 1) / time.Second)
	if seconds < 0 {
		seconds = 0
	}
	rows := []string{
		line,
		" " + notice.Text,
		padTo(" SOURCE "+strings.ToUpper(notice.Source), 32) + fmt.Sprintf("RETURN IN %dS", seconds),
	}
	out := append([]string(nil), body...)
	for len(out) < 3 {
		out = append(out, "")
	}
	copy(out[:3], rows)
	return out
}

func (vm ViewModel) codingBody() []string {
	cards, subpage, subpages := codingPageWindow(vm.Coding, vm.Now, vm.DwellSeconds)
	title := " CODING PLANS"
	if subpages > 1 {
		title += " " + itoa(subpage) + "/" + itoa(subpages)
	}
	if vm.compactFallback {
		title += " | COMPACT FULL"
	}
	if label := vm.alertLabel(); label != "" {
		title = padTo(title, colAlertEnd-len(label)) + label
	}
	out := []string{title, cardDivider}
	for _, card := range cards {
		out = append(out, card.planLines()...)
		out = append(out, cardDivider)
	}
	return out
}

// codingPageWindow paginates the CODING page two three-line cards at a time:
// title + divider + card + divider + card + divider fills ten of the eleven
// body rows. Pages advance on the dwell cycle so no subscription is hidden.
func codingPageWindow(cards []Card, now time.Time, dwellSeconds int) ([]Card, int, int) {
	return window(cards, 2, now, dwellSeconds, func(Card) bool { return false })
}

// codingWindow keeps entire quota cards within the ten rows below the title.
// Pages advance even when a quota is critical, so no subscription is hidden.
func codingWindow(cards []Card, now time.Time, dwellSeconds int) ([]Card, int, int) {
	starts := []int{0}
	rows := 0
	for i, card := range cards {
		height := len(card.quotaLines())
		if rows+height > 10 {
			starts = append(starts, i)
			rows = 0
		}
		rows += height
	}
	if dwellSeconds < MinDwellSeconds || dwellSeconds > MaxDwellSeconds {
		dwellSeconds = 15
	}
	pages := len(starts)
	bucket := now.Unix() / int64(dwellSeconds)
	page := int((bucket%int64(pages) + int64(pages)) % int64(pages))
	end := len(cards)
	if page+1 < pages {
		end = starts[page+1]
	}
	return cards[starts[page]:end], page + 1, pages
}

func (vm ViewModel) apiBody() []string {
	cards, subpage, subpages := apiWindow(vm.API, vm.Now, vm.DwellSeconds)
	title := " API BALANCE"
	if subpages > 1 {
		title += " " + itoa(subpage) + "/" + itoa(subpages)
	}
	out := []string{title}
	for _, card := range cards {
		out = append(out, card.balanceLine())
		if card.ActionHint != "" {
			out = append(out, "   ACTION: "+truncName(card.ActionHint, inner-11))
		}
	}
	if len(vm.API) == 0 {
		out = append(out, "", center("NO API DATA"))
	}
	return out
}

// apiWindow keeps each balance beside its ACTION and fills at most ten body
// rows below the title. Pages advance on dwell so no provider or remedy is hidden.
func apiWindow(cards []Card, now time.Time, dwellSeconds int) ([]Card, int, int) {
	if len(cards) == 0 {
		return nil, 1, 1
	}
	starts := []int{0}
	rows := 0
	for index, card := range cards {
		height := 1
		if card.ActionHint != "" {
			height++
		}
		if rows > 0 && rows+height > 10 {
			starts = append(starts, index)
			rows = 0
		}
		rows += height
	}
	if dwellSeconds < MinDwellSeconds || dwellSeconds > MaxDwellSeconds {
		dwellSeconds = 15
	}
	pages := len(starts)
	bucket := now.Unix() / int64(dwellSeconds)
	page := int((bucket%int64(pages) + int64(pages)) % int64(pages))
	end := len(cards)
	if page+1 < pages {
		end = starts[page+1]
	}
	return cards[starts[page]:end], page + 1, pages
}

func (vm ViewModel) homeLabBody() []string {
	nodes, subpage, subpages := nodeWindow(vm.Nodes, vm.Now, vm.DwellSeconds)
	title := " HOME LAB"
	if subpages > 1 {
		title += " " + itoa(subpage) + "/" + itoa(subpages)
	}
	out := []string{title}
	for _, node := range nodes {
		line := " " + truncName(node.Name, 12)
		line = padTo(line, 14) + "CPU " + percentOrDash(node.CPUPercent)
		line = padTo(line, 26) + "MEM " + percentOrDash(node.MemoryPercent)
		line = padTo(line, 38) + "DISK " + percentOrDash(node.DiskPercent)
		out = append(out, badged(line, node.Status))
		online := "UNKNOWN"
		if node.Online != nil {
			if *node.Online {
				online = "ONLINE"
			} else {
				online = "DOWN"
			}
		}
		out = append(out, "   NET "+rateOrDash(node.NetworkReceiveBPS)+"/"+rateOrDash(node.NetworkTransmitBPS)+"   "+online)
	}
	if len(vm.Nodes) == 0 {
		out = append(out, "", center("NO HOMELAB NODE DATA"))
	}
	return out
}

func (vm ViewModel) servicesBody() []string {
	services, subpage, subpages := serviceWindow(vm.Services, vm.Now, vm.DwellSeconds)
	title := " SERVICES"
	if subpages > 1 {
		title += " " + itoa(subpage) + "/" + itoa(subpages)
	}
	out := []string{title}
	for _, service := range services {
		line := " " + truncName(service.Name, 16)
		if service.Version != "" {
			line = padTo(line, 20) + "V" + clamp(service.Version, 12)
		}
		out = append(out, badged(line, service.Status))
		detail := serviceDetail(service)
		if detail != "" {
			out = append(out, "   "+detail)
		}
	}
	if len(vm.Services) == 0 {
		out = append(out, "", center("NO SERVICE DATA"))
	}
	return out
}

func nodeWindow(nodes []NodeCard, now time.Time, dwellSeconds int) ([]NodeCard, int, int) {
	ordered := append([]NodeCard(nil), nodes...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Status.Critical() && !ordered[j].Status.Critical()
	})
	return window(ordered, 4, now, dwellSeconds, func(card NodeCard) bool { return card.Status.Critical() })
}

func serviceWindow(services []ServiceCard, now time.Time, dwellSeconds int) ([]ServiceCard, int, int) {
	ordered := append([]ServiceCard(nil), services...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Status.Critical() && !ordered[j].Status.Critical()
	})
	return window(ordered, 5, now, dwellSeconds, func(card ServiceCard) bool { return card.Status.Critical() })
}

func window[T any](items []T, pageSize int, now time.Time, dwellSeconds int, critical func(T) bool) ([]T, int, int) {
	if len(items) == 0 {
		return nil, 1, 1
	}
	pages := (len(items) + pageSize - 1) / pageSize
	page := 0
	if pages > 1 && !critical(items[0]) {
		if dwellSeconds < MinDwellSeconds || dwellSeconds > MaxDwellSeconds {
			dwellSeconds = 15
		}
		bucket := now.Unix() / int64(dwellSeconds)
		page = int((bucket%int64(pages) + int64(pages)) % int64(pages))
	}
	start := page * pageSize
	end := min(start+pageSize, len(items))
	return items[start:end], page + 1, pages
}

func (vm ViewModel) systemBody() []string {
	out := []string{" SYSTEM"}
	if vm.Pi.Known {
		out = append(out, fmtLine(" PI TEMP %dC  CPU %d%%  MEM %d%%", vm.Pi.TempC, vm.Pi.CPUPercent, vm.Pi.MemPercent))
	} else {
		out = append(out, " PI HEALTH N/A")
	}
	out = append(out, "", " CONNECTORS")
	for i, connector := range vm.Connectors {
		if i == 5 {
			break
		}
		line := " " + truncName(connector.Name, 20)
		if connector.Failures > 0 {
			line = padTo(line, 28) + itoa(connector.Failures) + " FAIL"
		}
		out = append(out, badged(line, connector.Status))
	}
	return out
}

func percentOrDash(value *int) string {
	if value == nil {
		return "--%"
	}
	return itoa(*value) + "%"
}

func rateOrDash(value *int64) string {
	if value == nil {
		return "--"
	}
	v := *value
	switch {
	case v >= 1_000_000_000:
		return itoa64(v/1_000_000_000) + "G"
	case v >= 1_000_000:
		return itoa64(v/1_000_000) + "M"
	case v >= 1_000:
		return itoa64(v/1_000) + "K"
	default:
		return itoa64(v)
	}
}

func serviceDetail(s ServiceCard) string {
	var parts []string
	if s.FiringAlerts != nil {
		parts = append(parts, itoa(*s.FiringAlerts)+" ALERT")
	}
	if s.EnvironmentsTotal != nil {
		online := "--"
		if s.EnvironmentsOnline != nil {
			online = itoa(*s.EnvironmentsOnline)
		}
		parts = append(parts, "ENV "+online+"/"+itoa(*s.EnvironmentsTotal))
	}
	if s.ContainersRunning != nil {
		parts = append(parts, "RUN "+itoa(*s.ContainersRunning))
	}
	if s.ContainersStopped != nil {
		parts = append(parts, "STOP "+itoa(*s.ContainersStopped))
	}
	if s.ContainersFailed != nil {
		parts = append(parts, "FAIL "+itoa(*s.ContainersFailed))
	}
	if s.Stacks != nil {
		parts = append(parts, "STACK "+itoa(*s.Stacks))
	}
	return strings.Join(parts, "  ")
}

func fmtLine(format string, args ...any) string { return fmt.Sprintf(format, args...) }

func (vm ViewModel) emptyBody() []string {
	return []string{
		"",
		"",
		center("WAITING FOR " + strings.ToUpper(vm.NodeLabel)),
		"",
		center("CHECK homepi-node STATUS ON REMOTE"),
		"",
		center("NO SNAPSHOT RECEIVED"),
	}
}

func (vm ViewModel) alertLabel() string {
	switch {
	case vm.AlertCount <= 0:
		return ""
	case vm.AlertCount == 1:
		return "1 WARN"
	default:
		return itoa(vm.AlertCount) + " WARN"
	}
}

// quotaLines renders a bar, optional monthly usage, and a detail line.
//
// The badge sits on the detail line for a normal card, and on the main line for
// a card whose detail line is a required user action (UI-001 5.2).
func (c Card) quotaLines() []string {
	main := padTo(" ", colName) + padTo(truncName(c.Name, maxProviderName), colBar-colName)
	main += bar(c.PercentLeft) + " " + percentLabel(c.PercentLeft) + " LEFT"
	if c.Estimated {
		main += " EST"
	}

	if c.ActionHint != "" {
		return []string{
			badged(main, c.Status),
			"   ACTION: " + strings.ToUpper(c.ActionHint),
		}
	}

	main = padTo(main, colReset) + c.ResetLabel
	lines := []string{main}
	var monthly []string
	if c.MonthTotalUsed != "" {
		monthly = append(monthly, "TOTAL "+c.MonthTotalUsed)
	}
	if c.MonthCodeUsed != "" {
		monthly = append(monthly, "CODE "+c.MonthCodeUsed)
	}
	if len(monthly) > 0 {
		lines = append(lines, "   MONTH USED: "+strings.Join(monthly, " | "))
	}
	if c.WeeklyOnly {
		// Keep the standard two-line card shape without inventing a 5H metric.
		return append(lines, badged("   5H --", c.Status))
	}

	var detail string
	switch {
	case c.MonthPercentLeft != nil:
		detail = "   5H " + percentLabel(c.PercentLeft) + " | WEEK " +
			percentLabel(c.WeekPercentLeft) + " | MONTH " + percentLabel(c.MonthPercentLeft) + " LEFT"
	case c.WeekPercentLeft != nil:
		detail = "   5H " + percentLabel(c.PercentLeft) + " LEFT | WEEK " +
			percentLabel(c.WeekPercentLeft) + " LEFT"
	case c.ResetLabel == "ROLLING":
		detail = "   5H ROLLING"
	default:
		detail = "   5H " + percentLabel(c.PercentLeft) + " LEFT"
	}
	return append(lines, badged(detail, c.Status))
}

// planLines renders one Phase 3 CODING page card as exactly three lines: a
// name row carrying the primary remaining value and the status badge, a
// full-width bar row with EST and the minute-precision reset countdown, and a
// detail row with the 5H/WK/MO windows plus optional monthly usage.
//
// A card whose detail line is a required user action (UI-001 5.2) replaces the
// bar and detail rows with the action and a blank line, keeping the fixed
// three-line shape the pager relies on.
func (c Card) planLines() []string {
	name := padTo(" "+truncName(c.Name, 16), 18) + percentLabel(c.PercentLeft) + " LEFT"
	name = badged(name, c.Status)

	if c.ActionHint != "" {
		return []string{name, "  ACTION: " + strings.ToUpper(c.ActionHint), ""}
	}

	barLine := " " + barN(c.PercentLeft, wideBarCells)
	if c.Estimated {
		barLine = padTo(barLine, 38) + "EST"
	}
	reset := c.ResetFine
	if reset == "" {
		reset = c.ResetLabel
	}
	if reset != "" {
		barLine = padTo(barLine, 44) + reset
	}

	var detail string
	if c.WeeklyOnly {
		// The only known window is weekly; the bar already shows it and the 5H
		// slot stays a "--" placeholder rather than a fabricated value.
		detail = " 5H -- | WK " + percentLabel(c.PercentLeft) + " | MO " + percentLabel(c.MonthPercentLeft)
	} else {
		detail = " 5H " + percentLabel(c.PercentLeft) + " | WK " + percentLabel(c.WeekPercentLeft) +
			" | MO " + percentLabel(c.MonthPercentLeft)
	}
	var monthly []string
	if c.MonthTotalUsed != "" {
		monthly = append(monthly, "TOT "+c.MonthTotalUsed)
	}
	if c.MonthCodeUsed != "" {
		monthly = append(monthly, "CODE "+c.MonthCodeUsed)
	}
	if len(monthly) > 0 {
		detail += " | USED " + strings.Join(monthly, " ")
	}
	return []string{name, barLine, detail}
}

// balanceLine renders an API-balance card on a single row.
//
// UI-001 4.1 forbids dressing a prepaid balance up as a plan-remaining
// percentage, so this row has no progress bar and always keeps its currency.
func (c Card) balanceLine() string {
	amount := c.Amount
	if amount == "" {
		amount = "--"
	}
	if c.Estimated {
		amount += " EST"
	}
	line := padTo(" ", colName) + truncName(c.Name, maxProviderName+6)
	line += padLeft(amount, colAmountEnd-len(line))
	return badged(line, c.Status)
}

func (vm ViewModel) deviceLine() string {
	temp, cpu, mem := "--", "--", "--"
	if vm.Pi.Known {
		temp, cpu, mem = itoa(vm.Pi.TempC), itoa(vm.Pi.CPUPercent), itoa(vm.Pi.MemPercent)
	}
	line := " PI " + temp + "C"
	line = padTo(line, colDevCPU) + "CPU " + cpu + "%"
	line = padTo(line, colDevMem) + "MEM " + mem + "%"
	line = padTo(line, colDevLAN) + "LAN"
	return badged(line, vm.Pi.LANStatus)
}

func (vm ViewModel) footer() []string {
	var left, right string
	switch {
	case vm.SyncedAgo == nil:
		left, right = " DATA NONE", "RETRYING"
		if vm.RetryIn != nil {
			right = "RETRY IN " + shortDuration(*vm.RetryIn)
		}
	case vm.Link == protocol.LinkOffline:
		left = " DATA STALE " + shortDuration(*vm.SyncedAgo)
		right = "RETRYING"
		if vm.LastSyncAt != nil {
			right = "LAST SYNC " + vm.LastSyncAt.Format("15:04")
		}
	case vm.AlertCount == 1:
		left, right = " 1 WARNING", "SYNCED "+shortDuration(*vm.SyncedAgo)+" AGO"
	case vm.AlertCount > 1:
		left, right = " "+itoa(vm.AlertCount)+" WARNINGS", "SYNCED "+shortDuration(*vm.SyncedAgo)+" AGO"
	default:
		left, right = " ALL OK", "SYNCED "+shortDuration(*vm.SyncedAgo)+" AGO"
	}
	first := padTo(left, colFooterR) + right
	if vm.Link == protocol.LinkOffline && vm.LastSyncAt != nil {
		first = padTo(first, colFooterEnd-len("RETRYING")) + "RETRYING"
	}

	kiosk := vm.KioskLabel
	if kiosk == "" {
		kiosk = "KIOSK LOCKED"
	}
	second := " SOURCE " + truncName(strings.ToUpper(vm.NodeLabel), maxProviderName)
	if vm.RotationEnabled {
		count := vm.PageCount
		if count <= 0 {
			count = 5
		}
		number := vm.PageNumber
		if number <= 0 {
			number = 1
		}
		dwell := vm.DwellSeconds
		if dwell <= 0 {
			dwell = 15
		}
		second = " PAGE " + itoa(number) + "/" + itoa(count)
		second = padTo(second, 17) + "AUTO " + itoa(dwell) + "S"
		second = padTo(second, 34) + "SOURCE " + truncName(strings.ToUpper(vm.NodeLabel), maxProviderName)
		return []string{first, second}
	}
	second = padTo(second, colFootKiosk) + kiosk
	second = padTo(second, colFootVersion) + vm.Version

	return []string{first, second}
}
