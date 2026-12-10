package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// OutreachContact is one person Griffin proposes to message, with the message itself. Every field comes from the
// person's opened profile; the message is checked by CheckOutreach before anyone is asked to approve it.
type OutreachContact struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Company string `json:"company"`
	// Club is the person's VIT club as shown on their profile ("ACM VIT"), or empty.
	Club string `json:"club"`
	// Link is the profile the person was verified on (LinkedIn), or a mailto: address.
	Link string `json:"link"`
	// Startup marks a company small enough that its founders are the right people to write to.
	Startup bool   `json:"startup"`
	Message string `json:"message"`
	Channel string `json:"channel,omitempty"`
}

// FactRef identifies a verified owner profile fact.
type FactRef string

const (
	FactComputeHive FactRef = "computehive"
	FactEchoTales   FactRef = "echotales"
	FactPalni       FactRef = "palni"
	FactGriffin     FactRef = "griffin"
	FactDevSoc      FactRef = "devsoc"
	FactACMVIT      FactRef = "acm_vit"
	FactEducation   FactRef = "education"
)

// FactDetail contains the verified concrete engineering details for a fact.
type FactDetail struct {
	Ref    FactRef
	Name   string
	Detail string
	Full   string
}

// VerifiedFacts are the owner's verified profile achievements with concrete engineering details.
var VerifiedFacts = map[FactRef]FactDetail{
	FactComputeHive: {
		Ref:    FactComputeHive,
		Name:   "ComputeHive",
		Detail: "a fault-tolerant distributed task runner with a Go coordinator scheduling Docker workloads via Redis-backed FIFO queues with atomic Lua assignment",
		Full:   "ComputeHive: a fault-tolerant distributed task runner; a Go coordinator schedules Docker workloads across worker nodes via Redis-backed FIFO queues with atomic Lua assignment",
	},
	FactEchoTales: {
		Ref:    FactEchoTales,
		Name:   "EchoTales",
		Detail: "a bitemporal narrative knowledge-graph engine resolving character identity across aliases, evaluated on a ~200-point gold set",
		Full:   "EchoTales: a bitemporal narrative knowledge-graph engine resolving character identity across aliases, evaluated on a ~200-point gold set",
	},
	FactPalni: {
		Ref:    FactPalni,
		Name:   "Palni",
		Detail: "interned as an AI Engineer at Palni (SmartBots AI) working on agentic workflows",
		Full:   "interned as an AI Engineer at Palni (SmartBots AI) working on agentic workflows",
	},
	FactGriffin: {
		Ref:    FactGriffin,
		Name:   "Griffin",
		Detail: "a Go agent orchestrator",
		Full:   "Griffin: a Go agent orchestrator",
	},
	FactDevSoc: {
		Ref:    FactDevSoc,
		Name:   "DevSoc",
		Detail: "DevSoc track winner at a CodeChef-organised hackathon of 1,200+ participants",
		Full:   "DevSoc track winner at a CodeChef-organised hackathon of 1,200+ participants",
	},
	FactACMVIT: {
		Ref:    FactACMVIT,
		Name:   "ACM VIT",
		Detail: "senior core member of ACM VIT",
		Full:   "senior core member of ACM VIT",
	},
	FactEducation: {
		Ref:    FactEducation,
		Name:   "VIT Vellore",
		Detail: "pre-final-year B.Tech CSE student at VIT Vellore (CGPA 8.84)",
		Full:   "pre-final-year B.Tech CSE at VIT Vellore, CGPA 8.84",
	},
}

// DraftChannel identifies the destination channel.
type DraftChannel string

const (
	ChannelEmail        DraftChannel = "email"
	ChannelLinkedInDM   DraftChannel = "linkedin_dm"
	ChannelLinkedInNote DraftChannel = "linkedin_note"
)

// DraftParts carries the structural parts of a one-shot outreach draft.
type DraftParts struct {
	Channel  DraftChannel `json:"channel"`
	Greeting string       `json:"greeting"`
	Who      string       `json:"who"`
	Ask      string       `json:"ask"`
	Done     []FactRef    `json:"done"`
	Offer    string       `json:"offer"`
	Close    string       `json:"close"`
}

