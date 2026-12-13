package sync

import "strconv"

// Results accumulates sync counters and reporting data. It is the Go
// counterpart of list_sync/ui/display.py's SyncResults, minus timing and the
// list bookkeeping the session lane owns.
type Results struct {
	Requested        int
	AlreadyRequested int
	AlreadyAvailable int
	Skipped          int
	NotFound         int
	Errors           int
	WouldBeSynced    int

	NotFoundItems []string
	ErrorItems    []string

	MediaTypeCounts  map[string]int
	YearDistribution map[int]int

	Cancelled bool
}

// NewResults returns a Results with initialised maps.
func NewResults() *Results {
	return &Results{
		MediaTypeCounts:  map[string]int{"movie": 0, "tv": 0},
		YearDistribution: map[int]int{},
	}
}

// Record accounts for one processed item.
//
// The year argument is the item's year; when nil the result's own Year is
// used. Unknown statuses are counted as errors. request_failed has no counter
// of its own in Python (a known gap in its results dict), so it is counted
// under Errors here as well.
func (r *Results) Record(res ItemResult, year *int) {
	if r.MediaTypeCounts == nil {
		r.MediaTypeCounts = map[string]int{"movie": 0, "tv": 0}
	}
	if r.YearDistribution == nil {
		r.YearDistribution = map[int]int{}
	}

	effectiveYear := year
	if effectiveYear == nil {
		effectiveYear = res.Year
	}

	switch res.Status {
	case StatusRequested:
		r.Requested++
	case StatusAlreadyRequested:
		r.AlreadyRequested++
	case StatusAlreadyAvailable:
		r.AlreadyAvailable++
	case StatusSkipped:
		r.Skipped++
	case StatusNotFound:
		r.NotFound++
		r.NotFoundItems = append(r.NotFoundItems, notFoundLabel(res.Title, effectiveYear))
	case StatusWouldBeSynced:
		r.WouldBeSynced++
	case StatusCancelled:
		r.Cancelled = true
		return
	case StatusError, StatusRequestFailed:
		r.Errors++
		r.ErrorItems = append(r.ErrorItems, errorLabel(res.Title, res.ErrorMessage))
	default:
		r.Errors++
		r.ErrorItems = append(r.ErrorItems, errorLabel(res.Title, res.ErrorMessage))
	}

	// Python only counts the two known media types.
	if res.MediaType == "movie" || res.MediaType == "tv" {
		r.MediaTypeCounts[res.MediaType]++
	}

	if effectiveYear != nil {
		r.YearDistribution[*effectiveYear]++
	}
}

// Total is the number of items accounted for.
//
// Python tracks total_items as the input length; with only counters available
// the recorded total is the sum of every outcome counter.
func (r *Results) Total() int {
	return r.Requested + r.AlreadyRequested + r.AlreadyAvailable +
		r.Skipped + r.NotFound + r.Errors + r.WouldBeSynced
}

func notFoundLabel(title string, year *int) string {
	if year == nil {
		return title
	}
	return title + " (" + strconv.Itoa(*year) + ")"
}

func errorLabel(title, message string) string {
	if message == "" {
		return title + " (Error: Unknown error)"
	}
	return title + " (Error: " + message + ")"
}
