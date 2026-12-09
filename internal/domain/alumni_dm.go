package domain

import (
	"regexp"
	"strings"
	"time"
)

// AlumniDMPrefix starts the title of each task that messages one alumnus on LinkedIn.
const AlumniDMPrefix = "ALUMNI DM - "

// AlumniDMBatchTitle is the routine that reads the Alumni list and proposes the next few messages for approval.
const AlumniDMBatchTitle = "ALUMNI DM BATCH"

// ResumeFiles are the three current resume PDFs, one per kind of role. The Library keeps only these.
var ResumeFiles = map[string]string{
	"backend":              RepoResumeDir + "/Adhyan_Jain_Resume_Backend.pdf",
	"AI/ML":                RepoResumeDir + "/Adhyan_Jain_Resume_AI_ML.pdf",
	"software engineering": RepoResumeDir + "/Adhyan_Jain_Resume_SDE.pdf",
}

// AlumniEvidenceTitle is the routine that checks, in code, the evidence the alumni info collector wrote.
const AlumniEvidenceTitle = "ALUMNI EVIDENCE CHECK"

// AlumniEvidenceGoal is the stored goal of that routine. It runs as code (no model).
const AlumniEvidenceGoal = "Check the evidence on the owner's Alumni list: for each person with an Evidence page and a Quote, open the page and record the campus, batch and ACM VIT role only when the quote is really on it. Griffin does this in code; nothing is sent."

// IsAlumniEvidenceCheck reports whether a task is the evidence check routine.
func IsAlumniEvidenceCheck(title string) bool {
	return strings.Contains(strings.ToUpper(title), AlumniEvidenceTitle)
}

// IsAlumniDMBatch reports whether a task is the routine that proposes LinkedIn messages.
func IsAlumniDMBatch(title string) bool {
	return strings.Contains(strings.ToUpper(title), AlumniDMBatchTitle)
}

// AlumniDMOf reads the person a message task is for from its title: "ALUMNI DM - <name> - <company>".
func AlumniDMOf(title string) (name, company string, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(title), AlumniDMPrefix)
	if !found {
		return "", "", false
	}
	i := strings.LastIndex(rest, " - ")
	if i < 0 {
		return "", "", false
	}
	name, company = strings.TrimSpace(rest[:i]), strings.TrimSpace(rest[i+3:])
	return name, company, name != "" && company != ""
}

var dmRe = regexp.MustCompile(`(?mi)^DM:\s*(sent|requested|blocked|by hand)\b`)

// AlumniStatusByHand is the Status of a person whose approved message was handed to the owner to send. It is not
// "not contacted", so the batch never proposes them again.
const AlumniStatusByHand = "to send by hand"

// AlumniDMResult reads a message task's answer: "sent", "requested" (a connection request was all LinkedIn
// allowed), "blocked", or AlumniStatusByHand when the message was handed to the owner. An answer in no recognised
// shape is "blocked", because nothing proves it went out.
func AlumniDMResult(answer string) string {
	if m := dmRe.FindStringSubmatch(answer); m != nil {
		if r := strings.ToLower(m[1]); r != "by hand" {
			return r
		}
		return AlumniStatusByHand
	}
	return "blocked"
}

// WithAlumniStatus returns the Alumni list text with one person's Status set. The person is found by name and
// company. changed is false when nobody matches.
func WithAlumniStatus(text, name, company, status string, on time.Time) (out string, changed bool) {
	lines := strings.Split(text, "\n")
	n, c, st := -1, -1, -1
	for i, l := range lines {
		if !strings.HasPrefix(strings.TrimSpace(l), "|") {
			continue
		}
		cells := splitRow(l)
		if n < 0 {
			for j, h := range cells {
				switch strings.ToLower(h) {
				case "name":
					n = j
				case "company":
					c = j
				case "status":
					st = j
				}
			}
			continue
		}
		if n < 0 || c < 0 || st < 0 || strings.Contains(l, "---") || len(cells) <= st {
			continue
		}
		if strings.EqualFold(strings.Join(strings.Fields(cells[n]), " "), strings.Join(strings.Fields(name), " ")) && strings.EqualFold(cells[c], company) {
			cells[st] = status + " " + on.Format("2006-01-02")
			lines[i] = "| " + strings.Join(cells, " | ") + " |"
			return strings.Join(lines, "\n"), true
		}
	}
	return text, false
}

// AlumniDMBatchGoal is the stored goal of the routine that proposes LinkedIn messages. The routine runs as code
// (AlumniDMProposals): no model picks the people or writes the words.
const AlumniDMBatchGoal = "Propose the next LinkedIn messages to the owner's alumni: up to 8 people on the Alumni list whose Status is \"not contacted\", ACM people first, " +
	"each with the owner's short message and the resume that fits their role. Griffin does this in code; an approved message is handed to the owner to send by hand."

