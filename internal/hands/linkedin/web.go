package linkedin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// ErrFeedNotObserved means LinkedIn rendered no recognizable feed posts during the scan.
// It is distinct from an empty verified feed: the host may be signed out or LinkedIn's page layout may have changed.
var ErrFeedNotObserved = errors.New("could not verify LinkedIn feed content")

// Page is the part of a browser the web scroller uses. *chromedp based drivers implement it; tests play one.
type Page interface {
	// Eval runs a script in the page and returns its JSON result.
	Eval(ctx context.Context, script string) (json.RawMessage, error)
}

// WebPost is one feed post as the page shows it.
type WebPost struct {
	Author   string   `json:"author"`
	Text     string   `json:"text"`
	Promoted bool     `json:"promoted"`
	URLs     []string `json:"urls"`
}

// feedScript reads the feed posts on screen. For each post it first clicks the post's own "see more" toggle
// (the only thing it ever clicks), then returns the author, the full text, whether it is an ad, and its links.
const feedScript = `(async () => {
  const out = [];
  for (const p of document.querySelectorAll('div[role="listitem"]')) {
    const raw = (p.innerText || '').trim();
    if (!/^Feed post/i.test(raw)) continue;
    const more = Array.from(p.querySelectorAll('button')).find(b => /^(…|\.\.\.)\s*more$/i.test((b.innerText || '').trim()));
    if (more) { more.click(); await new Promise(r => setTimeout(r, 120)); }
    const text = (p.innerText || '').trim().replace(/^Feed post\s*/i, '');
    const menu = p.querySelector('button[aria-label^="Open control menu for post by"]');
    const author = menu ? menu.getAttribute('aria-label').replace(/^Open control menu for post by\s*/i, '').trim() : '';
    const promoted = /(^|\n)\s*(promoted|sponsored)\s*(\n|$)/i.test(text);
    const urls = Array.from(p.querySelectorAll('a[href^="http"]')).map(a => a.href).filter(h => !/linkedin\.com\/(in|company|school|feed|hashtag|posts)\//.test(h) || /\/jobs\//.test(h));
    if (text) out.push({author, text, promoted, urls});
  }
  return out;
})()`

// WebScroller scrolls the LinkedIn feed in a browser window on the laptop and keeps only real job posts.
type WebScroller struct {
	Page           Page
	Classifier     Classifier
	Pause          time.Duration // wait after each scroll; default 1 s
	RefreshOnStuck bool          // reload feed when stalled instead of exiting early
}

// Run scrolls for d and returns the posts that passed every filter, with the reasons others were dropped.
func (s WebScroller) Run(ctx context.Context, d time.Duration) ([]Post, Stats, error) {
	if s.Pause <= 0 {
		s.Pause = 1 * time.Second
	}
	var st Stats
	seen := map[string]bool{}
	var posts []Post
	last, same := "", 0
	for deadline := time.Now().Add(d); time.Now().Before(deadline); {
		onScreen, err := ReadFeed(ctx, s.Page)
		if err != nil {
			return posts, st, err
		}
		if sig := sigOf(onScreen); sig == last {
			if same++; same >= 3 { // the feed stopped moving: refresh if configured, else stop
				if s.RefreshOnStuck {
					if st.Seen == 0 {
						return posts, st, ErrFeedNotObserved
					}
					if _, rerr := s.Page.Eval(ctx, `window.location.href = 'https://www.linkedin.com/feed/'; null`); rerr != nil {
						return posts, st, rerr
					}
					last, same = "", 0
					if !sleep(ctx, 4*time.Second) {
						return posts, st, ctx.Err()
					}
					continue
				}
				st.Stuck = true
				if st.Seen == 0 {
					return posts, st, ErrFeedNotObserved
				}
				return posts, st, nil
			}
		} else {
			last, same = sig, 0
		}
		for _, p := range onScreen {
			key := strings.ToLower(p.Author + "|" + firstN(p.Text, 40))
			if seen[key] {
				continue
			}
			seen[key] = true
			if !Judge(p.Author, p.Text, p.Promoted, &st) {
				continue
			}
			st.Kept-- // only counted once the classifier agrees
			real, cerr := false, error(nil)
			if s.Classifier != nil {
				real, cerr = s.Classifier.IsRealJob(ctx, p.Author, p.Text)
			}
			switch {
			case s.Classifier == nil || cerr != nil:
				st.Unverified++
			case !real:
				st.NotReal++
			default:
				st.Kept++
				posts = append(posts, Post{Author: p.Author, Text: p.Text, URLs: p.URLs})
			}
		}
		if _, err := s.Page.Eval(ctx, `window.scrollBy(0, Math.max(window.innerHeight * 1.25, 900)); null`); err != nil {
			return posts, st, err
		}
		if !sleep(ctx, s.Pause) {
			return posts, st, ctx.Err()
		}
	}
	if st.Seen == 0 {
		return posts, st, ErrFeedNotObserved
	}
	return posts, st, nil
}

// ReadFeed reads the posts on screen, expanding each one's "… more" first.
func ReadFeed(ctx context.Context, page Page) ([]WebPost, error) {
	raw, err := page.Eval(ctx, feedScript)
	if err != nil {
		return nil, fmt.Errorf("could not read the feed: %w", err)
	}
	var posts []WebPost
	if err := json.Unmarshal(raw, &posts); err != nil {
		return nil, fmt.Errorf("could not read the feed: %w", err)
	}
	return posts, nil
}

// Scroll moves the page down by most of a screen.
func Scroll(ctx context.Context, page Page) error {
	_, err := page.Eval(ctx, `window.scrollBy(0, window.innerHeight * 0.8); null`)
	return err
}

func firstN(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func sigOf(ps []WebPost) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.Author + "|" + firstN(p.Text, 40) + ";")
	}
	return b.String()
}

// MoveToWorkspace puts the browser window on a Hyprland workspace without switching to it, so the scroll
// runs out of sight. It does nothing (and says so) where Hyprland is not available.
func MoveToWorkspace(ctx context.Context, workspace int, titleMatch string) error {
	if _, err := exec.LookPath("hyprctl"); err != nil {
		return fmt.Errorf("hyprctl not found: leaving the window where it opened")
	}
	arg := fmt.Sprintf("%d,title:(.*)%s(.*)", workspace, titleMatch)
	if out, err := exec.CommandContext(ctx, "hyprctl", "dispatch", "movetoworkspacesilent", arg).CombinedOutput(); err != nil {
		return fmt.Errorf("could not move the window: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ChromePage adapts a chromedp context to Page.
type ChromePage struct{ Ctx context.Context }

// Eval implements Page.
func (c ChromePage) Eval(ctx context.Context, script string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := chromedp.Run(c.Ctx, chromedp.Evaluate(script, &raw, func(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) }))
	return raw, err
}

// Navigate implements Navigator.
func (c ChromePage) Navigate(_ context.Context, address string) error {
	return chromedp.Run(c.Ctx, chromedp.Navigate(address))
}
