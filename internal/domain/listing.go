package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MinInternStipendINR is the owner's bar for a top listing: about ₹40,000 a month.
const MinInternStipendINR = 40000

// monthlyPay is a pay text with a monthly period: "/month" (Internshala, Unstop), "per month" (InternDock).
var monthlyPay = regexp.MustCompile(`(?i)/\s*(?:month|mo)\b|\bper\s+month\b|\ba\s+month\b`)

var payNumber = regexp.MustCompile(`\d[\d,]*`)

// MonthlyStipend is the highest monthly stipend a pay text shows ("₹ 15,000 - 30,000 /month" is 30000), or 0 when
// it shows none (unpaid, hidden, a lump sum or weekly pay).
func MonthlyStipend(pay string) int {
	if !monthlyPay.MatchString(pay) {
		return 0
	}
	best := 0
	for _, n := range payNumber.FindAllString(pay, -1) {
		if v, err := strconv.Atoi(strings.ReplaceAll(n, ",", "")); err == nil && v > best {
			best = v
		}
	}
	return best
}

func lowestStipend(pay string) int {
	low := 0
	for _, n := range payNumber.FindAllString(pay, -1) {
		if v, err := strconv.Atoi(strings.ReplaceAll(n, ",", "")); err == nil && (low == 0 || v < low) {
			low = v
		}
	}
	return low
}

// TierForPay ranks a listing by its stipend: A reaches the owner's bar (MinInternStipendINR a month) and starts at
// ₹15,000 or more (so "₹ 4,000 - 40,000" is not A), B reaches ₹15,000, C the rest. Pay that is unknown, unpaid or
// not monthly is C: it ranks last until the pay is known.
func TierForPay(pay string) string {
	switch s := MonthlyStipend(pay); {
	case s >= MinInternStipendINR && lowestStipend(pay) >= 15000:
		return "A"
	case s >= 15000:
		return "B"
	default:
		return "C"
	}
}

// Listing is one verified internship posting. It is created only by code that fetched the posting from the
// company's board (or InternDock) and saw the role there.
type Listing struct {
	ID         uuid.UUID `json:"id"`
	UserID     uuid.UUID `json:"-"`
	Source     string    `json:"source"`
	ExternalID string    `json:"external_id,omitempty"`
	Company    string    `json:"company"`
	Role       string    `json:"role"`
	URL        string    `json:"url"`
	Location   string    `json:"location"`
	Pay        string    `json:"pay"`
	// Tier ranks the listing by stipend: A pays MinInternStipendINR or more, B ₹15,000 or more, C the rest.
	Tier          string     `json:"tier"`
	PostedAt      *time.Time `json:"posted_at,omitempty"`
	Stage         string     `json:"stage"`
	StageNote     string     `json:"stage_note"`
	VerifiedAt    *time.Time `json:"verified_at,omitempty"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	TaskID        *uuid.UUID `json:"task_id,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`

	// Opportunity intelligence. Verification is "lead" for anything read from an aggregator and
	// "employer_verified" only for a posting fetched from the employer's own board or site. Unknown values are
	// nil, never guessed.
	CompanyID        *uuid.UUID `json:"company_id,omitempty"`
	ATSBoardID       *uuid.UUID `json:"ats_board_id,omitempty"`
	SourceKind       string     `json:"source_kind"`
	Verification     string     `json:"verification"`
	CanonicalURL     *string    `json:"canonical_url,omitempty"`
	EmployerURL      *string    `json:"employer_url,omitempty"`
	DescriptionHash  *string    `json:"description_hash,omitempty"`
	CompensationText *string    `json:"compensation_text,omitempty"`
	Deadline         *time.Time `json:"deadline,omitempty"`
	FirstSeenAt      time.Time  `json:"first_seen_at"`
	LastSeenAt       *time.Time `json:"last_seen_at,omitempty"`
	ClosedAt         *time.Time `json:"closed_at,omitempty"`
	ReopenedCount    int        `json:"reopened_count"`
	// Assessment is what Griffin concluded about the listing's text; nil until it has been assessed. Only the
	// assessed listing reads fill it in.
	Assessment *Assessment `json:"assessment"`
	// Package is the listing's application package in brief; nil when none was prepared. Only the listings route fills it.
	Package *PackageBrief `json:"package"`
	// Description is the posting's text. It is stored, but list reads do not load it.
	Description string `json:"-"`
	// EmployerKey, RoleKey and SourceTarget are the identity keys and the scan target the listing was last read
	// from; they are internal.
	EmployerKey  string `json:"-"`
	RoleKey      string `json:"-"`
	SourceTarget string `json:"-"`
}

