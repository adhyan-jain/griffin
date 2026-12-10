package domain

import (
	"strings"
	"testing"
)

const ownerFacts = `# Owner profile
- Full name: Adhyan Jain
- [f1] Education: B.Tech CSE at VIT Vellore, pre-final year, CGPA 8.84
- [f2] Project: ComputeHive, a distributed task runner in Go with Redis and Docker
- [f3] Project: EchoTales, a bitemporal narrative knowledge-graph engine
- [f4] Experience: AI Engineer intern at Palni (SmartBots AI)
- [f5] Award: won a track at the DevSoc hackathon
- [f6] Club: senior core member of ACM VIT`

func engineer() OutreachContact {
	return OutreachContact{Name: "Riya Sharma", Title: "Software Engineer II", Company: "Razorpay", Link: "https://www.linkedin.com/in/riya-sharma", Club: ""}
}

func TestGoldenFixturesPass(t *testing.T) {
	fixtures := []struct {
		name    string
		contact OutreachContact
	}{
		{
			name: "1. Email Backend Focus",
			contact: OutreachContact{
				Name:    "Riya Sharma",
				Title:   "Engineering Manager",
				Company: "Razorpay",
				Link:    "mailto:riya@razorpay.com",
				Channel: "email",
				Message: "Subject: Summer 2027 Backend Engineering Internship - Adhyan Jain\n\nHi Riya,\n\nI'm Adhyan, a pre-final-year CSE student at VIT (CGPA 8.84). I'm writing to express interest in Summer 2027 backend engineering internship opportunities at Razorpay.\n\nI built ComputeHive, a distributed task runner in Go that schedules Docker workloads via Redis-backed FIFO queues with atomic Lua assignment. I also built EchoTales, a bitemporal narrative knowledge-graph engine evaluated on a gold benchmark.\n\nWould you consider referring me for backend engineering internship roles at Razorpay, or pointing me to the right person?\n\nMy resume is attached, and I would be glad to share any referral details needed. Thanks so much for your time, and no worries if not possible!\n\nBest regards,\nAdhyan Jain",
			},
		},
		{
			name: "2. Email AI/ML Focus",
			contact: OutreachContact{
				Name:    "Vikram Singh",
				Title:   "Team Lead",
				Company: "Razorpay",
				Link:    "mailto:vikram@razorpay.com",
				Channel: "email",
				Message: "Subject: Summer 2027 AI/ML Engineering Internship - Adhyan Jain\n\nHi Vikram,\n\nI'm Adhyan, a pre-final-year CSE student at VIT (CGPA 8.84). I'm reaching out regarding Summer 2027 AI/ML engineering internship opportunities at Razorpay.\n\nI interned as an AI Engineer at Palni (SmartBots AI) working on agentic workflows, and built EchoTales, a bitemporal narrative knowledge-graph engine resolving character identity evaluated on a gold set.\n\nWould you be open to referring me for AI/ML engineering internship roles at Razorpay, or pointing me to the right person?\n\nMy resume is attached, and I can share any details needed for the referral. Thank you so much for your consideration, and no worries at all if not possible!\n\nBest regards,\nAdhyan Jain",
			},
		},
		{
			name: "3. LinkedIn DM to ACM VIT Alum",
			contact: OutreachContact{
				Name:    "Riya Sharma",
				Title:   "Software Engineer",
				Company: "Razorpay",
				Link:    "https://www.linkedin.com/in/riya-sharma",
				Club:    "ACM VIT",
				Channel: "linkedin_dm",
				Message: "Hi Riya, hope you're doing well! I'm Adhyan, a pre-final-year CSE student at VIT and a senior core member of ACM VIT. I saw you're at Razorpay and I'm looking for a Summer 2027 SDE internship. I built ComputeHive, a distributed task runner in Go with Redis FIFO queues, and interned as an AI Engineer at Palni. Would you be open to referring me for engineering internship roles at Razorpay, or pointing me to the right person? My resume is attached and I can provide anything the referral form needs. Thanks so much, no worries if not possible! Best, Adhyan",
			},
		},
		{
			name: "4. LinkedIn DM to Non-ACM Alum with Posting",
			contact: OutreachContact{
				Name:    "Siddharth Patel",
				Title:   "Software Engineer",
				Company: "Razorpay",
				Link:    "https://www.linkedin.com/in/siddharth-patel",
				Channel: "linkedin_dm",
				Message: "Hi Siddharth, hope you're doing well! I'm Adhyan, a pre-final-year CSE student at VIT Vellore. I saw the Backend Engineer Intern opening at Razorpay (Job ID 4192) and am applying. I built ComputeHive, a distributed task runner in Go scheduling Docker workloads via Redis queues, and interned as an AI Engineer at Palni. Would you consider referring me for this role? My resume is attached and I'm happy to provide any referral details. Thanks so much for your time, no worries if not possible! Best, Adhyan",
			},
		},
		{
			name: "5. LinkedIn Connection Note",
			contact: OutreachContact{
				Name:    "Riya Sharma",
				Title:   "Software Engineer",
				Company: "Razorpay",
				Link:    "https://www.linkedin.com/in/riya-sharma",
				Channel: "linkedin_note",
				Message: "Hi Riya, I'm Adhyan, a pre-final-year CSE student at VIT. I built ComputeHive (a distributed Go task runner) and interned as an AI Engineer at Palni. Would you be open to referring me for Summer 2027 SDE intern roles at Razorpay? Resume ready. Thanks!",
			},
		},
	}

	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			problems := CheckOutreach(tc.contact, ownerFacts)
			if len(problems) != 0 {
				t.Fatalf("golden fixture %q must pass; got: %v", tc.name, problems)
			}
		})
	}
}

