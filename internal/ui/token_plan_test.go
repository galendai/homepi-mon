package ui_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/galendai/homepi-mon/internal/decimal"
	"github.com/galendai/homepi-mon/internal/protocol"
	"github.com/galendai/homepi-mon/internal/ui"
)

func TestTokenPlanModelPreservesQuotaMeaning(t *testing.T) {
	vm := baseModel()
	vm.HasSnapshot = true
	vm.RotationEnabled = true
	vm.PageNumber, vm.PageCount, vm.DwellSeconds = 2, 6, 30
	age := 65 * time.Second
	vm.SyncedAgo = &age
	vm.Coding = append(vm.Coding, ui.Card{
		Name: "Grok", PercentLeft: pct(42), WeeklyOnly: true, Estimated: true,
		ResetLabel: "RESET 4D", Status: protocol.DisplayOK,
	})

	model, err := ui.BuildTokenPlanModel(vm)
	if err != nil {
		t.Fatal(err)
	}
	if len(model.Plans) != 4 {
		t.Fatalf("plans=%d", len(model.Plans))
	}
	miniMax := model.Plans[1]
	if miniMax.Name != "MiniMax" || miniMax.PrimaryLabel != "5H LEFT" || miniMax.PrimaryValue != "68%" ||
		miniMax.FiveHour != "68%" || miniMax.Week != "--" || miniMax.Month != "--" || miniMax.Reset != "2H" ||
		miniMax.PrimaryStatus != protocol.DisplayOK || miniMax.FiveHourStatus != protocol.DisplayOK ||
		miniMax.WeekStatus != protocol.DisplayNA {
		t.Fatalf("MiniMax quota changed meaning: %+v", miniMax)
	}
	weekly := model.Plans[3]
	if weekly.Name != "Grok EST" || weekly.PrimaryLabel != "WEEK LEFT" || weekly.PrimaryValue != "42%" ||
		weekly.PrimaryStatus != protocol.DisplayWarn || weekly.FiveHour != "--" || weekly.Week != "42%" ||
		weekly.FiveHourStatus != protocol.DisplayNA || weekly.WeekStatus != protocol.DisplayWarn {
		t.Fatalf("weekly-only quota changed windows: %+v", weekly)
	}
	if model.TitleText != "TOKEN PLAN" || model.FooterStatus != "1 ALERTS | SNAPSHOT 1M AGO" || model.PageText != "2/6 AUTO 30S" {
		t.Fatalf("unexpected page status: %+v", model)
	}
}

func TestTokenPlanModelUsesMonthlyAsLastPrimaryFallback(t *testing.T) {
	vm := baseModel()
	vm.HasSnapshot = true
	vm.Coding = []ui.Card{{Name: "Monthly", MonthPercentLeft: pct(73), Status: protocol.DisplayOK}}
	model, err := ui.BuildTokenPlanModel(vm)
	if err != nil {
		t.Fatal(err)
	}
	if len(model.Plans) != 1 || model.Plans[0].PrimaryLabel != "MONTH LEFT" ||
		model.Plans[0].PrimaryValue != "73%" || model.Plans[0].PrimaryStatus != protocol.DisplayOK ||
		model.Plans[0].MonthStatus != protocol.DisplayOK ||
		model.Plans[0].FiveHour != "--" || model.Plans[0].Week != "--" {
		t.Fatalf("monthly-only primary = %+v", model.Plans)
	}
}