// Listing stages: the application pipeline. Code moves a listing forward; nothing skips a step.
const (
	StageVerified   = "verified"   // the posting was fetched and the role is on it
	StageDrafted    = "drafted"    // the form was filled and is waiting for the owner
	StageApproved   = "approved"   // the owner approved the filled form
	StageSubmitting = "submitting" // the approved form is being submitted
	StageConfirmed  = "confirmed"  // a confirmation page or email proves it went in
	StageNeedsYou   = "needs_you"  // a login, CAPTCHA or question only the owner can answer
	StageClosed     = "closed"     // the posting is gone, or the owner closed it
)

var stageMoves = map[string][]string{
	StageVerified:   {StageDrafted, StageNeedsYou, StageClosed},
	StageDrafted:    {StageApproved, StageVerified, StageNeedsYou, StageClosed},
	StageApproved:   {StageSubmitting, StageNeedsYou, StageClosed},
	StageSubmitting: {StageConfirmed, StageNeedsYou, StageClosed},
	StageNeedsYou:   {StageVerified, StageDrafted, StageApproved, StageConfirmed, StageClosed},
	StageConfirmed:  {},
	StageClosed:     {StageVerified},
}

// ClosedByOwnerNote is the stage note of a listing the owner closed. A scan that sees the posting again does not
// reopen it: the owner dropped it, the posting did not go away.
const ClosedByOwnerNote = "closed by you"

// CanMove reports whether a listing may go from one stage to another.
func CanMove(from, to string) bool {
	for _, s := range stageMoves[from] {
		if s == to {
			return true
		}
	}
	return false
}

// ListingFromPosting turns a fetched posting into a verified listing.
func ListingFromPosting(userID uuid.UUID, source, tier string, p Posting, at time.Time) *Listing {
	l := &Listing{UserID: userID, Source: source, Tier: tier, Company: strings.TrimSpace(p.Company), Role: strings.TrimSpace(p.Title), URL: strings.TrimSpace(p.Link),
		Location: p.Location, Pay: p.Pay, Stage: StageVerified, VerifiedAt: &at, LastCheckedAt: &at,
		SourceKind: SourceKindAggregator, Verification: VerificationLead, FirstSeenAt: at, LastSeenAt: &at}
	if !p.Posted.IsZero() {
		posted := p.Posted
		l.PostedAt = &posted
	}
	return l
}

// VerifiedListMarker opens the Internships list once Griffin writes it from the verified listings. A list that
// carries it holds every listing Griffin knows is real, so anything missing from it was never verified.
const VerifiedListMarker = "<!-- verified listings: written by Griffin from Internshala, Unstop and InternDock; edits are replaced daily -->"

// listStatus is a listing's Status cell on the Internships list, in the words the list's readers understand.
func listStatus(stage string) string {
	switch stage {
	case StageVerified:
		return "not applied"
	case StageConfirmed:
		return "applied"
	case StageClosed:
		return ListingClosedStatus
	default:
		return stage
	}
}

// verifiedCell is the list's Verified column: "employer" only for a posting fetched from the employer itself,
// otherwise "lead" (an aggregator listing, however complete it looks).
func verifiedCell(l *Listing) string {
	if l.Verification == VerificationEmployer {
		return "employer"
	}
	return "lead"
}

// ListingsListText is the Internships list written from the verified listings, best tier first. Closed listings
// stay on it (marked closed) so a task for one is dropped rather than worked on.
// Duplicate (company, role) entries across multiple locations are compacted into one row with
// comma-separated locations.
func ListingsListText(listings []*Listing) string {
	cell := func(s string) string {
		return strings.TrimSpace(strings.Join(strings.Fields(strings.ReplaceAll(s, "|", "/")), " "))
	}
	sorted := CompactListings(listings)
	sort.SliceStable(sorted, func(i, j int) bool {
		oi, oj := sorted[i].Stage == StageClosed, sorted[j].Stage == StageClosed
		if oi != oj {
			return !oi
		}
		return sorted[i].Tier < sorted[j].Tier
	})
	var b strings.Builder
	b.WriteString(VerifiedListMarker + "\n# Internships tracker\n\n")
	b.WriteString("| Tier | Company | Role | Location | Stipend | Source | Verified | Link | Status |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, l := range sorted {
		fmt.Fprintf(&b, "| Tier %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", cell(l.Tier), cell(l.Company), cell(l.Role), cell(l.Location), cell(l.Pay), cell(l.Source), verifiedCell(l), cell(l.URL), listStatus(l.Stage))
	}
	return b.String()
}

