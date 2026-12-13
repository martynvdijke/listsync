// Timezone metadata: GET /api/timezone/supported and GET /api/timezone/current.
//
// Both routes port list_sync/web/routers/system.py, which is a thin wrapper
// over list_sync/utils/timezone_utils.py:
//
//   - supported returns list_supported_abbreviations(), i.e. every abbreviation
//     grouped by continent (regions keep Python's insertion order);
//   - current returns get_current_timezone_info(), which reads TZ from the
//     environment and never consults the stored `timezone` setting.
//
// The abbreviation -> zone mapping lives in internal/validate. NormalizeTimezone
// checks tzdata before the abbreviation table, so a name that also exists as a
// zone file (EST, MST, HST, CET, EET, WET) would resolve to itself rather than
// to the table's value. Lower-casing the input skips that shortcut: no tzdata
// name is lower-case, so the lookup always lands on the abbreviation table -
// which is what Python's grouping reads. "ChST" is the one mixed-case key and
// is handled explicitly.
package api

import (
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/validate"
)

// timezoneAbbreviationNames is the effective key set of Python's
// TIMEZONE_ABBREVIATIONS (duplicate keys already collapsed). The zone values
// stay in internal/validate and are resolved through NormalizeTimezone; only
// the names are repeated here, because that map is unexported.
var timezoneAbbreviationNames = []string{
	"A", "ACDT", "ACST", "ADT", "AEDT", "AEST", "AET", "AFT", "AKDT", "AKST",
	"ART", "AST", "AT", "AWDT", "AWST", "B", "BDT", "BOT", "BRST", "BRT",
	"BST", "C", "CAT", "CCT", "CDT", "CEST", "CET", "CLST", "CLT", "COT",
	"CST", "CT", "ChST", "D", "E", "EAT", "ECT", "EDT", "EEST", "EET",
	"EST", "ET", "F", "FJST", "FJT", "G", "GFT", "GMT", "GST", "GYT",
	"H", "HDT", "HKT", "HST", "I", "ICT", "IDT", "IRDT", "IRST", "IST",
	"IT", "JDT", "JST", "K", "KDT", "KST", "L", "M", "MDT", "MESZ",
	"MEZ", "MMT", "MSD", "MSK", "MST", "MT", "MYT", "N", "NDT", "NPT",
	"NST", "NZDT", "NZST", "O", "OESZ", "OEZ", "P", "PDT", "PET", "PHT",
	"PKT", "PST", "PT", "PYST", "PYT", "Q", "R", "S", "SAST", "SGT",
	"SLST", "SRT", "SST", "T", "TOST", "TOT", "U", "UTC", "UYST", "UYT",
	"V", "VET", "W", "WAST", "WAT", "WDT", "WEST", "WET", "WIB", "WIT",
	"WITA", "WST", "X", "Y", "Z",
}

// timezoneRegions is the `regions` object. It is a struct so the JSON key
// order matches Python's dict literal instead of encoding/json's alphabetical
// map order.
type timezoneRegions struct {
	NorthAmerica        []string `json:"North America"`
	Europe              []string `json:"Europe"`
	Asia                []string `json:"Asia"`
	AustraliaNewZealand []string `json:"Australia/New Zealand"`
	Africa              []string `json:"Africa"`
	SouthAmerica        []string `json:"South America"`
	Pacific             []string `json:"Pacific"`
	Military            []string `json:"Military"`
	Universal           []string `json:"Universal"`
}

func (r timezoneRegions) all() [][]string {
	return [][]string{
		r.NorthAmerica,
		r.Europe,
		r.Asia,
		r.AustraliaNewZealand,
		r.Africa,
		r.SouthAmerica,
		r.Pacific,
		r.Military,
		r.Universal,
	}
}

func (r timezoneRegions) total() int {
	total := 0
	for _, names := range r.all() {
		total += len(names)
	}
	return total
}

type timezoneSupportedBody struct {
	Success            bool            `json:"success"`
	Regions            timezoneRegions `json:"regions"`
	TotalAbbreviations int             `json:"total_abbreviations"`
	Note               string          `json:"note"`
}

type timezoneInfo struct {
	TimezoneName         string `json:"timezone_name"`
	CurrentTime          string `json:"current_time"`
	UTCOffset            string `json:"utc_offset"`
	TimezoneAbbreviation string `json:"timezone_abbreviation"`
	IsDST                bool   `json:"is_dst"`
	FormattedTime        string `json:"formatted_time"`
}

type timezoneCurrentBody struct {
	Success                     bool         `json:"success"`
	Timezone                    timezoneInfo `json:"timezone"`
	EnvironmentTZ               string       `json:"environment_tz"`
	SystemSupportsAbbreviations bool         `json:"system_supports_abbreviations"`
}

// handleTimezoneSupported serves GET /api/timezone/supported.
func (s *server) handleTimezoneSupported(w http.ResponseWriter, _ *http.Request) {
	regions := supportedTimezoneRegions()
	writeJSON(w, http.StatusOK, timezoneSupportedBody{
		Success:            true,
		Regions:            regions,
		TotalAbbreviations: regions.total(),
		Note:               "Use these abbreviations in the TZ environment variable",
	})
}

