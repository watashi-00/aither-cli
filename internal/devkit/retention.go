package devkit

import (
	"strconv"
	"time"
)

const (
	// SupersededRetention is how long an older build of an open pull
	// request stays after a newer build of the same devkit exists.
	SupersededRetention = 7 * 24 * time.Hour
	// ClosedRetention is how long the last build of a closed or merged
	// pull request stays for post-merge inspection.
	ClosedRetention = 14 * 24 * time.Hour
)

// RetentionCandidate is one package version the retention policy
// would delete. Planning is read-only; deletion stays a maintainer
// workflow with delete:packages permission.
type RetentionCandidate struct {
	Entry  Entry  `json:"entry"`
	Reason string `json:"reason"`
}

// RetentionPlan applies the devkit retention policy to a listing:
// keep the newest build per devkit for open pull requests, delete a
// superseded build seven days after the build that superseded it,
// and delete the last build of a closed or merged pull request
// fourteen days after publication. Release versions are never
// candidates because List only returns pull request builds.
func RetentionPlan(entries []Entry, now time.Time) []RetentionCandidate {
	if now.IsZero() {
		now = time.Now()
	}
	sorted := append([]Entry(nil), entries...)
	sortEntries(sorted)
	latest := map[string]bool{}
	supersededAt := map[string]time.Time{}
	var candidates []RetentionCandidate
	for _, entry := range sorted {
		key := entry.ID + "/" + strconv.Itoa(entry.PRNumber)
		isLatest := !latest[key]
		latest[key] = true
		age := now.Sub(entry.PublishedAt)
		switch {
		case !isLatest && now.Sub(supersededAt[key]) > SupersededRetention:
			candidates = append(candidates, RetentionCandidate{
				Entry:  entry,
				Reason: "superseded by a newer build of the same pull request more than 7 days ago",
			})
		case isLatest && (entry.PRState == "closed" || entry.PRState == "merged") && age > ClosedRetention:
			candidates = append(candidates, RetentionCandidate{
				Entry:  entry,
				Reason: "pull request is closed or merged and its last build is more than 14 days old",
			})
		}
		// Entries arrive newest first within a pull request, so the
		// entry just seen is the immediate newer build that
		// superseded the next older one.
		supersededAt[key] = entry.PublishedAt
	}
	if candidates == nil {
		candidates = []RetentionCandidate{}
	}
	return candidates
}
