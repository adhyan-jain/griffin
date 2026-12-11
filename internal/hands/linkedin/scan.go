package linkedin

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/griffin/core/internal/hands/whatsapp"
)

// Scan scrolls LinkedIn and returns verified internship candidates in the task output. It does not modify shared lists.
type Scan struct {
	// Laptop opens the laptop browser (signed in as the owner) and returns its page and a closer. nil or an
	// error means the laptop route is unavailable and the phone is used.
	Laptop     func(ctx context.Context, workspace int) (Page, func(), error)
	Phone      whatsapp.ADB
	Classifier Classifier
	Extractor  Extractor
	Pause      time.Duration // wait between scrolls; 0 uses each scroller's default
}

// Run scrolls for the given time and returns the task's answer. goal is the task's goal as the server
// showed it, which carries the current list; the answer carries the complete updated list.
func (s Scan) Run(ctx context.Context, goal string, minutes, workspace int) (string, error) {
	ans, _, err := s.RunWithRows(ctx, goal, minutes, workspace)
	return ans, err
}

// RunWithRows scrolls for the given time and returns both the formatted answer and the extracted rows.
func (s Scan) RunWithRows(ctx context.Context, goal string, minutes, workspace int) (string, []Row, error) {
	d := time.Duration(minutes) * time.Minute
	var posts []Post
	var st Stats
	var err error
	via := ""
	if s.Laptop != nil {
		if page, closeFn, lerr := s.Laptop(ctx, workspace); lerr == nil {
			started := time.Now()
			posts, st, err = WebScroller{Page: page, Classifier: s.Classifier, Pause: s.Pause, RefreshOnStuck: true}.Run(ctx, d)
			if closeFn != nil {
				closeFn()
			}
			via = "the laptop"
			if err != nil && len(posts) == 0 && s.Phone != nil && ctx.Err() == nil {
				remaining := d - time.Since(started)
				if remaining > 0 {
					posts, st, err = Scroller{ADB: s.Phone, Classifier: s.Classifier, Pause: s.Pause}.Run(ctx, remaining)
					via = "the phone after the laptop browser failed"
				}
			}
		} else if s.Phone != nil && ctx.Err() == nil {
			posts, st, err = Scroller{ADB: s.Phone, Classifier: s.Classifier, Pause: s.Pause}.Run(ctx, d)
			via = "the phone after the laptop browser was unavailable"
		} else {
			err = lerr
		}
	}
	if via == "" {
		if s.Phone == nil {
			return "", nil, fmt.Errorf("neither the laptop browser nor a phone is available for LinkedIn")
		}
		posts, st, err = Scroller{ADB: s.Phone, Classifier: s.Classifier, Pause: s.Pause}.Run(ctx, d)
		via = "the phone"
	}
	if err != nil && len(posts) == 0 {
		return "", nil, err
	}

	var rows []Row
	notInternship := 0
	if s.Extractor != nil {
		for _, p := range posts {
			r, xerr := s.Extractor.Extract(ctx, p.Author, p.Text, p.URLs)
			if xerr != nil {
				continue
			}
			if !strings.EqualFold(r.Type, "internship") {
				notInternship++
				continue
			}
			rows = append(rows, r)
		}
	}
	existing := TableInGoal(goal)
	table, added := MergeInto(existing, rows)
	report := fmt.Sprintf("Scrolled LinkedIn on %s for %d minutes. Saw %d posts: %d were ads, %d were not jobs, %d were not real offers, %d were people looking for work, and %d could not be verified. %d real job posts were kept; %d were not internships. The shared list was not changed.",
		via, minutes, st.Seen, st.Ads, st.NotAJob+st.NoAuthor, st.NotReal, st.Seeker, st.Unverified, st.Kept, notInternship)
	if s.Classifier == nil || s.Extractor == nil {
		report += " This host has no configured post classifier and extractor, so no internship candidates were verified."
	} else {
		report += fmt.Sprintf(" %d candidate internships appear in this task result (%d were already in the supplied list).", added, len(rows)-added)
	}
	if err != nil {
		report += " The scroll stopped early: " + err.Error() + "."
	}
	if added == 0 && existing == "" {
		return report, rows, nil // nothing to put in a list that does not exist yet
	}
	return Answer(report, table), rows, nil
}
