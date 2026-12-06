package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/galendai/homepi-mon/internal/protocol"
)

// TokenPlanCardLimit matches the number of quota cards on one native display page.
const TokenPlanCardLimit = 6

type cardPageChrome struct {
	TitleText    string
	HeaderStatus string
	FooterStatus string
	PageText     string
}

func buildCardPageChrome(vm ViewModel, title string) (cardPageChrome, error) {
	if vm.RemoteNotice != nil {
		return cardPageChrome{}, fmt.Errorf("card page: remote notices use the legacy layout")
	}
	if !vm.hasSnapshot() {
		return cardPageChrome{}, fmt.Errorf("card page: no snapshot uses the legacy empty state")
	}
	headerStatus := sanitize(string(vm.Link))
	if headerStatus == "" {
		headerStatus = string(protocol.LinkWait)
	}
	chrome := cardPageChrome{
		TitleText:    title,
		HeaderStatus: headerStatus,
		FooterStatus: fmt.Sprintf("%d ALERTS | SNAPSHOT --", vm.AlertCount),
		PageText:     strings.TrimLeft(compactRotationLabel(vm), " |"),
	}
	if vm.SyncedAgo != nil {
		age := vm.SyncedAgo.Truncate(time.Minute)
		chrome.FooterStatus = fmt.Sprintf("%d ALERTS | SNAPSHOT %s AGO", vm.AlertCount, shortDuration(age))
	}
	if vm.Link == protocol.LinkOffline {
		chrome.FooterStatus = "OFFLINE | " + chrome.FooterStatus
	}
	if chrome.PageText == "" {
		number, count := vm.PageNumber, vm.PageCount
		if number <= 0 {
			number = 1
		}
		if count <= 0 {
			count = 1
		}
		chrome.PageText = fmt.Sprintf("%d/%d", number, count)
	}
	return chrome, nil
}

// TokenPlanRow contains display-ready quota values for the pixel Token Plan page.
type TokenPlanRow struct {
	Name    string
	Status  protocol.DisplayStatus
	Windows []TokenPlanWindow
}

type TokenPlanWindow struct {
	Label, Left, Reset string
	Status             protocol.DisplayStatus
}

// quotaResetIn rounds up to the next displayed minute or hour so a future
// reset never reads as already due.
func quotaResetIn(at *time.Time, now time.Time) string {
	if at == nil {
		return "--"
	}
	d := at.Sub(now)
	if d <= 0 {
		return "now"
	}
	minutes := int64((d-1)/time.Minute) + 1
	switch {
	case minutes < 60:
		return fmt.Sprintf("%dm", minutes)
	case minutes < 24*60:
		return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
	default:
		hours := (minutes + 59) / 60
		return fmt.Sprintf("%dd %dh", hours/24, hours%24)
	}
}

// TokenPlanModel contains secret-free values for the native Token Plan page.
type TokenPlanModel struct {
	cardPageChrome
	PlanEmpty string
	Plans     []TokenPlanRow
}

func BuildTokenPlanModel(vm ViewModel) (TokenPlanModel, error) {
	chrome, err := buildCardPageChrome(vm, "TOKEN PLAN")
	if err != nil {
		return TokenPlanModel{}, err
	}
	model := TokenPlanModel{
		cardPageChrome: chrome,
		Plans:          make([]TokenPlanRow, 0, len(vm.Coding)),
	}
	for _, card := range vm.Coding {
		if card.ActionHint != "" {
			return TokenPlanModel{}, fmt.Errorf("token plan: %s requires an action row", card.Name)
		}
		name := truncName(card.Name, 16)
		if card.Estimated && card.Status != protocol.DisplayAuth {
			name = truncName(card.Name, 12) + " EST"
		}
		fiveHour, week, month := card.PercentLeft, card.WeekPercentLeft, card.MonthPercentLeft
		if card.WeeklyOnly {
			fiveHour, week = nil, card.PercentLeft
		}
		row := TokenPlanRow{Name: name, Status: card.Status}
		for _, w := range []struct {
			label string
			left  *int
			reset string
		}{
			{"5H", fiveHour, card.FiveHourReset},
			{"Week", week, card.WeekReset},
			{"Month", month, card.MonthReset},
		} {
			if card.Status == protocol.DisplayAuth || (w.reset == "" && (w.left == nil || *w.left < 0)) {
				continue
			}
			left := percentLabel(w.left)
			if len(left) > 4 {
				return TokenPlanModel{}, fmt.Errorf("token plan: %s quota exceeds card value fields", name)
			}
			if w.reset == "" {
				w.reset = "--"
			}
			row.Windows = append(row.Windows, TokenPlanWindow{Label: w.label, Left: left, Reset: w.reset, Status: tokenPlanQuotaStatus(w.left)})
		}
		model.Plans = append(model.Plans, row)
	}
	if len(model.Plans) == 0 {
		model.PlanEmpty = "NO CODING DATA"
	} else if len(model.Plans) > TokenPlanCardLimit {
		plans, page, pages := window(model.Plans, TokenPlanCardLimit, vm.Now, vm.DwellSeconds, func(TokenPlanRow) bool { return false })
		model.Plans = plans
		model.TitleText = fmt.Sprintf("TOKEN PLAN %d/%d", page, pages)
	}
	return model, nil
}

func tokenPlanQuotaStatus(percent *int) protocol.DisplayStatus {
	if percent == nil || *percent < 0 {
		return protocol.DisplayNA
	}
	switch {
	case *percent < 20:
		return protocol.DisplayCrit
	case *percent <= 50:
		return protocol.DisplayWarn
	default:
		return protocol.DisplayOK
	}
}
