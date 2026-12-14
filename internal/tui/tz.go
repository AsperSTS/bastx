package tui

import (
	"fmt"
	"time"
)

var (
	cdmxLoc  = loadCDMX()
	esMonths = [12]string{"Ene", "Feb", "Mar", "Abr", "May", "Jun", "Jul", "Ago", "Sep", "Oct", "Nov", "Dic"}
)

func loadCDMX() *time.Location {
	if loc, err := time.LoadLocation("America/Mexico_City"); err == nil {
		return loc
	}
	return time.FixedZone("CDMX", -6*3600)
}

// NowCDMX returns the current time in America/Mexico_City (UTC-6).
func NowCDMX() time.Time {
	return time.Now().In(cdmxLoc)
}

// ToCDMX converts any time.Time into CDMX timezone.
func ToCDMX(t time.Time) time.Time {
	return t.In(cdmxLoc)
}

// FormatDateES formats a time as "1 Dic 2026" in CDMX timezone.
func FormatDateES(t time.Time) string {
	c := t.In(cdmxLoc)
	return fmt.Sprintf("%d %s %d", c.Day(), esMonths[c.Month()-1], c.Year())
}

// FormatTime12h formats a time as "07:15 PM" in CDMX timezone.
func FormatTime12h(t time.Time) string {
	return t.In(cdmxLoc).Format("03:04 PM")
}

// FormatDateTimeES formats a time as "1 Dic 2026  07:15 PM" in CDMX timezone.
func FormatDateTimeES(t time.Time) string {
	return FormatDateES(t) + "  " + FormatTime12h(t)
}

// FormatClockHMS converts a time to "19:15:04" in CDMX timezone.
func FormatClockHMS(t time.Time) string {
	return t.In(cdmxLoc).Format("15:04:05")
}