func TestTheKurtKeutzerEmailIsRejected(t *testing.T) {
	c := OutreachContact{
		Name:    "Kurt Keutzer",
		Title:   "Co-founder; Professor, UC Berkeley",
		Company: "NexusFlow",
		Link:    "https://www.linkedin.com/in/kurtkeutzer",
		Message: "Dear Professor Keutzer, I'm Adhyan Jain, a pre-final-year CSE student at VIT and a senior core member of ACM VIT, where I lead our systems track. " +
			"I've been following NexusFlow's work on agentic models and have written SGLang guides for our club, and my ComputeHive scheduler has run over 1,000 jobs. " +
			"I interned as an AI Engineer at Palni and won a track at the DevSoc hackathon. I would be grateful for a referral for the Software Engineer Intern role, " +
			"or any advice on how to stand out. I'd be happy to share my resume. Thank you so much for your time and consideration, and no worries at all if it's not possible.",
	}
	problems := CheckOutreach(c, ownerFacts)
	joined := strings.Join(problems, " | ")
	for _, want := range []string{"senior", "ACM", "too long", "SGLang", "1,000"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the Keutzer draft must be rejected for %q; got: %s", want, joined)
		}
	}
}

func TestAShortGroundedMessageToAnEngineerPasses(t *testing.T) {
	c := engineer()
	c.Message = "Hi Riya, I'm Adhyan, a pre-final-year CSE student at VIT. I'm applying for the SDE Intern role at Razorpay. " +
		"I built ComputeHive, a distributed task runner in Go with Redis and Docker, and interned as an AI Engineer at Palni. Would you be open to referring me? Happy to share my resume."
	if p := CheckOutreach(c, ownerFacts); len(p) != 0 {
		t.Fatalf("a short, factual message to an engineer must pass: %v", p)
	}
}

func TestSeniorPeopleAreOnlyForStartups(t *testing.T) {
	for _, title := range []string{"Co-Founder & CEO", "CTO", "VP Engineering", "Director of Engineering", "Head of AI", "Professor", "Principal Engineer", "Founder"} {
		if !IsSeniorTitle(title) {
			t.Errorf("%q is senior", title)
		}
	}
	for _, title := range []string{"Software Engineer", "SDE-2", "Senior Software Engineer", "ML Engineer", "Engineering Manager", "Backend Developer"} {
		if IsSeniorTitle(title) {
			t.Errorf("%q is not senior: message them", title)
		}
	}
	c := engineer()
	c.Title, c.Message = "Co-founder & CTO", "Hi Riya, I'm Adhyan, a CSE student at VIT. Would you be open to referring me for the SDE Intern role?"
	if p := CheckOutreach(c, ownerFacts); !strings.Contains(strings.Join(p, " "), "senior") {
		t.Fatalf("a CTO at a non-startup is refused: %v", p)
	}
	c.Startup = true
	if p := CheckOutreach(c, ownerFacts); len(p) != 0 {
		t.Fatalf("at a startup the founders are the right people: %v", p)
	}
}