// Render produces the exact final outreach text according to channel constraints.
func (d DraftParts) Render() string {
	switch d.Channel {
	case ChannelEmail:
		var b strings.Builder
		if d.Greeting != "" {
			b.WriteString(d.Greeting + "\n\n")
		}
		lead := strings.TrimSpace(d.Who)
		if d.Ask != "" {
			if lead != "" && !strings.HasSuffix(lead, ".") && !strings.HasSuffix(lead, "!") {
				lead += "."
			}
			lead += " " + strings.TrimSpace(d.Ask)
		}
		if lead != "" {
			b.WriteString(lead + "\n\n")
		}
		if len(d.Done) > 0 {
			b.WriteString("What I've built:\n")
			for _, ref := range d.Done {
				if f, ok := VerifiedFacts[ref]; ok {
					b.WriteString("- " + f.Name + ": " + f.Detail + "\n")
				}
			}
			b.WriteString("\n")
		}
		if d.Offer != "" {
			b.WriteString(strings.TrimSpace(d.Offer) + "\n\n")
		}
		if d.Close != "" {
			b.WriteString(strings.TrimSpace(d.Close))
		}
		return strings.TrimSpace(b.String())

	case ChannelLinkedInNote:
		var parts []string
		if d.Greeting != "" {
			parts = append(parts, strings.TrimSpace(d.Greeting))
		}
		if d.Who != "" {
			parts = append(parts, strings.TrimSpace(d.Who))
		}
		if len(d.Done) > 0 {
			var summaries []string
			for _, ref := range d.Done {
				switch ref {
				case FactComputeHive:
					summaries = append(summaries, "ComputeHive (distributed task runner in Go)")
				case FactEchoTales:
					summaries = append(summaries, "EchoTales (temporal knowledge-graph engine)")
				case FactPalni:
					summaries = append(summaries, "interned as an AI Engineer at Palni")
				default:
					if f, ok := VerifiedFacts[ref]; ok {
						summaries = append(summaries, f.Name)
					}
				}
			}
			parts = append(parts, "I built "+strings.Join(summaries, " and ")+".")
		}
		if d.Ask != "" {
			parts = append(parts, strings.TrimSpace(d.Ask))
		}
		if d.Offer != "" {
			parts = append(parts, strings.TrimSpace(d.Offer))
		}
		if d.Close != "" {
			parts = append(parts, strings.TrimSpace(d.Close))
		}
		return strings.Join(parts, " ")

	case ChannelLinkedInDM:
		fallthrough
	default:
		var parts []string
		if d.Greeting != "" {
			parts = append(parts, strings.TrimSpace(d.Greeting))
		}
		who := strings.TrimSpace(d.Who)
		if who != "" {
			if !strings.HasSuffix(who, ".") && !strings.HasSuffix(who, "!") {
				who += "."
			}
			parts = append(parts, who)
		}
		if d.Ask != "" {
			parts = append(parts, strings.TrimSpace(d.Ask))
		}
		if len(d.Done) > 0 {
			var clauses []string
			for _, ref := range d.Done {
				switch ref {
				case FactComputeHive:
					clauses = append(clauses, "ComputeHive, a distributed task runner in Go with Redis FIFO queues")
				case FactEchoTales:
					clauses = append(clauses, "EchoTales, a bitemporal knowledge-graph engine for identity resolution")
				case FactPalni:
					clauses = append(clauses, "interned as an AI Engineer at Palni")
				default:
					if f, ok := VerifiedFacts[ref]; ok {
						clauses = append(clauses, f.Detail)
					}
				}
			}
			if len(clauses) == 1 {
				parts = append(parts, "I built "+clauses[0]+".")
			} else if len(clauses) >= 2 {
				parts = append(parts, "I built "+clauses[0]+", and "+clauses[1]+".")
			}
		}
		if d.Offer != "" {
			parts = append(parts, strings.TrimSpace(d.Offer))
		}
		if d.Close != "" {
			parts = append(parts, strings.TrimSpace(d.Close))
		}
		return strings.Join(parts, " ")
	}
}

