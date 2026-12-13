package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
)

// wantTimezoneRegions is list_supported_abbreviations() from
// list_sync/utils/timezone_utils.py, captured from the Python implementation.
// South America is empty and "Z" is Military because of the branch order there.
var wantTimezoneRegions = map[string][]string{
	"North America": {
		"ADT", "AKDT", "AKST", "ART", "AST", "AT", "BOT", "BRST", "BRT", "BST",
		"CDT", "CLST", "CLT", "COT", "CST", "CT", "ECT", "ET", "GFT", "GYT",
		"MDT", "MST", "MT", "NDT", "NST", "O", "P", "PDT", "PET", "PST",
		"PT", "PYST", "PYT", "Q", "R", "S", "SRT", "T", "U", "UYST",
		"UYT", "V", "VET",
	},
	"Europe": {
		"A", "B", "C", "CEST", "CET", "EEST", "EET", "MESZ", "MEZ", "MSD",
		"MSK", "OESZ", "OEZ", "WEST", "WET",
	},
	"Asia": {
		"AFT", "BDT", "CCT", "D", "E", "F", "G", "H", "HKT", "I",
		"ICT", "IDT", "IRDT", "IRST", "IST", "IT", "JDT", "JST", "KDT", "KST",
		"MMT", "MYT", "NPT", "PHT", "PKT", "SGT", "SLST", "WIB", "WIT", "WITA",
	},
	"Australia/New Zealand": {
		"ACDT", "ACST", "AEDT", "AEST", "AET", "AWDT", "AWST", "EDT", "EST", "M",
		"NZDT", "NZST", "WDT",
	},
	"Africa":        {"CAT", "EAT", "SAST", "WAST", "WAT"},
	"South America": {},
	"Pacific": {
		"ChST", "FJST", "FJT", "GST", "HDT", "HST", "K", "L", "SST", "TOST",
		"TOT", "W", "WST", "X", "Y",
	},
	"Military":  {"N", "Z"},
	"Universal": {"GMT", "UTC"},
}

