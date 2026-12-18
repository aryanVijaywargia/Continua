package main

import (
	"os"
	"strings"
	"time"
)

// withProjectScope adds to a question about the project the paragraph that the UI adds
// (withScope in web/src/components/ai/aiScope.ts), so that the model gets the question
// as a user's question: the scope, and the time with the zone of the user. The test of
// this function reads the expected text from the test of aiScope.ts.
func withProjectScope(question string, now time.Time) string {
	return question + "\n\nScope: all traces. The time now is " + now.Format("2006-01-02T15:04:05-07:00") +
		" (" + zoneName(now.Location()) + ")."
}

// zoneName returns the IANA name of a zone, as the browser gives it: the name of the
// location, then TZ, then the zone that /etc/localtime links to, then the abbreviation.
func zoneName(loc *time.Location) string {
	if name := loc.String(); name != "Local" && name != "" {
		return name
	}
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); tz != "" {
		return tz
	}
	if link, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(link, "zoneinfo/"); ok {
			return name
		}
	}
	abbreviation, _ := time.Now().In(loc).Zone()
	return abbreviation
}