func TestACMIsMentionedOnlyToACMPeople(t *testing.T) {
	c := engineer()
	c.Message = "Hi Riya, I'm Adhyan, a CSE student at VIT and a senior core member of ACM VIT. Would you be open to referring me for the SDE Intern role?"
	if p := CheckOutreach(c, ownerFacts); !strings.Contains(strings.Join(p, " "), "ACM") {
		t.Fatalf("ACM is not mentioned to someone outside ACM: %v", p)
	}
	c.Club = "ACM VIT"
	if p := CheckOutreach(c, ownerFacts); len(p) != 0 {
		t.Fatalf("to an ACM VIT alum it is the best opener: %v", p)
	}
}

func TestAContactNeedsAVerifiedProfileLinkAndAClearAsk(t *testing.T) {
	c := engineer()
	c.Link = ""
	c.Message = "Hi Riya, I'm Adhyan, a CSE student at VIT. Would you be open to referring me for the SDE Intern role?"
	if p := CheckOutreach(c, ownerFacts); !strings.Contains(strings.Join(p, " "), "profile link") {
		t.Fatalf("no link, no message: %v", p)
	}
	c = engineer()
	c.Message = "Hi Riya, I'm Adhyan, a CSE student at VIT. I built ComputeHive."
	if p := CheckOutreach(c, ownerFacts); !strings.Contains(strings.Join(p, " "), "ask") {
		t.Fatalf("a message must ask for something: %v", p)
	}
}

func TestTheAlumniMessageNamesACMOnlyForACMPeopleAndIsShort(t *testing.T) {
	plain := AlumniMessageFor("Riya", "Razorpay", false)
	acm := AlumniMessageFor("Riya", "Razorpay", true)
	for _, m := range []string{plain, acm} {
		if strings.Contains(m, "ACM") {
			t.Fatalf("cold DM template must not mention ACM:\n%s", m)
		}
		c := engineer()
		c.Message = m
		if p := CheckOutreach(c, ownerFacts); len(p) != 0 {
			t.Errorf("the owner's own template must pass the rules: %v\n%s", p, m)
		}
	}
}

func TestTheSendGoalIsBuiltByCodeFromTheCheckedMessage(t *testing.T) {
	c := engineer()
	c.Message = "Hi Riya, would you be open to referring me for the SDE Intern role?"
	goal := OutreachManualGoal(c, "")
	if !strings.Contains(goal, c.Link) || !strings.Contains(goal, c.Message) || !strings.Contains(goal, ManualSendMarker) {
		t.Fatalf("goal: %s", goal)
	}
	if strings.Contains(goal, "browser") || strings.Contains(goal, "tool calls") {
		t.Fatalf("the goal is for the owner, never an agent: %s", goal)
	}
}

func TestOutreachSendTasksAreRecognisedIncludingOldOnes(t *testing.T) {
	c := engineer()
	c.Message = "Hi Riya, would you be open to referring me for SDE roles?"
	old := "Open " + c.Link + " in the owner's signed-in browser and send this message to Riya, word for word. The message:\nhi"
	for _, tk := range []*Task{
		{Title: AlumniDMPrefix + "Riya Sen - Razorpay", Goal: "x"},
		{Title: "Message Riya - Acme", Goal: OutreachManualGoal(c, "")},
		{Title: "Message Riya - Acme", Goal: old},
	} {
		if !IsOutreachSendTask(tk) {
			t.Errorf("not recognised: %q", tk.Title)
		}
	}
	if IsOutreachSendTask(&Task{Title: "Apply to Acme", Goal: "Submit my application"}) || IsOutreachSendTask(nil) {
		t.Error("an ordinary task is not an outreach send")
	}
}

func TestTheAlumniMessageIsOneShotWithoutMeetingAsks(t *testing.T) {
	for _, acm := range []bool{false, true} {
		m := AlumniMessageFor("Riya", "Razorpay", acm)
		mLower := strings.ToLower(m)
		for _, bad := range []string{"quick chat", "quick call", "grab coffee", "hop on a call", "10 minutes", "like you were"} {
			if strings.Contains(mLower, bad) {
				t.Errorf("acm=%v: message contains meeting ask %q:\n%s", acm, bad, m)
			}
		}
		if !strings.Contains(mLower, "consider") && !strings.Contains(mLower, "referring") && !strings.Contains(mLower, "pointing") {
			t.Errorf("acm=%v: message must contain clear ask:\n%s", acm, m)
		}
	}
}