func TestTokenPlanModelSkipsNegativeWindowsWhenChoosingPrimary(t *testing.T) {
	negative, weekly, monthly := -1, 42, 73
	vm := baseModel()
	vm.HasSnapshot = true
	vm.Coding = []ui.Card{{
		Name: "Mixed", PercentLeft: &negative, WeekPercentLeft: &weekly, Status: protocol.DisplayOK,
	}}
	model, err := ui.BuildTokenPlanModel(vm)
	if err != nil {
		t.Fatal(err)
	}
	if model.Plans[0].PrimaryLabel != "WEEK LEFT" || model.Plans[0].PrimaryValue != "42%" ||
		model.Plans[0].FiveHour != "--" || model.Plans[0].FiveHourStatus != protocol.DisplayNA {
		t.Fatalf("negative 5-hour hid the weekly value: %+v", model.Plans)
	}
	vm.Coding = []ui.Card{{
		Name: "Monthly", WeeklyOnly: true, PercentLeft: &negative, MonthPercentLeft: &monthly,
		Status: protocol.DisplayOK,
	}}
	model, err = ui.BuildTokenPlanModel(vm)
	if err != nil {
		t.Fatal(err)
	}
	if model.Plans[0].PrimaryLabel != "MONTH LEFT" || model.Plans[0].PrimaryValue != "73%" ||
		model.Plans[0].PrimaryStatus != protocol.DisplayOK {
		t.Fatalf("negative weekly hid the monthly value: %+v", model.Plans)
	}
	vm.Coding = []ui.Card{{
		Name: "Unavailable", PercentLeft: &negative, WeekPercentLeft: &negative, MonthPercentLeft: &negative,
		Status: protocol.DisplayOK,
	}}
	model, err = ui.BuildTokenPlanModel(vm)
	if err != nil {
		t.Fatal(err)
	}
	if model.Plans[0].PrimaryLabel != "5H LEFT" || model.Plans[0].PrimaryValue != "--" ||
		model.Plans[0].PrimaryStatus != protocol.DisplayNA {
		t.Fatalf("fully unavailable primary was fabricated: %+v", model.Plans)
	}
}
func TestTokenPlanModelRejectsContentThatNeedsLegacyLayout(t *testing.T) {
	tests := map[string]func(*ui.ViewModel){
		"no snapshot": func(vm *ui.ViewModel) {
			vm.HasSnapshot = false
			vm.Coding, vm.API = nil, nil
		},
		"plan action": func(vm *ui.ViewModel) {
			vm.Coding[0].ActionHint = "re-authenticate on DEV-MAC"
		},
		"wide five-hour quota": func(vm *ui.ViewModel) {
			vm.Coding[0].PercentLeft = pct(100000)
		},
		"wide monthly quota": func(vm *ui.ViewModel) {
			vm.Coding[0].MonthPercentLeft = pct(1000000)
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			vm := baseModel()
			vm.HasSnapshot = true
			mutate(&vm)
			if _, err := ui.BuildTokenPlanModel(vm); err == nil {
				t.Fatal("legacy-only content was accepted")
			}
		})
	}

	vm := emptyModel()
	vm.HasSnapshot = true
	model, err := ui.BuildTokenPlanModel(vm)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(model.PlanEmpty, "NO CODING DATA") {
		t.Fatalf("empty data was not explicit: %+v", model)
	}
}

func TestTokenPlanModelIgnoresAPIOnlyFallbacks(t *testing.T) {
	vm := baseModel()
	vm.HasSnapshot = true
	vm.API[0].ActionHint = "update API key on DEV-MAC"
	vm.API[0].Amount = "CNY 12345678901234567890"
	if _, err := ui.BuildTokenPlanModel(vm); err != nil {
		t.Fatalf("API-only content blocked Token Plan: %v", err)
	}
}

func TestTokenPlanTitleDoesNotUseNodeLabel(t *testing.T) {
	vm := baseModel()
	vm.HasSnapshot = true
	vm.NodeLabel = strings.Repeat("W", 64)
	model, err := ui.BuildTokenPlanModel(vm)
	if err != nil {
		t.Fatal(err)
	}
	if model.TitleText != "TOKEN PLAN" {
		t.Fatalf("Token Plan title = %q", model.TitleText)
	}
}

