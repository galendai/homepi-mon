package guirender

import (
	"errors"

	"github.com/galendai/homepi-mon/internal/displayconfig"
)

// HomeImage is an immutable row-major 64x64 image of little-endian RGB565 pixels.
type HomeImage [displayconfig.HomeImageSize]byte

// HomeFrame contains display-ready content for the 480x320 home screen.
type HomeFrame struct {
	Image           *HomeImage // nil selects the built-in scene
	TitleText       string
	TimeText        string
	DateText        string
	TemperatureText string
	ConditionText   string
	HighText        string
	LowText         string
	HeaderStatus    string
	FooterStatus    string
	PageText        string
	MonitorSource   string
	MonitorDetail   string
	MonitorTone     TokenPlanTone
	WeatherDetail   string
}

// TokenPlanTone selects a semantic color without moving palette decisions into ui.
type TokenPlanTone uint8

const (
	TokenPlanToneDefault TokenPlanTone = iota
	TokenPlanToneOK
	TokenPlanToneWarning
	TokenPlanToneCritical
	TokenPlanToneMuted
	TokenPlanToneInfo
)

const (
	TokenPlanRowCapacity = 6
	APIUsageRowCapacity  = 8
	OpenClashRowCapacity = 10
)

// TokenPlanRowFrame is one provider's remaining quota windows.
type TokenPlanRowFrame struct {
	Name, Status string
	StatusTone   TokenPlanTone
	Windows      [3]TokenPlanWindowFrame
}

type TokenPlanWindowFrame struct {
	Label, Left, Reset string
	Tone               TokenPlanTone
}

// TokenPlanFrame is comparable so the display can suppress unchanged redraws.
type TokenPlanFrame struct {
	TitleText, HeaderStatus, FooterStatus, PageText string
	PlanEmpty                                       string
	Plans                                           [TokenPlanRowCapacity]TokenPlanRowFrame
	PlanCount                                       int
}

// APIUsageRowFrame is one API provider's main balance or cost value.
type APIUsageRowFrame struct {
	Name, StatusText, Currency, Value, Estimate string
	StatusTone                                  TokenPlanTone
	LowBalance                                  bool
}

// APIUsageFrame contains only API values for the third logical page.
type APIUsageFrame struct {
	TitleText, HeaderStatus, FooterStatus, PageText string
	Empty                                           string
	Rows                                            [APIUsageRowCapacity]APIUsageRowFrame
	RowCount                                        int
}

// OpenClashRowFrame is one proxy node's single-line name and ping card.
type OpenClashRowFrame struct {
	Name, Delay string
	Selected    bool
	Tone        TokenPlanTone
}

// OpenClashFrame is comparable so the display can suppress unchanged redraws.
type OpenClashFrame struct {
	TitleText, HeaderStatus, FooterStatus, PageText string
	SubpageText, Empty, OverflowText                string
	Rows                                            [OpenClashRowCapacity]OpenClashRowFrame
	RowCount                                        int
}

// Renderer draws graphical HOME, Token Plan, API Balance, and OpenClash pages or a legacy page.
type Renderer interface {
	DrawHome(HomeFrame) error
	DrawTokenPlan(TokenPlanFrame) error
	DrawAPIUsage(APIUsageFrame) error
	DrawOpenClash(OpenClashFrame) error
	DrawLegacy(string) error
	Close() error
}

var (
	errUnsupported = errors.New("guirender: LVGL framebuffer rendering requires linux with cgo")
	errClosed      = errors.New("guirender: renderer is closed")
)