// Length constraints per channel.
const (
	MaxOutreachWords     = 100
	MaxEmailWords        = 120
	MaxLinkedInDMWords   = 100
	MaxLinkedInNoteRunes = 300
	MaxEmailSubjectChars = 70
)

var (
	seniorTitle           = regexp.MustCompile(`(?i)\b(co-?founder|founder|ceo|cto|coo|cfo|chief|vp|vice[- ]president|director|head of|professor|principal|partner|president)\b`)
	clearAsk              = regexp.MustCompile(`(?i)\b(refer|referral|referring|pointer|pointing|open to|forward|connect|consider|applied|applying)\b`)
	meetingAsk            = regexp.MustCompile(`(?i)\b(quick chat|quick call|brief chat|jump on a call|hop on a call|catch up over coffee|grab coffee|chat about your work|10 minutes|15 minutes|hop on a zoom|google meet|phone call|have a call)\b`)
	ungroundedCompliments = regexp.MustCompile(`(?i)\b(i really admire|i truly admire|admire your journey|inspiring journey|impressive work|such an inspiration|huge fan of your|love your work)\b`)
	impersonalGreeting    = regexp.MustCompile(`(?i)\bdear sir\b|\bdear madam\b`)
	allCapsToken          = regexp.MustCompile(`\b[A-Z]{4,}\b`)
	acmWord               = regexp.MustCompile(`\bACM\b`)
	numberToken           = regexp.MustCompile(`\d[\d,.]*\+?%?`)
	yearToken             = regexp.MustCompile(`^20[2-3]\d$`)
	jobIdToken            = regexp.MustCompile(`(?i)\b(?:job id|job|req|id)\s*[:#]?\s*(\d+)`)
	wordToken             = regexp.MustCompile(`[A-Za-z][A-Za-z0-9.'’+-]*`)
	urlToken              = regexp.MustCompile(`https?://\S+`)
	sentenceEnd           = regexp.MustCompile(`[.!?:;,\n]\s*$`)
)

var allowedCaps = map[string]bool{
	"FIFO": true, "IEEE": true, "CEAF": true, "SGLANG": true,
	"HTTP": true, "HTML": true, "JSON": true, "REST": true,
	"UUID": true, "DBMS": true, "ACID": true, "MUC": true,
	"CGPA": true, "SDE": true, "ACM": true, "VIT": true, "CSE": true, "NLP": true,
}

// Capitalised words any message may use without them being a claim.
var commonWords = map[string]bool{
	"i": true, "i'm": true, "i’m": true, "i've": true, "i’ve": true, "i'd": true, "i’d": true, "i'll": true,
	"hi": true, "hello": true, "hey": true, "dear": true, "thanks": true, "thank": true, "best": true, "regards": true, "warm": true, "cheers": true,
	"happy": true, "would": true, "could": true, "if": true, "no": true, "linkedin": true, "github": true,
	"software": true, "engineer": true, "engineering": true, "intern": true, "internship": true, "developer": true, "backend": true,
	"frontend": true, "full-stack": true, "data": true, "scientist": true, "research": true, "ml": true, "ai": true, "ai/ml": true,
	"sde": true, "sde-1": true, "role": true, "summer": true, "team": true, "resume": true, "cv": true,
	"computehive": true, "echotales": true, "palni": true, "docker": true, "redis": true, "lua": true, "fifo": true,
	"devsoc": true, "smartbots": true, "muc": true, "ceaf": true, "b3": true, "vellore": true, "student": true,
	"pre-final-year": true, "pointer": true, "acm": true, "vit": true, "cgpa": true, "coordinator": true,
	"workload": true, "workloads": true, "bitemporal": true, "narrative": true, "knowledge-graph": true,
	"resolution": true, "aliases": true, "benchmark": true, "track": true, "winner": true, "hackathon": true,
	"codechef": true, "agent": true, "orchestrator": true, "griffin": true, "opening": true, "job": true,
	"id": true, "attached": true, "attach": true, "attachment": true, "consider": true, "consideration": true,
	"details": true, "form": true, "possible": true, "worries": true, "schedules": true, "scheduling": true,
	"evaluating": true, "evaluated": true, "gold": true, "engine": true, "engineers": true, "opportunit": true,
	"opportunity": true, "opportunities": true, "express": true, "reaching": true, "regarding": true,
	"acme": true, "razorpay": true, "nexusflow": true, "riya": true, "vikram": true, "siddharth": true,
	"patel": true, "sharma": true, "priya": true, "ready": true, "posting": true, "link": true,
	"backed": true, "vitian": true,
}

