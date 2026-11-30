package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"

	"github.com/griffin/core/internal/budget"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/jobs"
)

const (
	SimplifyInternshipsURL = "https://raw.githubusercontent.com/SimplifyJobs/Summer2026-Internships/dev/.github/scripts/listings.json"
	RemoteOKAPIURL         = "https://remoteok.com/api"
	RemotiveSoftwareURL    = "https://remotive.com/api/remote-jobs?category=software-dev&limit=100"
	RemotiveDataURL        = "https://remotive.com/api/remote-jobs?category=data&limit=50"
	HimalayasAPIURL        = "https://himalayas.app/jobs/api?limit=100"
	HNSearchURL            = "https://hn.algolia.com/api/v1/search_by_date?query=%22Ask%20HN:%20Who%20is%20hiring%22&tags=story&hitsPerPage=1"
	HNItemURLPrefix        = "https://hn.algolia.com/api/v1/items/"
)

const (
	SourceSimplify  = "simplify"
	SourceRemoteOK  = "remoteok"
	SourceRemotive  = "remotive"
	SourceHimalayas = "himalayas"
	SourceHNHiring  = "hn_hiring"
)

var (
	earlyCareerRe   = regexp.MustCompile(`(?i)\b(intern|interns|internship|internships|trainee|co-?op|apprentice|new[- ]?grad|entry[- ]?level|junior|jr\.?|fellow)\b`)
	seniorExcludeRe = regexp.MustCompile(`(?i)\b(senior|sr\.?|staff|principal|lead|director|vp|vice president|head of|manager|architect|cto|chief)\b`)
	techRoleRe      = regexp.MustCompile(`(?i)\b(software|backend|back-end|full[- ]?stack|frontend|front-end|engineer|developer|swe|sde|ai|ml|machine learning|data|systems|infrastructure|platform|cloud|devops|sre|python|golang|go|rust|typescript|distributed|research)\b`)
	trashTitleRe    = regexp.MustCompile(`(?i)\b(wordpress|shopify|wix|canva|webflow|campus ambassador|social media|seo|content writ|copywrit|data entry|telecall|sales|marketing|bdr|sdr|graphic design|video edit|ui/ux|figma|hr|human resources|recruit|business development)\b`)
	worldwideRe     = regexp.MustCompile(`(?i)\b(worldwide|anywhere|global|globally|apac|asia|all regions|remote worldwide)\b`)
	indiaRe         = regexp.MustCompile(`(?i)\b(india|bengaluru|bangalore|mumbai|delhi|ncr|gurugram|gurgaon|noida|hyderabad|pune|chennai)\b`)
	urlInTextRe     = regexp.MustCompile(`https?://[^\s<>"')\]]+`)
	htmlTagRe       = regexp.MustCompile(`<[^>]+>`)
)

// IsTrashAggregatorPosting filters out obvious non-engineering spam (WordPress, Shopify, Canva,
// Campus Ambassador, SEO, etc.) from student aggregators like Internshala and Unstop.
func IsTrashAggregatorPosting(p domain.Posting) bool {
	if p.Source != Internshala && p.Source != Unstop && p.Source != InternDock {
		return false
	}
	return trashTitleRe.MatchString(p.Title)
}

func normalizeFeedLocation(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "Remote (Worldwide)"
	}
	if indiaRe.MatchString(s) {
		return s
	}
	if worldwideRe.MatchString(s) {
		if strings.Contains(strings.ToLower(s), "remote") {
			return s
		}
		return "Remote (Worldwide)"
	}
	if strings.EqualFold(s, "remote") {
		return "Remote (Worldwide)"
	}
	return s
}

func formatUSDAnnualOrHourly(minVal, maxVal float64, currency string) string {
	if minVal <= 0 && maxVal <= 0 {
		return ""
	}
	cur := strings.TrimSpace(currency)
	if cur == "" {
		cur = "USD"
	}
	switch {
	case minVal > 0 && maxVal > 0 && minVal != maxVal:
		return fmt.Sprintf("%s %.0f - %.0f /year", cur, minVal, maxVal)
	case maxVal > 0:
		return fmt.Sprintf("%s %.0f /year", cur, maxVal)
	default:
		return fmt.Sprintf("%s %.0f /year", cur, minVal)
	}
}

