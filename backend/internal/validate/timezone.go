package validate

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// timezoneAbbreviations ports the effective contents of TIMEZONE_ABBREVIATIONS
// from timezone_utils.py.
//
// The Python literal defines several keys more than once; Python keeps the last
// assignment, and these are those last values. A Go map literal cannot hold the
// duplicates, so they were resolved here - do not "fix" them to the first or
// most obvious meaning:
//
//	EST -> Australia/Sydney    (earlier: America/New_York)
//	EDT -> Australia/Sydney    (earlier: America/New_York)
//	CST -> America/Mexico_City (earlier: America/Chicago, Asia/Shanghai, Australia/Adelaide)
//	CDT -> America/Mexico_City (earlier: America/Chicago, Australia/Adelaide)
//	MST -> America/Mazatlan    (earlier: America/Denver, Asia/Kuala_Lumpur)
//	MDT -> America/Mazatlan    (earlier: America/Denver)
//	PST -> America/Tijuana     (earlier: America/Los_Angeles, Asia/Manila)
//	PDT -> America/Tijuana     (earlier: America/Los_Angeles)
//	AST -> America/Halifax     (earlier: America/Puerto_Rico, Asia/Dubai)
//	ADT -> America/Halifax     (earlier: America/Puerto_Rico)
//	NST -> America/St_Johns    (redefined with the same value)
//	BST -> America/Sao_Paulo   (earlier: Europe/London, Asia/Dhaka)
//	IST -> Asia/Jerusalem      (earlier: Europe/Dublin, Asia/Kolkata)
//	IT  -> Asia/Tehran         (earlier: Asia/Kolkata)
//	GST -> Pacific/Guam        (earlier: Asia/Dubai)
//	SST -> Pacific/Samoa       (earlier: Asia/Singapore)
//	WST -> Pacific/Samoa       (earlier: Australia/Perth)
//	Z   -> UTC                 (redefined with the same value)
//
// "ChST" keeps the mixed case the Python literal has. It is therefore
// unreachable through the upper-cased lookup, exactly as in Python.
var timezoneAbbreviations = map[string]string{
	"A":    "Europe/Paris",
	"ACDT": "Australia/Adelaide",
	"ACST": "Australia/Adelaide",
	"ADT":  "America/Halifax",
	"AEDT": "Australia/Sydney",
	"AEST": "Australia/Sydney",
	"AET":  "Australia/Sydney",
	"AFT":  "Asia/Kabul",
	"AKDT": "America/Anchorage",
	"AKST": "America/Anchorage",
	"ART":  "America/Argentina/Buenos_Aires",
	"AST":  "America/Halifax",
	"AT":   "America/Anchorage",
	"AWDT": "Australia/Perth",
	"AWST": "Australia/Perth",
	"B":    "Europe/Athens",
	"BDT":  "Asia/Dhaka",
	"BOT":  "America/La_Paz",
	"BRST": "America/Sao_Paulo",
	"BRT":  "America/Sao_Paulo",
	"BST":  "America/Sao_Paulo",
	"C":    "Europe/Moscow",
	"CAT":  "Africa/Harare",
	"CCT":  "Asia/Shanghai",
	"CDT":  "America/Mexico_City",
	"CEST": "Europe/Berlin",
	"CET":  "Europe/Berlin",
	"ChST": "Pacific/Guam",
	"CLST": "America/Santiago",
	"CLT":  "America/Santiago",
	"COT":  "America/Bogota",
	"CST":  "America/Mexico_City",
	"CT":   "America/Chicago",
	"D":    "Asia/Dubai",
	"E":    "Asia/Karachi",
	"EAT":  "Africa/Nairobi",
	"ECT":  "America/Guayaquil",
	"EDT":  "Australia/Sydney",
	"EEST": "Europe/Athens",
	"EET":  "Europe/Athens",
	"EST":  "Australia/Sydney",
	"ET":   "America/New_York",
	"F":    "Asia/Dhaka",
	"FJT":  "Pacific/Fiji",
	"FJST": "Pacific/Fiji",
	"G":    "Asia/Bangkok",
	"GFT":  "America/Cayenne",
	"GMT":  "GMT",
	"GST":  "Pacific/Guam",
	"GYT":  "America/Guyana",
	"H":    "Asia/Shanghai",
	"HDT":  "Pacific/Honolulu",
	"HKT":  "Asia/Hong_Kong",
	"HST":  "Pacific/Honolulu",
	"I":    "Asia/Tokyo",
	"ICT":  "Asia/Bangkok",
	"IDT":  "Asia/Jerusalem",
	"IRDT": "Asia/Tehran",
	"IRST": "Asia/Tehran",
	"IST":  "Asia/Jerusalem",
	"IT":   "Asia/Tehran",
	"JDT":  "Asia/Tokyo",
	"JST":  "Asia/Tokyo",
	"K":    "Pacific/Guam",
	"KDT":  "Asia/Seoul",
	"KST":  "Asia/Seoul",
	"L":    "Pacific/Noumea",
	"M":    "Pacific/Auckland",
	"MDT":  "America/Mazatlan",
	"MESZ": "Europe/Berlin",
	"MEZ":  "Europe/Berlin",
	"MMT":  "Asia/Yangon",
	"MSD":  "Europe/Moscow",
	"MSK":  "Europe/Moscow",
	"MST":  "America/Mazatlan",
	"MT":   "America/Denver",
	"MYT":  "Asia/Kuala_Lumpur",
	"N":    "Atlantic/Azores",
	"NDT":  "America/St_Johns",
	"NPT":  "Asia/Kathmandu",
	"NST":  "America/St_Johns",
	"NZDT": "Pacific/Auckland",
	"NZST": "Pacific/Auckland",
	"O":    "America/Noronha",
	"OESZ": "Europe/Athens",
	"OEZ":  "Europe/Athens",
	"P":    "America/Sao_Paulo",
	"PDT":  "America/Tijuana",
	"PET":  "America/Lima",
	"PHT":  "Asia/Manila",
	"PKT":  "Asia/Karachi",
	"PST":  "America/Tijuana",
	"PT":   "America/Los_Angeles",
	"PYST": "America/Asuncion",
	"PYT":  "America/Asuncion",
	"Q":    "America/Halifax",
	"R":    "America/New_York",
	"S":    "America/Chicago",
	"SAST": "Africa/Johannesburg",
	"SGT":  "Asia/Singapore",
	"SLST": "Asia/Colombo",
	"SRT":  "America/Paramaribo",
	"SST":  "Pacific/Samoa",
	"T":    "America/Denver",
	"TOST": "Pacific/Tongatapu",
	"TOT":  "Pacific/Tongatapu",
	"U":    "America/Los_Angeles",
	"UTC":  "UTC",
	"UYST": "America/Montevideo",
	"UYT":  "America/Montevideo",
	"V":    "America/Anchorage",
	"VET":  "America/Caracas",
	"W":    "Pacific/Honolulu",
	"WAST": "Africa/Lagos",
	"WAT":  "Africa/Lagos",
	"WDT":  "Australia/Perth",
	"WEST": "Europe/London",
	"WET":  "Europe/London",
	"WIB":  "Asia/Jakarta",
	"WIT":  "Asia/Jayapura",
	"WITA": "Asia/Makassar",
	"WST":  "Pacific/Samoa",
	"X":    "Pacific/Midway",
	"Y":    "Pacific/Kwajalein",
	"Z":    "UTC",
}