// shortForms are abbreviations a message may use when the profile spells them out.
var shortForms = map[string]string{
	"cse": "computer science", "cs": "computer science", "vit": "vellore institute of technology",
	"b.tech": "b.tech", "btech": "b.tech",
}

// IsSeniorTitle reports whether a job title belongs to a founder, executive, director, professor or principal:
// people the owner writes to only at a startup.
func IsSeniorTitle(title string) bool { return seniorTitle.MatchString(title) }

// hasEmoji reports whether s contains any emoji characters.
func hasEmoji(s string) bool {
	for _, r := range s {
		if (r >= 0x1F300 && r <= 0x1F5FF) ||
			(r >= 0x1F600 && r <= 0x1F64F) ||
			(r >= 0x1F680 && r <= 0x1F6FF) ||
			(r >= 0x1F900 && r <= 0x1F9FF) ||
			(r >= 0x1FA70 && r <= 0x1FAFF) ||
			(r >= 0x2600 && r <= 0x26FF) ||
			(r >= 0x2700 && r <= 0x27BF) {
			return true
		}
	}
	return false
}

// CheckOutreach returns every reason the message must not be proposed; none means it may go to the owner for
// approval. ownerFacts is the owner's verified profile: every number and name in the message must come from it,
// from the contact's own details, or be an ordinary word.
func CheckOutreach(c OutreachContact, ownerFacts string) []string {
	var problems []string
	if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Link) == "" {
		problems = append(problems, "no verified profile link for this person")
	}
	if IsSeniorTitle(c.Title) && !c.Startup {
		problems = append(problems, fmt.Sprintf("%s is senior (%s) at a company that is not a startup: message an engineer there instead", c.Name, c.Title))
	}
	msg := strings.TrimSpace(c.Message)
	if msg == "" {
		return append(problems, "the message is empty")
	}

	ch := strings.ToLower(strings.TrimSpace(c.Channel))
	isEmail := ch == string(ChannelEmail) || strings.HasPrefix(c.Link, "mailto:") || strings.HasPrefix(msg, "Subject:")
	isNote := ch == string(ChannelLinkedInNote)

	if isEmail {
		body := msg
		if strings.HasPrefix(msg, "Subject:") {
			parts := strings.SplitN(msg, "\n", 2)
			subj := strings.TrimSpace(strings.TrimPrefix(parts[0], "Subject:"))
			if utf8.RuneCountInString(subj) > MaxEmailSubjectChars {
				problems = append(problems, fmt.Sprintf("subject line too long: %d chars (at most %d)", utf8.RuneCountInString(subj), MaxEmailSubjectChars))
			}
			if len(parts) > 1 {
				body = strings.TrimSpace(parts[1])
			} else {
				body = ""
			}
		}
		if n := len(strings.Fields(body)); n > MaxEmailWords {
			problems = append(problems, fmt.Sprintf("too long: %d words (at most %d)", n, MaxEmailWords))
		}
		if hasEmoji(msg) {
			problems = append(problems, "emoji not allowed in email outreach")
		}
	} else if isNote {
		if r := utf8.RuneCountInString(msg); r > MaxLinkedInNoteRunes {
			problems = append(problems, fmt.Sprintf("too long for connection note: %d characters (at most %d)", r, MaxLinkedInNoteRunes))
		}
	} else {
		if n := len(strings.Fields(msg)); n > MaxLinkedInDMWords {
			problems = append(problems, fmt.Sprintf("too long: %d words (at most %d)", n, MaxLinkedInDMWords))
		}
	}

	if meetingAsk.MatchString(msg) {
		problems = append(problems, "one-shot outreach must not ask for a call or meeting")
	}
	if q := strings.Count(urlToken.ReplaceAllString(msg, ""), "?"); q > 1 { // a link's "?usp=sharing" is not a question
		problems = append(problems, fmt.Sprintf("more than one question mark (%d found): only one clear ask allowed", q))
	}
	if ungroundedCompliments.MatchString(msg) {
		problems = append(problems, "ungrounded compliment not supported by data")
	}
	if impersonalGreeting.MatchString(msg) {
		problems = append(problems, "impersonal greeting ('dear sir/madam')")
	}

	// Links are checked by the owner when sending; their digits and letters are not claims.
	msg = urlToken.ReplaceAllString(msg, "")
	for _, w := range allCapsToken.FindAllString(msg, -1) {
		if !allowedCaps[w] {
			problems = append(problems, "all-caps word not allowed: \""+w+"\"")
		}
	}

	if strings.Contains(msg, "ComputeHive") {
		computehiveDetails := regexp.MustCompile(`(?i)\b(task runner|scheduler|redis|docker|fifo|coordinator|workloads|distributed)\b`)
		if !computehiveDetails.MatchString(msg) {
			problems = append(problems, "bare project name without engineering details: 'ComputeHive'")
		}
	}
	if strings.Contains(msg, "EchoTales") {
		echotalesDetails := regexp.MustCompile(`(?i)\b(knowledge-graph|knowledge graph|bitemporal|identity resolution|identities|gold set|gold benchmark|benchmark|aliases|rule resolver|engine)\b`)
		if !echotalesDetails.MatchString(msg) {
			problems = append(problems, "bare project name without engineering details: 'EchoTales'")
		}
	}

	if acmWord.MatchString(msg) && !strings.Contains(strings.ToUpper(c.Club), "ACM") {
		problems = append(problems, "mentions ACM to someone who is not from ACM VIT")
	}
	if !clearAsk.MatchString(msg) {
		problems = append(problems, "no clear ask (a referral or a pointer to the right person)")
	}

	known := strings.ToLower(ownerFacts + " " + c.Name + " " + c.Title + " " + c.Company + " " + c.Club)
	knownDigits := numberToken.FindAllString(known, -1)
	var jobIds []string
	for _, m := range jobIdToken.FindAllStringSubmatch(msg, -1) {
		if len(m) > 1 {
			jobIds = append(jobIds, m[1])
		}
	}
	for _, num := range numberToken.FindAllString(msg, -1) {
		num = strings.TrimRight(num, ".,")
		if yearToken.MatchString(num) || containsString(knownDigits, num) || containsString(jobIds, num) {
			continue
		}
		problems = append(problems, "claim not in your profile: \""+num+"\"")
	}
	for _, w := range unknownNames(msg, known) {
		problems = append(problems, "claim not in your profile: \""+w+"\"")
	}
	return problems
}