var (
	internRoleRe      = regexp.MustCompile(`(?i)\b(intern|interns|internship|internships|co-?op|trainee|apprentice)\b`)
	allowedFieldRe    = regexp.MustCompile(`(?i)\b(sde|swe|software|backend|back-?end|frontend|front-?end|full[- ]?stack|web\s+developer|mobile|android|ios|ai|ml|machine\s+learning|artificial\s+intelligence|deep\s+learning|nlp|llm|genai|generative\s+ai|automation|devops|cloud|aws|gcp|azure|kubernetes|docker|sre|site\s+reliability|infrastructure|platform|data\s+scien|data\s+engineer|data\s+analyst|analytics|mlops|research|python|golang|rust|java|typescript|node|react|engineer|developer)\b`)
	excludedFieldRe   = regexp.MustCompile(`(?i)\b(cyber\s*sec(?:urity)?|infosec|security|pentest|soc\s+analyst|blockchain|web3|crypto|solidity|smart\s+contract|iot|embedded|firmware|hardware|pcb|vlsi|drone|electrical|mechanical|product\s+design|ui/?ux|ux\s+research|market\s+research|graphic\s+design|sales|marketing|bdr|sdr|business\s+development|hr|human\s+resources|recruit|talent|legal|policy|finance|accounting|audit|operations|customer\s+(?:experience|support|success)|content\s+writ|social\s+media|seo|video\s+edit)\b`)
	indiaLocRe        = regexp.MustCompile(`(?i)\b(india|bengaluru|bangalore|mumbai|delhi|ncr|gurugram|gurgaon|noida|hyderabad|pune|chennai|kolkata|ahmedabad|jaipur|kochi|chandigarh|indore)\b`)
	remoteLocRe       = regexp.MustCompile(`(?i)\b(remote|work\s+from\s+home|wfh|worldwide|anywhere|global|home\s+based)\b`)
	foreignRestrictRe = regexp.MustCompile(`(?i)\b(united\s+states|usa|\bus\b|u\.s\.|united\s+kingdom|\buk\b|emea|americas|europe|\beu\b|canada|australia|brazil|france|germany|spain|iceland|singapore|japan|north\s+america|latin\s+america)\b`)
)

// MatchesOwnerListingFilter enforces the owner's internship criteria:
// - Internships only (intern/co-op/trainee/apprentice),
// - Allowed tech fields (SDE, AI/ML, AI automation, DevOps, Cloud, Data Science; excludes cybersecurity, blockchain, IoT, non-tech),
// - Location in India OR India-eligible / worldwide remote (no foreign-only onsite/hybrid/restricted remote),
// - Disclosed monthly INR pay >= 20,000 for remote or >= 30,000 for non-remote.
func MatchesOwnerListingFilter(role, location, pay string) bool {
	if !internRoleRe.MatchString(role) {
		return false
	}
	if excludedFieldRe.MatchString(role) || !allowedFieldRe.MatchString(role) {
		return false
	}
	loc := strings.TrimSpace(location)
	isIndia := indiaLocRe.MatchString(loc)
	isRemote := remoteLocRe.MatchString(loc)
	if loc != "" && !isIndia && (!isRemote || foreignRestrictRe.MatchString(loc)) {
		return false
	}
	if m := MonthlyStipend(pay); m > 0 {
		if isRemote && m < 20000 {
			return false
		}
		if !isRemote && m < 15000 {
			return false
		}
	}
	return true
}

// CompactListings merges listings that share the same (company, role) into one row with
// comma-separated unique locations, keeping the best tier and non-empty pay.
func CompactListings(listings []*Listing) []*Listing {
	type key struct{ company, role string }
	idx := map[key]int{}
	var out []*Listing
	for _, l := range listings {
		if l == nil {
			continue
		}
		k := key{
			company: strings.ToLower(strings.TrimSpace(l.Company)),
			role:    strings.ToLower(strings.TrimSpace(l.Role)),
		}
		if pos, ok := idx[k]; ok {
			existing := out[pos]
			existing.Location = mergeLocations(existing.Location, l.Location)
			if existing.Pay == "" && l.Pay != "" {
				existing.Pay = l.Pay
			}
			if l.Tier != "" && (existing.Tier == "" || l.Tier < existing.Tier) {
				existing.Tier = l.Tier
			}
			if existing.Stage == StageClosed && l.Stage != StageClosed {
				existing.Stage = l.Stage
			}
			continue
		}
		cp := *l
		cp.Location = mergeLocations("", l.Location)
		idx[k] = len(out)
		out = append(out, &cp)
	}
	return out
}

func mergeLocations(a, b string) string {
	seen := map[string]bool{}
	var parts []string
	for _, raw := range []string{a, b} {
		for _, p := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' }) {
			t := strings.TrimSpace(p)
			if t == "" {
				continue
			}
			lk := strings.ToLower(t)
			if !seen[lk] {
				seen[lk] = true
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, ", ")
}

// ListingIsUnverified reports whether the Internships list is Griffin's verified list and this company is not on
// it: an application for it would be for a listing nobody ever saw on a real posting.
func ListingIsUnverified(text, company string) bool {
	if !strings.Contains(text, VerifiedListMarker) || strings.TrimSpace(company) == "" {
		return false
	}
	return !strings.Contains(strings.ToLower(text), "| "+strings.ToLower(strings.TrimSpace(company))+" |")
}