var (
	focusBackend = regexp.MustCompile(`(?i)\b(backend|back-end|platform|infra|infrastructure|sre|devops|distributed|systems)\b`)
	focusAI      = regexp.MustCompile(`(?i)\b(ml|ai|llm|machine learning|data scien\w*|deep learning|nlp|computer vision|genai)\b`)
)

// RoleFocus picks which of the owner's three roles to ask an alum about, from the alum's own role.
func RoleFocus(role string) string {
	switch {
	case focusAI.MatchString(role):
		return "AI/ML"
	case focusBackend.MatchString(role):
		return "backend"
	default:
		return "software engineering"
	}
}

// AlumniBatchSize is how many alumni one batch proposes. The owner chose to message every alum, so the batch is large
// and runs again until the list has no one left to contact.
const AlumniBatchSize = 50

// AlumniDMProposals picks the next people to message from the Alumni list, in code: up to limit people whose
// Status is "not contacted" and who have a LinkedIn link, alumni in AI/ML roles first, then the rest; within each group ACM people, then other clubs, then the rest. Each
// proposal carries the person and the owner's message, so the rules (CheckOutreach) run on exactly what will be
// sent, and the send goal is written by code.
func AlumniDMProposals(list string, limit int) []Proposal {
	return AlumniDMProposalsExcluding(list, limit, nil)
}

// AlumniDMProposalsExcluding is AlumniDMProposals that never proposes a person whose LinkedIn link skip says is
// do-not-contact. The people are skipped before the limit is applied, so a skipped person never costs a place.
func AlumniDMProposalsExcluding(list string, limit int, skip func(link string) bool) []Proposal {
	var header []string
	type row struct {
		c    OutreachContact
		role string
		rank int
		acm  bool
	}
	var rows []row
	for _, l := range strings.Split(list, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "|") || strings.Contains(l, "---") {
			continue
		}
		cells := splitRow(l)
		if header == nil {
			header = cells
			continue
		}
		get := func(name string) string {
			for i, h := range header {
				if strings.EqualFold(strings.TrimSpace(h), name) && i < len(cells) {
					return strings.TrimSpace(cells[i])
				}
			}
			return ""
		}
		link := get("LinkedIn")
		if !strings.Contains(strings.ToLower(get("Status")), "not contacted") || !strings.Contains(link, "linkedin.com/in/") {
			continue
		}
		if st, dnc := AlumniStatusState(get("Status")); dnc || st == ContactOptedOut {
			continue
		}
		if skip != nil && skip(link) {
			continue
		}
		club := get("Club")
		rank := 2
		acm := false
		if strings.Contains(strings.ToUpper(club), "ACM") {
			rank = 0
			acm = true
		} else if club != "" && !strings.EqualFold(club, "none") && club != "-" {
			rank = 1
		}
		if RoleFocus(get("Role")) != "AI/ML" {
			rank += 3 // alumni in AI/ML roles go first; within each group ACM, then other clubs, then the rest
		}
		rows = append(rows, row{c: OutreachContact{Name: get("Name"), Title: get("Role"), Company: get("Company"), Club: club, Link: link}, role: get("Role"), rank: rank, acm: acm})
	}
	sortStable(len(rows), func(i, j int) bool { return rows[i].rank < rows[j].rank }, func(i, j int) { rows[i], rows[j] = rows[j], rows[i] })
	var out []Proposal
	for _, r := range rows {
		if len(out) == limit {
			break
		}
		if r.c.Name == "" || r.c.Company == "" {
			continue
		}
		focus := RoleFocus(r.role)
		c := r.c
		c.Message = AlumniMessageWith(strings.Fields(c.Name)[0], c.Company, r.acm, AlumniOpts{ResumeURL: ResumeLinkFor(focus, c.Company)})
		why := strings.TrimSpace(strings.Join([]string{c.Club, c.Title + " at " + c.Company}, ", "))
		out = append(out, Proposal{Title: AlumniDMPrefix + c.Name + " - " + c.Company, Why: strings.TrimLeft(why, ", "), Act: true, Contact: &c, Resume: ResumeFiles[focus]})
	}
	return out
}

// sortStable is an insertion sort, which keeps the list's own order among equals (the oldest additions first).
func sortStable(n int, less func(i, j int) bool, swap func(i, j int)) {
	for i := 1; i < n; i++ {
		for j := i; j > 0 && less(j, j-1); j-- {
			swap(j, j-1)
		}
	}
}