// handleTimezoneCurrent serves GET /api/timezone/current.
func (s *server) handleTimezoneCurrent(w http.ResponseWriter, _ *http.Request) {
	now := time.Now()
	name := normalizeTimezoneName(os.Getenv("TZ"))
	location, err := time.LoadLocation(name)
	if err != nil {
		name = "UTC"
		location = time.UTC
	}
	local := now.In(location)
	abbreviation, _ := local.Zone()

	// Python's os.getenv("TZ", "Not set") returns "Not set" only when the
	// variable is absent; an explicitly empty TZ stays empty.
	environmentTZ := "Not set"
	if value, present := os.LookupEnv("TZ"); present {
		environmentTZ = value
	}

	writeJSON(w, http.StatusOK, timezoneCurrentBody{
		Success: true,
		Timezone: timezoneInfo{
			TimezoneName:         name,
			CurrentTime:          pythonISOTime(local),
			UTCOffset:            local.Format("-0700"),
			TimezoneAbbreviation: abbreviation,
			IsDST:                local.IsDST(),
			FormattedTime:        local.Format("2006-01-02 15:04:05 MST"),
		},
		EnvironmentTZ:               environmentTZ,
		SystemSupportsAbbreviations: true,
	})
}

// supportedTimezoneRegions reproduces list_supported_abbreviations, including
// its branch order: the America/ test runs before the single-letter and
// Universal tests, which is why South America is always empty and "Z" is
// Military rather than Universal.
func supportedTimezoneRegions() timezoneRegions {
	northAmerica := make(map[string]struct{})
	europe := make(map[string]struct{})
	asia := make(map[string]struct{})
	australiaNewZealand := make(map[string]struct{})
	africa := make(map[string]struct{})
	southAmerica := make(map[string]struct{})
	pacific := make(map[string]struct{})
	military := make(map[string]struct{})
	universal := make(map[string]struct{})

	for _, name := range timezoneAbbreviationNames {
		zone, ok := timezoneZoneForAbbreviation(name)
		if !ok {
			continue
		}
		switch {
		case strings.HasPrefix(zone, "America/"):
			northAmerica[name] = struct{}{}
		case strings.HasPrefix(zone, "Europe/"):
			europe[name] = struct{}{}
		case strings.HasPrefix(zone, "Asia/"):
			asia[name] = struct{}{}
		case strings.HasPrefix(zone, "Australia/"), strings.HasPrefix(zone, "Pacific/Auckland"):
			australiaNewZealand[name] = struct{}{}
		case strings.HasPrefix(zone, "Africa/"):
			africa[name] = struct{}{}
		case strings.HasPrefix(zone, "Pacific/"):
			pacific[name] = struct{}{}
		case len(name) == 1:
			military[name] = struct{}{}
		case name == "UTC", name == "GMT", name == "Z":
			universal[name] = struct{}{}
		case strings.Contains(zone, "America/Argentina"),
			strings.Contains(zone, "America/Sao_Paulo"),
			strings.Contains(zone, "America/Santiago"):
			southAmerica[name] = struct{}{}
		default:
			universal[name] = struct{}{}
		}
	}

	return timezoneRegions{
		NorthAmerica:        sortedNames(northAmerica),
		Europe:              sortedNames(europe),
		Asia:                sortedNames(asia),
		AustraliaNewZealand: sortedNames(australiaNewZealand),
		Africa:              sortedNames(africa),
		SouthAmerica:        sortedNames(southAmerica),
		Pacific:             sortedNames(pacific),
		Military:            sortedNames(military),
		Universal:           sortedNames(universal),
	}
}

// timezoneZoneForAbbreviation resolves one table name to its zone.
func timezoneZoneForAbbreviation(name string) (string, bool) {
	// NormalizeTimezone upper-cases the lookup, so the mixed-case "ChST" key
	// is unreachable there; it is the only key with that shape.
	if name == "ChST" {
		return "Pacific/Guam", true
	}
	zone, err := validate.NormalizeTimezone(strings.ToLower(name))
	if err != nil {
		return "", false
	}
	return zone, true
}

func sortedNames(set map[string]struct{}) []string {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// normalizeTimezoneName mirrors get_timezone_from_env: TZ (default UTC),
// normalised, falling back to UTC when it is not understood.
func normalizeTimezoneName(value string) string {
	if value == "" {
		value = "UTC"
	}
	zone, err := validate.NormalizeTimezone(value)
	if err != nil {
		return "UTC"
	}
	return zone
}

// pythonISOTime formats like datetime.isoformat(): microseconds only when they
// are non-zero, and a colon in the UTC offset.
func pythonISOTime(value time.Time) string {
	if value.Nanosecond()/1000 == 0 {
		return value.Format("2006-01-02T15:04:05-07:00")
	}
	return value.Format("2006-01-02T15:04:05.000000-07:00")
}