func TestAntigravityPoolsRenderIndependently(t *testing.T) {
	now := at("14:32")
	gemini, claude, limit := decimal.New(84, 0), decimal.New(32, 0), decimal.New(100, 0)
	snapshot := &protocol.MetricSnapshot{GeneratedAt: now, Metrics: []protocol.ProviderMetric{
		{ID: "agy-main.claude", Provider: "antigravity", DisplayName: "AGY Claude", Group: ui.GroupCoding,
			Order: 25, MetricKind: protocol.KindQuota, Unit: "percent", Value: &claude, Limit: &limit,
			Window: protocol.WindowWeekly, Status: protocol.StatusOK, ObservedAt: now, Precision: protocol.PrecisionVerified},
		{ID: "agy-main.gemini", Provider: "antigravity", DisplayName: "AGY Gemini", Group: ui.GroupCoding,
			Order: 24, MetricKind: protocol.KindQuota, Unit: "percent", Value: &gemini, Limit: &limit,
			Window: protocol.WindowRolling5h, Status: protocol.StatusOK, ObservedAt: now, Precision: protocol.PrecisionVerified},
	}}
	opts := ui.BuildOptions{Now: now, Connected: true, RotationEnabled: true, FallbackNodeLabel: "DEV-MAC"}
	for _, window := range []protocol.Window{protocol.WindowWeekly, protocol.WindowRolling5h} {
		snapshot.Metrics[0].Window = window
		vm := ui.Build(snapshot, opts)
		if len(vm.Coding) != 2 || vm.Coding[0].Name != "AGY Gemini" || vm.Coding[1].Name != "AGY Claude" {
			t.Fatalf("coding cards for %s = %+v", window, vm.Coding)
		}
		lines := ui.Render(vm)
		for name, value := range map[string]string{"AGY Gemini": "84% LEFT", "AGY Claude": "32% LEFT"} {
			i := findLineContaining(lines, name)
			if i < 0 || !strings.Contains(lines[i], value) {
				t.Fatalf("missing %s on %s card:\n%s", value, name, strings.Join(lines, "\n"))
			}
		}
		model, err := ui.BuildTokenPlanModel(vm)
		if err != nil || len(model.Plans) != 2 {
			t.Fatalf("Token Plan for %s = %+v, %v", window, model.Plans, err)
		}
		first, second := model.Plans[0], model.Plans[1]
		if first.Name != "AGY Gemini" || first.FiveHour != "84%" || first.Week != "--" ||
			second.Name != "AGY Claude" || second.PrimaryValue != "32%" ||
			(window == protocol.WindowWeekly && (second.FiveHour != "--" || second.Week != "32%")) ||
			(window == protocol.WindowRolling5h && (second.FiveHour != "32%" || second.Week != "--")) {
			t.Fatalf("Token Plan for %s = %+v", window, model.Plans)
		}
	}
	snapshot.Metrics[0].ErrorClass, snapshot.Metrics[0].Status = protocol.ErrAuth, protocol.StatusError
	vm := ui.Build(snapshot, opts)
	card := vm.Coding[1]
	if card.Status != protocol.DisplayAuth || card.ActionHint != "sign in via Antigravity on DEV-MAC" ||
		card.PercentLeft != nil || card.WeekPercentLeft != nil || card.MonthPercentLeft != nil {
		t.Fatalf("auth card = %+v", card)
	}
	frame := ui.RenderString(vm)
	if strings.Contains(frame, "32%") || !strings.Contains(frame, "84% LEFT") || !strings.Contains(frame, strings.ToUpper(card.ActionHint)) {
		t.Fatalf("auth frame:\n%s", frame)
	}
}

func TestTokenPlanModelPaginatesAtSixCards(t *testing.T) {
	for _, count := range []int{6, 7, 8} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			vm := baseModel()
			vm.Coding = make([]ui.Card, count)
			for i := range vm.Coding {
				vm.Coding[i] = ui.Card{Name: fmt.Sprintf("Plan %d", i+1), PercentLeft: pct(i)}
			}
			vm.DwellSeconds = 30
			for tick := 0; tick < 3; tick++ {
				vm.Now = time.Unix(int64(tick*vm.DwellSeconds), 0)
				model, err := ui.BuildTokenPlanModel(vm)
				if err != nil {
					t.Fatal(err)
				}
				title, start, end := "TOKEN PLAN", 0, 6
				if count > 6 {
					page := tick % 2
					title = fmt.Sprintf("TOKEN PLAN %d/2", page+1)
					if page == 1 {
						start, end = 6, count
					}
				}
				if model.TitleText != title || len(model.Plans) != end-start {
					t.Fatalf("tick %d: %q (%d rows), want %q (%d rows)", tick, model.TitleText, len(model.Plans), title, end-start)
				}
				for i, row := range model.Plans {
					if row.Name != vm.Coding[start+i].Name {
						t.Fatalf("tick %d, row %d = %q, want %q", tick, i, row.Name, vm.Coding[start+i].Name)
					}
				}
			}
		})
	}
}