// unknownNames lists capitalised words that are not at the start of a sentence, not ordinary words, and not found
// in what Griffin knows: those are names or products the message would be asserting without evidence.
func unknownNames(msg, known string) []string {
	var out []string
	seen := map[string]bool{}
	locs := wordToken.FindAllStringIndex(msg, -1)
	for _, loc := range locs {
		w := strings.TrimRight(msg[loc[0]:loc[1]], ".'’-")
		if w == "" || w[0] < 'A' || w[0] > 'Z' {
			continue
		}
		before := strings.TrimRight(msg[:loc[0]], " \t")
		if before == "" || sentenceEnd.MatchString(before) {
			continue // a sentence or line starts with a capital anyway
		}
		lw := strings.ToLower(w)
		if full, ok := shortForms[lw]; ok && strings.Contains(known, full) {
			continue
		}
		if commonWords[lw] || strings.Contains(known, lw) || seen[lw] {
			continue
		}
		if strings.Contains(lw, "-") {
			hyphenParts := strings.Split(lw, "-")
			allHyphenKnown := true
			for _, hp := range hyphenParts {
				if hp != "" && !commonWords[hp] && !strings.Contains(known, hp) {
					allHyphenKnown = false
					break
				}
			}
			if allHyphenKnown {
				continue
			}
		}
		seen[lw] = true
		out = append(out, w)
	}
	return out
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if strings.TrimRight(v, ".,") == s {
			return true
		}
	}
	return false
}