// ParseSimplifyJobs parses SimplifyJobs Summer2026-Internships listings.json.
func ParseSimplifyJobs(body []byte) ([]domain.Posting, error) {
	var items []struct {
		CompanyName string   `json:"company_name"`
		Title       string   `json:"title"`
		Active      bool     `json:"active"`
		IsVisible   bool     `json:"is_visible"`
		DatePosted  int64    `json:"date_posted"`
		URL         string   `json:"url"`
		Locations   []string `json:"locations"`
		Category    string   `json:"category"`
	}
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("parse simplify json: %w", err)
	}
	var out []domain.Posting
	for _, it := range items {
		if !it.Active || !it.IsVisible {
			continue
		}
		title := strings.TrimSpace(it.Title)
		company := strings.TrimSpace(it.CompanyName)
		link := strings.TrimSpace(it.URL)
		if title == "" || company == "" || link == "" {
			continue
		}
		loc := strings.Join(it.Locations, "; ")
		// Keep postings in India or explicitly Remote/Worldwide.
		normLoc := normalizeFeedLocation(loc)
		if excluded, _ := domain.IsExcludedEmployer(company); excluded {
			continue
		}
		if !domain.InIndiaOrWorldwide(normLoc) {
			continue
		}
		if !IsInternship(title) {
			title = title + " Intern"
		}
		var posted time.Time
		if it.DatePosted > 0 {
			posted = time.Unix(it.DatePosted, 0).UTC()
		}
		out = append(out, domain.Posting{
			Title:    title,
			Company:  company,
			Location: normLoc,
			Link:     link,
			Source:   SourceSimplify,
			Posted:   posted,
		})
	}
	return out, nil
}

// ParseRemoteOK parses https://remoteok.com/api JSON array (index 0 is legal/metadata).
func ParseRemoteOK(body []byte) ([]domain.Posting, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("parse remoteok json: %w", err)
	}
	var out []domain.Posting
	for i, elem := range raw {
		if i == 0 {
			continue // metadata object
		}
		var it struct {
			Company   string   `json:"company"`
			Position  string   `json:"position"`
			Location  string   `json:"location"`
			URL       string   `json:"url"`
			ApplyURL  string   `json:"apply_url"`
			Tags      []string `json:"tags"`
			SalaryMin float64  `json:"salary_min"`
			SalaryMax float64  `json:"salary_max"`
			Epoch     int64    `json:"epoch"`
		}
		if json.Unmarshal(elem, &it) != nil {
			continue
		}
		title := strings.TrimSpace(it.Position)
		company := strings.TrimSpace(it.Company)
		link := strings.TrimSpace(it.ApplyURL)
		if link == "" {
			link = strings.TrimSpace(it.URL)
		}
		if title == "" || company == "" || link == "" {
			continue
		}
		if !techRoleRe.MatchString(title) || trashTitleRe.MatchString(title) || seniorExcludeRe.MatchString(title) {
			continue
		}
		if excluded, _ := domain.IsExcludedEmployer(company); excluded {
			continue
		}
		loc := normalizeFeedLocation(it.Location)
		if !domain.InIndiaOrWorldwide(loc) {
			continue
		}
		if !IsInternship(title) {
			title = title + " Intern"
		}
		var posted time.Time
		if it.Epoch > 0 {
			posted = time.Unix(it.Epoch, 0).UTC()
		}
		out = append(out, domain.Posting{
			Title:    title,
			Company:  company,
			Location: loc,
			Pay:      formatUSDAnnualOrHourly(it.SalaryMin, it.SalaryMax, "USD"),
			Link:     link,
			Source:   SourceRemoteOK,
			Posted:   posted,
		})
	}
	return out, nil
}