func TestOneShotRejections(t *testing.T) {
	t.Run("meeting ask refused", func(t *testing.T) {
		c := engineer()
		c.Message = "Hi Riya, I built ComputeHive (a Go task runner). Would you be open to a quick chat about your work?"
		p := CheckOutreach(c, ownerFacts)
		if !strings.Contains(strings.Join(p, " "), "call or meeting") {
			t.Fatalf("expected meeting ask rejection, got: %v", p)
		}
	})

	t.Run("more than one question mark refused", func(t *testing.T) {
		c := engineer()
		c.Message = "Hi Riya, I built ComputeHive (a Go task runner). Would you refer me? Can I send my resume?"
		p := CheckOutreach(c, ownerFacts)
		if !strings.Contains(strings.Join(p, " "), "more than one question mark") {
			t.Fatalf("expected multiple question mark rejection, got: %v", p)
		}
	})

	t.Run("ungrounded compliment refused", func(t *testing.T) {
		c := engineer()
		c.Message = "Hi Riya, I really admire your journey at Razorpay. I built ComputeHive (a Go task runner). Would you refer me?"
		p := CheckOutreach(c, ownerFacts)
		if !strings.Contains(strings.Join(p, " "), "ungrounded compliment") {
			t.Fatalf("expected ungrounded compliment rejection, got: %v", p)
		}
	})

	t.Run("impersonal greeting refused", func(t *testing.T) {
		c := engineer()
		c.Message = "Dear Sir/Madam, I built ComputeHive (a Go task runner). Would you refer me?"
		p := CheckOutreach(c, ownerFacts)
		if !strings.Contains(strings.Join(p, " "), "impersonal greeting") {
			t.Fatalf("expected impersonal greeting rejection, got: %v", p)
		}
	})

	t.Run("all caps word refused", func(t *testing.T) {
		c := engineer()
		c.Message = "Hi Riya, I built ComputeHive (a Go task runner). PLEASE consider referring me."
		p := CheckOutreach(c, ownerFacts)
		if !strings.Contains(strings.Join(p, " "), "all-caps") {
			t.Fatalf("expected all-caps rejection, got: %v", p)
		}
	})

	t.Run("bare project name refused", func(t *testing.T) {
		c := engineer()
		c.Message = "Hi Riya, I'm Adhyan from VIT. I built ComputeHive. Would you consider referring me?"
		p := CheckOutreach(c, ownerFacts)
		if !strings.Contains(strings.Join(p, " "), "bare project name") {
			t.Fatalf("expected bare project name rejection, got: %v", p)
		}
	})

	t.Run("emoji in email refused", func(t *testing.T) {
		c := engineer()
		c.Channel = "email"
		c.Link = "mailto:riya@razorpay.com"
		c.Message = "Subject: Summer 2027 Internship\n\nHi Riya 👋, I built ComputeHive, a distributed task runner in Go. Would you consider referring me?"
		p := CheckOutreach(c, ownerFacts)
		if !strings.Contains(strings.Join(p, " "), "emoji") {
			t.Fatalf("expected emoji rejection in email, got: %v", p)
		}
	})

	t.Run("overlength connection note refused", func(t *testing.T) {
		c := engineer()
		c.Channel = "linkedin_note"
		c.Message = strings.Repeat("This is a long connection note that exceeds 300 characters. ", 7)
		p := CheckOutreach(c, ownerFacts)
		if !strings.Contains(strings.Join(p, " "), "too long for connection note") {
			t.Fatalf("expected connection note overlength rejection, got: %v", p)
		}
	})
}