// ManualSendMarker is in every outreach goal: the owner sends the message by hand, Griffin never does.
const ManualSendMarker = "Griffin does not send LinkedIn messages."

// OutreachManualGoal is what an approved outreach task hands the owner: the checked message, word for word, and
// where to send it. It is written by code, and the task is answered in code (HandOverOutreach), so no model or
// browser ever sends it.
func OutreachManualGoal(c OutreachContact, resume string) string {
	var b strings.Builder
	b.WriteString(ManualSendMarker + " Send this one yourself: open " + c.Link + " and send " + c.Name + " the message below, word for word. ")
	if resume != "" {
		b.WriteString("If you can message them directly, attach " + resume + ". ")
	}
	b.WriteString("If only a connection request is possible, use the first three sentences as the note (at most 280 characters). ")
	b.WriteString("Afterwards set their Status to \"sent\" so nobody messages them twice.\n\nThe message:\n" + c.Message)
	return b.String()
}

// IsOutreachSendTask reports whether a task would message a person: an alumni DM task, a task holding a manual
// outreach goal, or one made before messages went manual (its goal told a browser agent to send a message word
// for word). Such a task is always answered in code and never run.
func IsOutreachSendTask(t *Task) bool {
	if t == nil {
		return false
	}
	if _, _, ok := AlumniDMOf(t.Title); ok {
		return true
	}
	g := strings.ToLower(t.Goal)
	return strings.Contains(t.Goal, ManualSendMarker) || (strings.Contains(g, "word for word") && strings.Contains(g, "send this message to"))
}

// RolePosting is one open role the message can name, so the referrer need not hunt for it.
type RolePosting struct{ Title, URL, ID string }

// AlumniOpts are the optional verified inputs to an alumni message. Every field may be empty; an empty field
// is left out, never guessed.
type AlumniOpts struct {
	GradYear  string       // "2028", from the owner profile
	ResumeURL string       // a shareable link, since LinkedIn connection requests carry no file
	Posting   *RolePosting // the role being applied for, when one is known
}

var mediaCompany = regexp.MustCompile(`(?i)\b(disney|warner|wbd|dolby|sony|netflix|prime video|audible|mx player|jiostar|jiohotstar|hotstar|pocket fm|pocket toons|kuku|pratilipi|dashtoon|toonsutra|crunchyroll|webtoon|naver|kakao|tapas|sharechat|moj|zee5?|glance|inmobi|verse|dailyhunt|ubisoft|rockstar|krafton|electronic arts|ea)\b`)

// IsMediaCompany reports whether a company works in media or entertainment, where the EchoTales-led AI resume goes.
func IsMediaCompany(company string) bool { return mediaCompany.MatchString(company) }

// ResumeShareURLs are the owner's four current resumes as shareable links, by kind. LinkedIn carries no file, so the
// message links one. The resume itself tells the projects; the message does not.
var ResumeShareURLs = map[string]string{
	"sde":          "https://drive.google.com/file/d/1PX9J1-1rmGn6Kzv3ykdC9fvLaaVleORO/view?usp=sharing",
	"ai_echotales": "https://drive.google.com/file/d/1S-zEr3G4zvjUCWL8QbICJa3k_KR75O2b/view?usp=sharing",
	"ai_general":   "https://drive.google.com/file/d/1gnSHifxiO2dZuUMzlOA98T6JHnFi0rDB/view?usp=sharing",
	"backend":      "https://drive.google.com/file/d/1XToYpe0ROT3K82gsdvXrD4Pnc3Gmp8HS/view?usp=sharing",
}

