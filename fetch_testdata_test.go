package main

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestFetchTestdata authenticates with mykid.no and fetches all AJAX
// endpoints, saving the HTML responses to testdata/ for use in unit tests.
//
// This test is skipped unless MYKID_PHONE and MYKID_PASSWORD are set.
//
// Usage:
//   MYKID_PHONE=... MYKID_PASSWORD=... go test -run TestFetchTestdata -v
//   mise run test:fetch    # (with env vars set)
func TestFetchTestdata(t *testing.T) {
	if os.Getenv("MYKID_PHONE") == "" || os.Getenv("MYKID_PASSWORD") == "" {
		t.Skip("MYKID_PHONE/MYKID_PASSWORD not set, skipping live fetch")
	}

	ms, err := NewMykidServer()
	if err != nil {
		t.Fatalf("Configuration error: %v", err)
	}

	if err := ms.ensureSession(); err != nil {
		t.Fatalf("Authentication failed: %v", err)
	}
	log.Printf("Authenticated successfully")

	dir := "testdata"
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("Creating testdata dir: %v", err)
	}

	today := time.Now().In(oslo).Format("2006-01-02")

	type endpoint struct {
		name string
		path string
		form url.Values
	}

	endpoints := []endpoint{
		{
			name: "calendar_week",
			path: "/_ajax/calendar/fetch_calendar_week",
		},
		{
			name: "calendar_next_week",
			path: "/_ajax/calendar/fetch_calendar_next_week",
		},
		{
			name: "daily_summary",
			path: "/_ajax/dagenmin/show_myday",
			form: url.Values{"date": {today + " 00:00:00"}},
		},
		{
			name: "daily_photos",
			path: "/_ajax/dagenmin/show_myday_photos",
			form: url.Values{"date": {today + " 00:00:00"}},
		},
		{
			name: "newsletter_list",
			path: "/_ajax/nyhetsbrev/list_news_letters",
			form: url.Values{
				"filter[page]":            {"alle"},
				"newsid":                  {""},
				"news_type":               {""},
				"editmode":                {"0"},
				"filter[is_hms]":          {"0"},
				"location":                {"0"},
				"filter[filter_fritekst]": {""},
			},
		},
		{
			name: "unseen_news",
			path: "/_ajax/nyhetsbrev/get_unseen_news",
		},
		{
			name: "messages",
			path: "/_ajax/kommunikasjon/get_sms_conversation",
		},
		{
			name: "kindergarten",
			path: "/_ajax/kindergarten/barnehage_show",
		},
		{
			name: "topics",
			path: "/_ajax/infobus/get_topics",
		},
	}

	fetched := 0
	for _, ep := range endpoints {
		t.Logf("Fetching %s (POST %s)...", ep.name, ep.path)

		data, err := ms.doPost(ep.path, ep.form)
		if err != nil {
			t.Logf("  ERROR: %v", err)
			continue
		}

		outFile := filepath.Join(dir, ep.name+".html")
		if err := os.WriteFile(outFile, data, 0644); err != nil {
			t.Fatalf("Writing %s: %v", outFile, err)
		}
		t.Logf("  Saved %s (%d bytes)", outFile, len(data))
		fetched++
	}

	// Fetch the first newsletter from the list
	nlData, err := os.ReadFile(filepath.Join(dir, "newsletter_list.html"))
	if err == nil {
		newsletters, parseErr := parseNewsletterListHTML(nlData)
		if parseErr == nil && len(newsletters) > 0 {
			first := newsletters[0]
			t.Logf("Fetching newsletter %s (%s)...", first.ID, first.Title)

			form := url.Values{
				"filter[page]":            {"alle"},
				"newsid":                  {first.ID},
				"news_type":               {""},
				"editmode":                {"0"},
				"filter[is_hms]":          {"0"},
				"location":                {"0"},
				"filter[filter_fritekst]": {""},
			}

			data, fetchErr := ms.doPost("/_ajax/nyhetsbrev/hent_news_letter_local", form)
			if fetchErr != nil {
				t.Logf("  ERROR: %v", fetchErr)
			} else {
				outFile := filepath.Join(dir, fmt.Sprintf("newsletter_%s.html", first.ID))
				if err := os.WriteFile(outFile, data, 0644); err != nil {
					t.Fatalf("Writing %s: %v", outFile, err)
				}
				t.Logf("  Saved %s (%d bytes)", outFile, len(data))
				fetched++
			}
		}
	}

	t.Logf("Done. Fetched %d endpoints to %s/", fetched, dir)

	// Smoke validation: verify fetched data actually parses
	t.Run("validate_calendar", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join(dir, "calendar_week.html"))
		if err != nil {
			t.Skip("calendar_week.html not fetched")
		}
		days, err := parseCalendarHTML(data)
		if err != nil {
			t.Errorf("calendar parse failed (site structure changed?): %v", err)
		}
		if len(days) == 0 {
			t.Error("calendar returned 0 days — CSS classes may have changed")
		}
		for _, day := range days {
			if day.Name == "" {
				t.Error("calendar day has empty name")
			}
		}
	})

	t.Run("validate_newsletter_list", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join(dir, "newsletter_list.html"))
		if err != nil {
			t.Skip("newsletter_list.html not fetched")
		}
		newsletters, err := parseNewsletterListHTML(data)
		if err != nil {
			t.Errorf("newsletter list parse failed: %v", err)
		}
		if len(newsletters) == 0 {
			t.Error("newsletter list returned 0 items — CSS classes may have changed")
		}
		for _, nl := range newsletters {
			if nl.ID == "" || nl.Title == "" {
				t.Errorf("newsletter has empty ID or title: %+v", nl)
			}
		}
	})

	t.Run("validate_kindergarten", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join(dir, "kindergarten.html"))
		if err != nil {
			t.Skip("kindergarten.html not fetched")
		}
		info, err := parseKindergartenHTML(data)
		if err != nil {
			t.Errorf("kindergarten parse failed: %v", err)
		}
		if info.Name == "" {
			t.Error("kindergarten name empty — kid_name class may have changed")
		}
		if len(info.Contacts) == 0 {
			t.Error("kindergarten returned 0 contacts — card_table structure may have changed")
		}
	})

	t.Run("validate_daily_summary", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join(dir, "daily_summary.html"))
		if err != nil {
			t.Skip("daily_summary.html not fetched")
		}
		if len(data) == 0 {
			t.Error("daily_summary.html is empty")
		}
	})
}
