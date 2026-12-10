package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/griffin/core/internal/hands"
	"github.com/griffin/core/internal/hands/linkedin"
	"github.com/griffin/core/internal/hands/whatsapp"
	"github.com/griffin/core/internal/provider/gemini"
)

// newLinkedInService returns the LinkedIn hand. Feed scrolling needs only a signed-in browser or connected phone;
// model-backed classification and extraction are optional and explicitly reported as unavailable without a key.
//
//	LINKEDIN_FROM_CHROME  the owner's Chrome profile whose LinkedIn login Griffin's browser borrows (default "Default";
//	                      "off" uses only the login in Griffin's own browser profile)
//	LINKEDIN_VISIBLE      "on" shows the browser window; the default is headless, nothing on screen
func newLinkedInService(logger *slog.Logger) *hands.LinkedInService {
	from := envOr("LINKEDIN_FROM_CHROME", "Default")
	if from == "off" {
		from = ""
	}
	cfg := linkedin.LaptopConfig{BrowserPath: os.Getenv("WHATSAPP_BROWSER"), ProfileDir: browserProfileDir(), FromChrome: from, Visible: os.Getenv("LINKEDIN_VISIBLE") == "on"}
	laptop := func(ctx context.Context, workspace int) (linkedin.Page, func(), error) {
		return linkedin.OpenLaptop(ctx, cfg, workspace)
	}
	svc := &hands.LinkedInService{People: linkedin.PeopleSearch{Open: laptop}}
	key := os.Getenv("GEMINI_API_KEY")
	svc.Scan = linkedin.Scan{
		Laptop: laptop,
		Phone:  whatsapp.ExecADB{Serial: os.Getenv("ANDROID_SERIAL")},
	}
	if key == "" {
		logger.Warn("LinkedIn feed scrolling is available; post classification and internship extraction are unavailable without GEMINI_API_KEY")
		return svc
	}
	svc.Scan.Classifier = linkedin.Gemini{Client: &gemini.Client{APIKey: key, MaxOutputTokens: 10}}
	svc.Scan.Extractor = linkedin.GeminiExtractor{Client: &gemini.Client{APIKey: key, MaxOutputTokens: 400}}
	return svc
}
