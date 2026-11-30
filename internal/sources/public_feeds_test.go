package sources

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
)

func TestPublicFeeds_ParsersAndTrashFilter(t *testing.T) {
	// 1. SimplifyJobs
	sjJSON := []byte(`[
		{"company_name":"Stripe","title":"Software Engineer Intern","active":true,"is_visible":true,"date_posted":1775340461,"url":"https://stripe.com/jobs/1","locations":["Bengaluru, India"]},
		{"company_name":"USOnly","title":"SWE Intern","active":true,"is_visible":true,"date_posted":1775340461,"url":"https://us.example/1","locations":["San Francisco, CA"]},
		{"company_name":"ClosedCo","title":"SWE Intern","active":false,"is_visible":true,"date_posted":1775340461,"url":"https://closed.example/1","locations":["Bengaluru, India"]}
	]`)
	sj, err := ParseSimplifyJobs(sjJSON)
	require.NoError(t, err)
	require.Len(t, sj, 1)
	assert.Equal(t, "Stripe", sj[0].Company)
	assert.True(t, Fits(sj[0]))

	// 2. RemoteOK
	rokJSON := []byte(`[
		{"legal":"metadata"},
		{"company":"PostHog","position":"Backend Engineer Intern","location":"Worldwide","apply_url":"https://posthog.com/apply","tags":["golang","intern"],"salary_min":60000,"salary_max":80000,"epoch":1775340461},
		{"company":"SalesCo","position":"Sales Intern","location":"Worldwide","apply_url":"https://sales.example","tags":["sales"]}
	]`)
	rok, err := ParseRemoteOK(rokJSON)
	require.NoError(t, err)
	require.Len(t, rok, 1)
	assert.Equal(t, "PostHog", rok[0].Company)
	assert.True(t, Fits(rok[0]))

	// 3. Remotive
	remJSON := []byte(`{"jobs":[
		{"title":"Junior AI Engineer","company_name":"ModalLabs","url":"https://modal.com/j/1","candidate_required_location":"Worldwide","salary":"$80k","publication_date":"2026-11-29T10:00:00"}
	]}`)
	rem, err := ParseRemotive(remJSON)
	require.NoError(t, err)
	require.Len(t, rem, 1)
	assert.True(t, Fits(rem[0]))

	// 4. Himalayas
	himJSON := []byte(`{"jobs":[
		{"title":"Backend Developer","companyName":"Linear","applicationLink":"https://linear.app/jobs/1","locationRestrictions":["India"],"seniority":["Entry-level"],"minSalary":50000,"maxSalary":70000,"currency":"USD","pubDate":1775340461}
	]}`)
	him, err := ParseHimalayas(himJSON)
	require.NoError(t, err)
	require.Len(t, him, 1)
	assert.True(t, Fits(him[0]))

	// 5. HN Who is hiring
	hnJSON := []byte(`{"children":[
		{"id":999,"created_at":"2026-11-29T12:00:00Z","text":"AcmeAI | Backend &amp; AI Engineer (Intern / New Grad) | Remote (Worldwide) | https://acme.ai/jobs"}
	]}`)
	hn, err := ParseHNWhoIsHiring(hnJSON)
	require.NoError(t, err)
	require.Len(t, hn, 1)
	assert.Equal(t, "AcmeAI", hn[0].Company)
	assert.Equal(t, "https://acme.ai/jobs", hn[0].Link)
	assert.True(t, Fits(hn[0]))

	// 6. Trash filter drops WordPress / non-engineering spam on Internshala
	assert.True(t, IsTrashAggregatorPosting(domain.Posting{Source: Internshala, Title: "WordPress Development Intern", Pay: "₹ 5,000 /month"}))
	assert.False(t, IsTrashAggregatorPosting(domain.Posting{Source: Internshala, Title: "Backend Intern", Pay: "₹ 4,000 /month"}))
	assert.False(t, IsTrashAggregatorPosting(domain.Posting{Source: Internshala, Title: "AI Intern", Pay: "₹ 85,000 /month"}))
	_ = time.Now()
}