// ParseRemotive parses https://remotive.com/api/remote-jobs JSON.
func ParseRemotive(body []byte) ([]domain.Posting, error) {
	var resp struct {
		Jobs []struct {
			Title                     string `json:"title"`
			CompanyName               string `json:"company_name"`
			URL                       string `json:"url"`
			CandidateRequiredLocation string `json:"candidate_required_location"`
			Salary                    string `json:"salary"`
			PublicationDate           string `json:"publication_date"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("parse remotive json: %w", err)
	}
	var out []domain.Posting
	for _, it := range resp.Jobs {
		title := strings.TrimSpace(it.Title)
		company := strings.TrimSpace(it.CompanyName)
		link := strings.TrimSpace(it.URL)
		if title == "" || company == "" || link == "" {
			continue
		}
		if !techRoleRe.MatchString(title) || trashTitleRe.MatchString(title) || seniorExcludeRe.MatchString(title) {
			continue
		}
		if excluded, _ := domain.IsExcludedEmployer(company); excluded {
			continue
		}
		loc := normalizeFeedLocation(it.CandidateRequiredLocation)
		if !domain.InIndiaOrWorldwide(loc) {
			continue
		}
		if !IsInternship(title) {
			title = title + " Intern"
		}
		var posted time.Time
		if t, err := time.Parse("2006-01-02T15:04:05", it.PublicationDate); err == nil {
			posted = t.UTC()
		}
		out = append(out, domain.Posting{
			Title:    title,
			Company:  company,
			Location: loc,
			Pay:      strings.TrimSpace(it.Salary),
			Link:     link,
			Source:   SourceRemotive,
			Posted:   posted,
		})
	}
	return out, nil
}

// ParseHimalayas parses https://himalayas.app/jobs/api JSON.
func ParseHimalayas(body []byte) ([]domain.Posting, error) {
	var resp struct {
		Jobs []struct {
			Title                string   `json:"title"`
			CompanyName          string   `json:"companyName"`
			ApplicationLink      string   `json:"applicationLink"`
			LocationRestrictions []string `json:"locationRestrictions"`
			Seniority            []string `json:"seniority"`
			MinSalary            float64  `json:"minSalary"`
			MaxSalary            float64  `json:"maxSalary"`
			Currency             string   `json:"currency"`
			PubDate              int64    `json:"pubDate"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("parse himalayas json: %w", err)
	}
	var out []domain.Posting
	for _, it := range resp.Jobs {
		title := strings.TrimSpace(it.Title)
		company := strings.TrimSpace(it.CompanyName)
		link := strings.TrimSpace(it.ApplicationLink)
		if title == "" || company == "" || link == "" {
			continue
		}
		if !techRoleRe.MatchString(title) || trashTitleRe.MatchString(title) {
			continue
		}
		isEarly := earlyCareerRe.MatchString(title)
		if !isEarly {
			for _, s := range it.Seniority {
				if earlyCareerRe.MatchString(s) {
					isEarly = true
					break
				}
			}
		}
		if !isEarly {
			continue
		}
		loc := "Remote (Worldwide)"
		if len(it.LocationRestrictions) > 0 {
			loc = normalizeFeedLocation(strings.Join(it.LocationRestrictions, "; "))
		}
		if !domain.InIndiaOrWorldwide(loc) {
			continue
		}
		if !IsInternship(title) {
			title = title + " Intern"
		}
		var posted time.Time
		if it.PubDate > 0 {
			posted = time.Unix(it.PubDate, 0).UTC()
		}
		out = append(out, domain.Posting{
			Title:    title,
			Company:  company,
			Location: loc,
			Pay:      formatUSDAnnualOrHourly(it.MinSalary, it.MaxSalary, it.Currency),
			Link:     link,
			Source:   SourceHimalayas,
			Posted:   posted,
		})
	}
	return out, nil
}

// ParseHNSearchStoryID extracts the latest "Ask HN: Who is hiring?" story ID from Algolia search JSON.
func ParseHNSearchStoryID(body []byte) (string, error) {
	var resp struct {
		Hits []struct {
			ObjectID string `json:"objectID"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", err
	}
	if len(resp.Hits) == 0 || resp.Hits[0].ObjectID == "" {
		return "", fmt.Errorf("no HN Who is hiring story found")
	}
	return resp.Hits[0].ObjectID, nil
}

// ParseHNWhoIsHiring parses the Algolia item JSON of an "Ask HN: Who is hiring?" thread into postings.
func ParseHNWhoIsHiring(body []byte) ([]domain.Posting, error) {
	var story struct {
		Children []struct {
			ID        int64  `json:"id"`
			Text      string `json:"text"`
			CreatedAt string `json:"created_at"`
		} `json:"children"`
	}
	if err := json.Unmarshal(body, &story); err != nil {
		return nil, fmt.Errorf("parse HN hiring thread: %w", err)
	}
	var out []domain.Posting
	for _, ch := range story.Children {
		plain := cleanHNText(ch.Text)
		if plain == "" {
			continue
		}
		lines := strings.SplitN(plain, "\n", 2)
		header := strings.TrimSpace(lines[0])
		parts := strings.Split(header, "|")
		if len(parts) < 2 {
			continue
		}
		company := strings.TrimSpace(parts[0])
		role := strings.TrimSpace(parts[1])
		locRaw := ""
		if len(parts) >= 3 {
			locRaw = strings.TrimSpace(parts[2])
		}
		if company == "" || role == "" {
			continue
		}
		if !techRoleRe.MatchString(plain) || !earlyCareerRe.MatchString(plain) || trashTitleRe.MatchString(role) {
			continue
		}
		loc := normalizeFeedLocation(locRaw)
		if locRaw == "" && strings.Contains(strings.ToLower(plain), "remote") && worldwideRe.MatchString(plain) {
			loc = "Remote (Worldwide)"
		}
		if !domain.InIndiaOrWorldwide(loc) {
			continue
		}
		link := urlInTextRe.FindString(plain)
		if link == "" {
			link = fmt.Sprintf("https://news.ycombinator.com/item?id=%d", ch.ID)
		}
		title := role
		if !IsInternship(title) {
			title = title + " Intern"
		}
		var posted time.Time
		if t, err := time.Parse(time.RFC3339, ch.CreatedAt); err == nil {
			posted = t.UTC()
		}
		out = append(out, domain.Posting{
			Title:    domain.ClipRunes(title, 120),
			Company:  domain.ClipRunes(company, 80),
			Location: loc,
			Link:     link,
			Source:   SourceHNHiring,
			Posted:   posted,
		})
	}
	return out, nil
}

func cleanHNText(raw string) string {
	s := strings.ReplaceAll(raw, "<p>", "\n")
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(s)
}

// ReadPublicFeedScans reads the structured public JSON internship/early-career feeds
// (SimplifyJobs, RemoteOK, Remotive, Himalayas, HN Who is hiring) as canonical scans.
func ReadPublicFeedScans(ctx context.Context, get Get) []pageRead {
	if get == nil {
		get = HTTPGet
	}
	type feed struct {
		source, target, label string
		read                  func() ([]domain.Posting, error)
	}
	feeds := []feed{
		{SourceSimplify, "summer2026", "SimplifyJobs Summer 2026", func() ([]domain.Posting, error) {
			body, err := get(ctx, SimplifyInternshipsURL)
			if err != nil {
				return nil, err
			}
			return ParseSimplifyJobs(body)
		}},
		{SourceRemoteOK, "api", "RemoteOK API", func() ([]domain.Posting, error) {
			body, err := get(ctx, RemoteOKAPIURL)
			if err != nil {
				return nil, err
			}
			return ParseRemoteOK(body)
		}},
		{SourceRemotive, "software-dev", "Remotive software-dev", func() ([]domain.Posting, error) {
			body, err := get(ctx, RemotiveSoftwareURL)
			if err != nil {
				return nil, err
			}
			return ParseRemotive(body)
		}},
		{SourceRemotive, "data", "Remotive data", func() ([]domain.Posting, error) {
			body, err := get(ctx, RemotiveDataURL)
			if err != nil {
				return nil, err
			}
			return ParseRemotive(body)
		}},
		{SourceHimalayas, "api", "Himalayas API", func() ([]domain.Posting, error) {
			body, err := get(ctx, HimalayasAPIURL)
			if err != nil {
				return nil, err
			}
			return ParseHimalayas(body)
		}},
		{SourceHNHiring, "who-is-hiring", "HN Who is hiring", func() ([]domain.Posting, error) {
			searchBody, err := get(ctx, HNSearchURL)
			if err != nil {
				return nil, err
			}
			storyID, err := ParseHNSearchStoryID(searchBody)
			if err != nil {
				return nil, err
			}
			itemBody, err := get(ctx, HNItemURLPrefix+storyID)
			if err != nil {
				return nil, err
			}
			return ParseHNWhoIsHiring(itemBody)
		}},
	}
	out := make([]pageRead, 0, len(feeds))
	for _, f := range feeds {
		if budget.Short(ctx) {
			break
		}
		pr := pageRead{source: f.source, target: f.target, label: f.label}
		pr.posts, pr.err = f.read()
		out = append(out, pr)
	}
	return out
}

// PublicFeedScans converts ReadPublicFeedScans into canonical jobs.Scan slices.
func PublicFeedScans(ctx context.Context, get Get) []jobs.Scan {
	var scans []jobs.Scan
	for _, pr := range ReadPublicFeedScans(ctx, get) {
		started := time.Now()
		sc := jobs.Scan{Source: pr.source, Target: pr.target, Status: jobs.ScanOK, Pages: 1, StartedAt: started}
		if pr.err != nil {
			sc.Status, sc.Error, sc.Pages = jobs.ScanFailed, pr.err.Error(), 0
		}
		for _, p := range pr.posts {
			sc.Jobs = append(sc.Jobs, RawJobFromPosting(p, started))
		}
		sc.FinishedAt = time.Now()
		scans = append(scans, sc)
	}
	return scans
}