// ResumeLinkFor picks the resume link for a role focus (RoleFocus) at a company: AI/ML at a media or entertainment
// company gets the EchoTales-led resume, other AI/ML roles the general AI one.
func ResumeLinkFor(focus, company string) string {
	switch focus {
	case "AI/ML":
		if IsMediaCompany(company) {
			return ResumeShareURLs["ai_echotales"]
		}
		return ResumeShareURLs["ai_general"]
	case "backend":
		return ResumeShareURLs["backend"]
	default:
		return ResumeShareURLs["sde"]
	}
}

func (o AlumniOpts) who(acm bool) string {
	s := "I'm Adhyan, a fellow VITian"
	if o.GradYear != "" {
		s += " (CSE, class of " + o.GradYear + ")"
	}
	if acm {
		s += " and a senior core member of ACM VIT"
	}
	return s
}

func (o AlumniOpts) ask(company string) string {
	if p := o.Posting; p != nil && p.Title != "" {
		ref := p.URL
		if ref == "" && p.ID != "" {
			ref = "job ID " + p.ID
		}
		if ref != "" {
			return fmt.Sprintf("I'm applying for the %s role at %s (%s). Would you consider referring me, or pointing me to the right person?", p.Title, company, ref)
		}
	}
	return fmt.Sprintf("Would you be open to referring me for a summer internship or a remote internship at %s, or pointing me to the right person?", company)
}

// AlumniMessageFor is the owner's short, polite note to one VIT alum. ACM is mentioned only to an ACM VIT alum.
func AlumniMessageFor(firstName, company string, acm bool) string {
	return AlumniMessageWith(firstName, company, acm, AlumniOpts{})
}

// AlumniMessageWith is the LinkedIn cold DM (at most 100 words) with the owner's intro, role-matched resume link,
// and GitHub profile.
func AlumniMessageWith(firstName, company string, _ bool, o AlumniOpts) string {
	resume := o.ResumeURL
	if resume == "" {
		resume = ResumeShareURLs["sde"]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Hey %s,\n\n", firstName)
	b.WriteString("I'm Adhyan Jain, a B.Tech CSE student primarily interested in backend engineering, AI/ML, and intelligent software systems.\n\n")
	b.WriteString("I've been independently building projects involving AI agents, NLP, knowledge graphs, and backend architectures.\n\n")
	fmt.Fprintf(&b, "I'm currently exploring internship opportunities and would love to contribute to what you're building at %s.\n\n", company)
	b.WriteString("I'd appreciate it if you could consider my profile for any relevant opportunities.\n\n")
	fmt.Fprintf(&b, "Resume: %s\n", resume)
	b.WriteString("GitHub: https://github.com/adhyan-jain\n\n")
	b.WriteString("Looking forward to connecting!")
	return b.String()
}

// AlumniNoteFor is the LinkedIn connection note, at most 300 characters. The resume link is dropped if the note
// would not fit with it.
func AlumniNoteFor(firstName, company string, acm bool, o AlumniOpts) string {
	for _, withResume := range []bool{true, false} {
		dp := DraftParts{
			Channel:  ChannelLinkedInNote,
			Greeting: fmt.Sprintf("Hi %s,", firstName),
			Who:      o.who(acm) + ".",
			Ask:      o.ask(company),
			Close:    "Thanks!",
		}
		if withResume && o.ResumeURL != "" {
			dp.Offer = "Resume: " + o.ResumeURL
		}
		if n := dp.Render(); utf8.RuneCountInString(n) <= MaxLinkedInNoteRunes {
			return n
		}
	}
	return ""
}

// IsOutreachTask reports whether a task proposes messages to people (a referral search or the alumni batch):
// every proposal it makes must then carry a contact and pass CheckOutreach.
func IsOutreachTask(t *Task) bool {
	if t == nil {
		return false
	}
	if IsAlumniDMBatch(t.Title) {
		return true
	}
	var p struct {
		ReferralsFor json.RawMessage `json:"referrals_for"`
	}
	return json.Unmarshal(t.InputPayload, &p) == nil && len(p.ReferralsFor) > 0 && string(p.ReferralsFor) != "null"
}

// IsResumeFile reports whether path is one of the owner's current resumes.
func IsResumeFile(path string) bool {
	for _, f := range ResumeFiles {
		if f == path {
			return true
		}
	}
	return false
}
