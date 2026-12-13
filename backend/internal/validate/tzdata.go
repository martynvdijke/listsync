package validate

// The service ships in a distroless runtime image, which has no
// /usr/share/zoneinfo for time.LoadLocation to fall back on. Importing
// time/tzdata embeds the IANA database in the binary so timezone names still
// resolve there.
//
// It lives alone in this file so the blank, side-effecting import stays
// isolated from the rest of the package, and the tests exercise the same
// embedded database the deployed binary uses.
import _ "time/tzdata"