// offsetPattern is Python's r"^(UTC|GMT)([+-])(\d{1,2})(?::(\d{2}))?$". RE2
// has no non-capturing groups, so the ":MM" part is a capturing group; the
// minutes are the last submatch.
var offsetPattern = regexp.MustCompile(`^(UTC|GMT)([+-])([0-9]{1,2})(:([0-9]{2}))?$`)

// NormalizeTimezone mirrors Python's normalize_timezone_input with no region
// hint: it returns a valid zone name, or an error whose message mirrors the
// Python ValueError.
func NormalizeTimezone(input string) (string, error) {
	// Empty input is checked before trimming, exactly as in Python, so a
	// whitespace-only string does not take this branch.
	if input == "" {
		return "UTC", nil
	}

	original := strings.TrimSpace(input)
	upper := strings.ToUpper(original)

	// If it is already a valid zone name, return it as-is (case preserved).
	if zoneExists(original) {
		return original, nil
	}

	// Handle UTC/GMT offset formats (e.g. "UTC+1", "GMT-5", "UTC+5:30").
	// Note: Etc/GMT has REVERSED signs! GMT+1 (ahead) = Etc/GMT-1
	if match := offsetPattern.FindStringSubmatch(upper); match != nil {
		sign := match[2]
		hours, _ := strconv.Atoi(match[3])
		minutes := 0
		if match[5] != "" {
			minutes, _ = strconv.Atoi(match[5])
		}

		if hours > 14 || (hours == 14 && minutes > 0) {
			return "", fmt.Errorf("Invalid timezone offset: %s. Offset must be between -14:00 and +14:00", original)
		}

		if minutes != 0 && minutes != 30 && minutes != 45 {
			return "", fmt.Errorf("Invalid timezone offset: %s. Minutes must be 00, 30, or 45", original)
		}

		// Simple hour offsets use Etc/GMT (reversed sign!).
		if minutes == 0 {
			reversed := "-"
			if sign == "-" {
				reversed = "+"
			}
			etcZone := "Etc/GMT" + reversed + strconv.Itoa(hours)
			if zoneExists(etcZone) {
				return etcZone, nil
			}
		}

		// For offsets with minutes, or when Etc/GMT does not exist, the offset
		// is silently discarded and UTC is used.
		return "UTC", nil
	}

	// Known abbreviation.
	if zone, ok := timezoneAbbreviations[upper]; ok {
		return zone, nil
	}

	// Common variations, first one that loads wins.
	for _, variation := range timezoneVariations(upper) {
		if zoneExists(variation) {
			return variation, nil
		}
	}

	return "", errors.New(unknownTimezoneMessage(original, upper))
}