func TestDraftPartsRender(t *testing.T) {
	dp := DraftParts{
		Channel:  ChannelEmail,
		Greeting: "Hi Priya,",
		Who:      "I'm Adhyan, a pre-final-year CSE student at VIT (CGPA 8.84)",
		Ask:      "I'm looking for an SDE internship at Acme and would be grateful if you'd consider referring me, or point me to the right person.",
		Done:     []FactRef{FactComputeHive, FactEchoTales},
		Offer:    "I've attached my resume. If a referral needs anything else, I'll send it right away.",
		Close:    "Thank you for your time, and no worries at all if it's not possible.\n\nBest regards,\nAdhyan Jain",
	}

	renderedEmail := dp.Render()
	if !strings.Contains(renderedEmail, "What I've built:") || !strings.Contains(renderedEmail, "ComputeHive") {
		t.Fatalf("expected email bullet list in render, got:\n%s", renderedEmail)
	}

	dpNote := DraftParts{
		Channel:  ChannelLinkedInNote,
		Greeting: "Hi Priya,",
		Who:      "VIT CSE student here (CGPA 8.84), looking for an SDE internship at Acme",
		Ask:      "Would you consider a referral?",
		Done:     []FactRef{FactComputeHive, FactEchoTales},
		Offer:    "Happy to share my resume.",
		Close:    "Thank you!",
	}
	renderedNote := dpNote.Render()
	if len([]rune(renderedNote)) > 300 {
		t.Fatalf("rendered note exceeds 300 runes: %d", len([]rune(renderedNote)))
	}
}

func TestTheOwnersRealProfileWordingBacksTheTemplate(t *testing.T) {
	profile := "- Full name: Adhyan Jain\n- Education: B.Tech in Computer Science and Engineering, Vellore Institute of Technology (VIT)\n- Expected graduation: 2028\n" +
		"- [computehive] ComputeHive: distributed task runner in Go, Redis, Docker\n- [palni] AI Engineer Intern, Palni\n" +
		"- [acm-recruitment] ACM - VIT Student Chapter (Senior Core Member)"
	for _, acm := range []bool{false, true} {
		c := engineer()
		c.Message = AlumniMessageFor("Riya", "Razorpay", acm)
		if acm {
			c.Club = "ACM VIT"
		}
		if p := CheckOutreach(c, profile); len(p) != 0 {
			t.Errorf("acm=%v: the template must pass against the real profile wording: %v", acm, p)
		}
	}
}

func TestAlumniNoteAndDMNameNoProjectAndLinkTheRightResume(t *testing.T) {
	cases := []struct{ role, company, want string }{
		{"Backend Engineer", "Razorpay", "backend"},
		{"Software Engineer", "Razorpay", "sde"},
		{"ML Engineer", "Razorpay", "ai_general"},
		{"ML Engineer", "Pocket FM", "ai_echotales"},
	}
	for _, c := range cases {
		url := ResumeLinkFor(RoleFocus(c.role), c.company)
		if url != ResumeShareURLs[c.want] {
			t.Errorf("%s at %s: want the %s resume, got %s", c.role, c.company, c.want, url)
		}
		o := AlumniOpts{ResumeURL: url, Posting: &RolePosting{Title: "SDE Intern", URL: "https://careers.example.com/jobs/4192"}}
		note := AlumniNoteFor("Riya", c.company, false, o)
		dm := AlumniMessageWith("Riya", c.company, false, o)
		if n := len([]rune(note)); n == 0 || n > 300 {
			t.Errorf("%s: note must fit 300 chars, got %d", c.company, n)
		}
		for _, m := range []string{note, dm} {
			if strings.Contains(m, "ComputeHive") || strings.Contains(m, "EchoTales") || strings.Contains(m, "Palni") {
				t.Errorf("no project in the message: %s", m)
			}
			if !strings.Contains(m, url) {
				t.Errorf("needs resume link: %s", m)
			}
			if m == note && !strings.Contains(m, "fellow VITian") {
				t.Errorf("note needs fellow VITian opener: %s", m)
			}
			if m == dm && (!strings.Contains(m, "Adhyan Jain") || !strings.Contains(m, "https://github.com/adhyan-jain")) {
				t.Errorf("dm needs intro and github link: %s", m)
			}
			ct := engineer()
			ct.Company = c.company
			ct.Message = m
			if m == note {
				ct.Channel = string(ChannelLinkedInNote)
			}
			if p := CheckOutreach(ct, ownerFacts); len(p) != 0 {
				t.Errorf("fails the rules: %v\n%s", p, m)
			}
		}
	}
	if n := AlumniNoteFor("Riya", "Razorpay", false, AlumniOpts{}); strings.Contains(n, "Resume:") || strings.Contains(n, "class of") {
		t.Errorf("absent inputs are left out: %s", n)
	}
}