func TestTimezoneSupportedMatchesPython(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/timezone/supported", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	var body struct {
		Success            bool                `json:"success"`
		Regions            map[string][]string `json:"regions"`
		TotalAbbreviations int                 `json:"total_abbreviations"`
		Note               string              `json:"note"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", recorder.Body.String(), err)
	}
	if !body.Success {
		t.Fatal("success = false")
	}
	if body.Note != "Use these abbreviations in the TZ environment variable" {
		t.Fatalf("note = %q", body.Note)
	}
	if body.TotalAbbreviations != 125 {
		t.Fatalf("total_abbreviations = %d, want 125", body.TotalAbbreviations)
	}
	if !reflect.DeepEqual(body.Regions, wantTimezoneRegions) {
		t.Fatalf("regions mismatch\n got: %#v\nwant: %#v", body.Regions, wantTimezoneRegions)
	}
	if body.Regions["South America"] == nil {
		t.Fatal("South America is null, want []")
	}
}

// TestTimezoneSupportedKeyOrder checks the JSON object order, which Python's
// dict literal fixes and encoding/json would otherwise sort alphabetically.
func TestTimezoneSupportedKeyOrder(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/timezone/supported", nil))

	raw := recorder.Body.String()
	top := []string{`"success"`, `"regions"`, `"total_abbreviations"`, `"note"`}
	regions := []string{
		`"North America"`,
		`"Europe"`,
		`"Asia"`,
		`"Australia/New Zealand"`,
		`"Africa"`,
		`"South America"`,
		`"Pacific"`,
		`"Military"`,
		`"Universal"`,
	}
	assertOrder(t, raw, top)
	assertOrder(t, raw, regions)

	if !strings.Contains(raw, `"South America":[]`) {
		t.Fatalf("empty region is not []: %s", raw)
	}
}

func assertOrder(t *testing.T, haystack string, needles []string) {
	t.Helper()
	previous := -1
	for _, needle := range needles {
		index := strings.Index(haystack, needle)
		if index < 0 {
			t.Fatalf("%s missing from %s", needle, haystack)
		}
		if index < previous {
			t.Fatalf("%s is out of order in %s", needle, haystack)
		}
		previous = index
	}
}

func TestTimezoneCurrentEuropeAmsterdam(t *testing.T) {
	t.Setenv("TZ", "Europe/Amsterdam")
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/timezone/current", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["success"] != true {
		t.Fatalf("success = %v", body["success"])
	}
	if body["environment_tz"] != "Europe/Amsterdam" {
		t.Fatalf("environment_tz = %v", body["environment_tz"])
	}
	if body["system_supports_abbreviations"] != true {
		t.Fatalf("system_supports_abbreviations = %v", body["system_supports_abbreviations"])
	}

	zone, ok := body["timezone"].(map[string]any)
	if !ok {
		t.Fatalf("timezone = %#v", body["timezone"])
	}
	if zone["timezone_name"] != "Europe/Amsterdam" {
		t.Fatalf("timezone_name = %v", zone["timezone_name"])
	}
	if zone["utc_offset"] != "+0100" {
		t.Fatalf("utc_offset = %v", zone["utc_offset"])
	}
	if zone["timezone_abbreviation"] != "CET" {
		t.Fatalf("timezone_abbreviation = %v", zone["timezone_abbreviation"])
	}
	if zone["is_dst"] != false {
		t.Fatalf("is_dst = %v", zone["is_dst"])
	}
	currentTime, _ := zone["current_time"].(string)
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{6})?\+01:00$`).MatchString(currentTime) {
		t.Fatalf("current_time = %q", currentTime)
	}
	formatted, _ := zone["formatted_time"].(string)
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d CET$`).MatchString(formatted) {
		t.Fatalf("formatted_time = %q", formatted)
	}
}

func TestTimezoneCurrentDefaultsToUTC(t *testing.T) {
	// An absent TZ reports "Not set"; an explicitly empty one reports "".
	previous, had := os.LookupEnv("TZ")
	if err := os.Unsetenv("TZ"); err != nil {
		t.Fatalf("unset TZ: %v", err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv("TZ", previous)
		}
	})

	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/timezone/current", nil))

	body := decode(t, recorder)
	if body["environment_tz"] != "Not set" {
		t.Fatalf("environment_tz = %v", body["environment_tz"])
	}
	zone := body["timezone"].(map[string]any)
	if zone["timezone_name"] != "UTC" || zone["utc_offset"] != "+0000" || zone["timezone_abbreviation"] != "UTC" {
		t.Fatalf("timezone = %#v", zone)
	}
	if zone["is_dst"] != false {
		t.Fatalf("is_dst = %v", zone["is_dst"])
	}
	if formatted, _ := zone["formatted_time"].(string); !strings.HasSuffix(formatted, " UTC") {
		t.Fatalf("formatted_time = %q", formatted)
	}
}

func TestTimezoneCurrentEmptyTZReportsEmptyEnvironment(t *testing.T) {
	t.Setenv("TZ", "")
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/timezone/current", nil))

	body := decode(t, recorder)
	if body["environment_tz"] != "" {
		t.Fatalf("environment_tz = %v, want \"\"", body["environment_tz"])
	}
	if zone := body["timezone"].(map[string]any); zone["timezone_name"] != "UTC" {
		t.Fatalf("timezone = %#v", zone)
	}
}

func TestTimezoneCurrentNormalizesAbbreviations(t *testing.T) {
	t.Setenv("TZ", "JST")
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/timezone/current", nil))

	zone := decode(t, recorder)["timezone"].(map[string]any)
	if zone["timezone_name"] != "Asia/Tokyo" || zone["utc_offset"] != "+0900" || zone["timezone_abbreviation"] != "JST" {
		t.Fatalf("timezone = %#v", zone)
	}
}

func TestTimezoneCurrentUnknownFallsBackToUTC(t *testing.T) {
	t.Setenv("TZ", "Bogus/Zone")
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/timezone/current", nil))

	zone := decode(t, recorder)["timezone"].(map[string]any)
	if zone["timezone_name"] != "UTC" || zone["utc_offset"] != "+0000" {
		t.Fatalf("timezone = %#v", zone)
	}
}