// zoneExists reports whether tzdata knows name. Go's LoadLocation treats ""
// and "Local" specially instead of failing; Python's ZoneInfo does not, so
// those are excluded to keep the mapping faithful.
func zoneExists(name string) bool {
	if name == "" || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// timezoneVariations mirrors the Python variations list, in the same order.
func timezoneVariations(upper string) []string {
	return []string{
		strings.ReplaceAll(upper, "_", "/"),
		strings.ReplaceAll(upper, "-", "/"),
		"America/" + upper,
		"Europe/" + upper,
		"Asia/" + upper,
		"Australia/" + upper,
		"Pacific/" + upper,
		"Africa/" + upper,
	}
}

// unknownTimezoneMessage reproduces the leading text of Python's ValueError,
// plus a "Did you mean" hint. Python's hint follows dict insertion order; the
// exact list is not part of the contract, so a sorted, deterministic list is
// used here instead.
func unknownTimezoneMessage(original, upper string) string {
	prefix := upper
	if len(prefix) > 2 {
		prefix = prefix[:2]
	}

	keys := make([]string, 0, len(timezoneAbbreviations))
	for key := range timezoneAbbreviations {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	suggestions := make([]string, 0, 5)
	for _, key := range keys {
		if strings.HasPrefix(key, prefix) || strings.Contains(key, prefix) {
			suggestions = append(suggestions, key)
			if len(suggestions) == 5 {
				break
			}
		}
	}

	message := fmt.Sprintf("Unknown timezone: '%s'. ", original)
	message += "Supported formats:\n"
	message += "  - IANA names: 'Europe/Paris', 'America/New_York'\n"
	message += "  - Abbreviations: 'EST', 'CET', 'PST'\n"
	message += "  - UTC offsets: 'UTC+1', 'GMT-5', 'UTC+5:30'"
	if len(suggestions) > 0 {
		message += fmt.Sprintf("\n  Did you mean: %s?", strings.Join(suggestions, ", "))
	}
	return message
}
