package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

func TestParseCalendarHTML(t *testing.T) {
	data, err := os.ReadFile("testdata/calendar_week.html")
	if err != nil {
		t.Skipf("fixture missing (testdata/ is gitignored PII; fetch with mise run test:fetch): %v", err)
	}

	days, err := parseCalendarHTML(data)
	if err != nil {
		t.Fatalf("parseCalendarHTML: %v", err)
	}

	if len(days) != 5 {
		t.Fatalf("expected 5 days, got %d", len(days))
	}

	// Monday - present, no attendance
	mon := days[0]
	if !strings.HasPrefix(mon.Name, "Man") {
		t.Errorf("day 0 name: got %q, want prefix 'Man'", mon.Name)
	}
	if mon.Absent {
		t.Error("Monday should not be marked absent")
	}
	if len(mon.Events) == 0 {
		t.Error("Monday should have events")
	}

	// Tuesday - present, no attendance
	tue := days[1]
	if !strings.HasPrefix(tue.Name, "Tirs") {
		t.Errorf("day 1 name: got %q, want prefix 'Tirs'", tue.Name)
	}

	// Thursday and Friday should be marked absent
	thu := days[3]
	if !strings.HasPrefix(thu.Name, "Tors") {
		t.Errorf("day 3 name: got %q, want prefix 'Tors'", thu.Name)
	}
	if !thu.Absent {
		t.Error("Thursday should be marked absent")
	}
	fri := days[4]
	if !strings.HasPrefix(fri.Name, "Fre") {
		t.Errorf("day 4 name: got %q, want prefix 'Fre'", fri.Name)
	}
	if !fri.Absent {
		t.Error("Friday should be marked absent")
	}

	// Check that events have time and title parsed
	found := false
	for _, day := range days {
		for _, e := range day.Events {
			if strings.Contains(e.Title, "FROKOST") {
				found = true
				if e.Time == "" {
					t.Error("FROKOST event should have a time")
				}
			}
		}
	}
	if !found {
		t.Error("expected to find a FROKOST event")
	}
}

func TestParseCalendarHTML_Format(t *testing.T) {
	data, err := os.ReadFile("testdata/calendar_week.html")
	if err != nil {
		t.Skipf("fixture missing (testdata/ is gitignored PII; fetch with mise run test:fetch): %v", err)
	}

	days, err := parseCalendarHTML(data)
	if err != nil {
		t.Fatalf("parseCalendarHTML: %v", err)
	}

	output := formatCalendar(days)
	if output == "" {
		t.Fatal("formatCalendar returned empty string")
	}

	// Should contain day names
	for _, day := range []string{"Man", "Tirs", "Ons", "Tors", "Fre"} {
		if !strings.Contains(output, day) {
			t.Errorf("output missing day: %s", day)
		}
	}

	// Should contain some known activities
	if !strings.Contains(output, "FROKOST") {
		t.Error("output missing FROKOST")
	}
	if !strings.Contains(output, "LUNSJ") {
		t.Error("output missing LUNSJ")
	}
}

func TestParseNewsletterListHTML(t *testing.T) {
	data, err := os.ReadFile("testdata/newsletter_list.html")
	if err != nil {
		t.Skipf("fixture missing (testdata/ is gitignored PII; fetch with mise run test:fetch): %v", err)
	}

	newsletters, err := parseNewsletterListHTML(data)
	if err != nil {
		t.Fatalf("parseNewsletterListHTML: %v", err)
	}

	if len(newsletters) == 0 {
		t.Fatal("expected newsletters, got 0")
	}

	// Check first newsletter
	first := newsletters[0]
	if first.ID != "2004403" {
		t.Errorf("first newsletter ID: got %q, want '2004403'", first.ID)
	}
	if !strings.Contains(first.Title, "Informasjon pass og stell") {
		t.Errorf("first newsletter title: got %q", first.Title)
	}
	if !strings.Contains(first.Date, "19.02.2026") {
		t.Errorf("first newsletter date: got %q", first.Date)
	}

	// Should have multiple newsletters
	if len(newsletters) < 5 {
		t.Errorf("expected at least 5 newsletters, got %d", len(newsletters))
	}

	// Check that unread titles are parsed correctly
	found := false
	for _, nl := range newsletters {
		if strings.Contains(nl.Title, "Vinter-og vårnytt") {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected to find 'Vinter-og vårnytt' newsletter")
	}
}

func TestParseKindergartenHTML(t *testing.T) {
	data, err := os.ReadFile("testdata/kindergarten.html")
	if err != nil {
		t.Skipf("fixture missing (testdata/ is gitignored PII; fetch with mise run test:fetch): %v", err)
	}

	info, err := parseKindergartenHTML(data)
	if err != nil {
		t.Fatalf("parseKindergartenHTML: %v", err)
	}

	if info.Name == "" {
		t.Error("name should not be empty")
	}
	if info.Department == "" {
		t.Error("department should not be empty")
	}
	if len(info.Contacts) == 0 {
		t.Fatal("expected contacts, got 0")
	}

	// Check that contacts have expected structure
	foundStyrer := false
	for _, c := range info.Contacts {
		if c.Role == "Styrer" {
			foundStyrer = true
			if c.Name == "" {
				t.Error("styrer should have a name")
			}
			if c.Phone == "" {
				t.Error("styrer should have phone")
			}
			if c.Email == "" {
				t.Error("styrer should have email")
			}
		}
	}
	if !foundStyrer {
		t.Error("expected to find Styrer contact")
	}

	foundPed := false
	for _, c := range info.Contacts {
		if c.Role == "Ped.leder" {
			foundPed = true
			if c.Name == "" {
				t.Error("ped.leder should have a name")
			}
		}
	}
	if !foundPed {
		t.Error("expected to find Ped.leder contact")
	}
}

func TestParseKindergartenHTML_Format(t *testing.T) {
	data, err := os.ReadFile("testdata/kindergarten.html")
	if err != nil {
		t.Skipf("fixture missing (testdata/ is gitignored PII; fetch with mise run test:fetch): %v", err)
	}

	info, err := parseKindergartenHTML(data)
	if err != nil {
		t.Fatalf("parseKindergartenHTML: %v", err)
	}

	output := formatKindergarten(info)
	if output == "" {
		t.Fatal("formatKindergarten returned empty string")
	}

	if !strings.Contains(output, info.Name) {
		t.Error("output missing kindergarten name")
	}
	if !strings.Contains(output, info.Department) {
		t.Error("output missing department")
	}
}

// --- Edge case tests: empty/malformed HTML ---

func TestParseCalendarHTML_Empty(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{"empty", "", true},
		{"no weekplan div", "<div>hello</div>", true},
		{"wrong class", `<div class="weekplan_other"></div>`, true},
		{"weekplan but no days", `<div class="weekplan_parents"></div>`, false},
		{"bare text", "just some text", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			days, err := parseCalendarHTML([]byte(tt.input))
			if tt.wantErr {
				if err == nil {
					t.Error("expected error")
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if len(days) != 0 {
				t.Errorf("expected 0 days, got %d", len(days))
			}
		})
	}
}

func TestParseCalendarHTML_FormatEmpty(t *testing.T) {
	output := formatCalendar(nil)
	if output != "" {
		t.Errorf("formatCalendar(nil) = %q, want empty", output)
	}
}

func TestParseNewsletterListHTML_Empty(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"empty", ""},
		{"no list items", "<div>hello</div>"},
		{"wrong class", `<li class="other"><div class="title">T</div></li>`},
		{"missing ID", `<li class="newslist"><div class="title">T</div><p class="date">D</p></li>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newsletters, err := parseNewsletterListHTML([]byte(tt.input))
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if len(newsletters) != 0 {
				t.Errorf("expected 0 newsletters, got %d", len(newsletters))
			}
		})
	}
}

func TestParseKindergartenHTML_Empty(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"empty", ""},
		{"no structure", "<div>hello</div>"},
		{"missing contacts", `<span class="kid_name">Test</span><div class="memberof">Dep</div>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := parseKindergartenHTML([]byte(tt.input))
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if tt.name == "missing contacts" {
				if info.Name != "Test" {
					t.Errorf("name: got %q, want 'Test'", info.Name)
				}
				if info.Department != "Dep" {
					t.Errorf("department: got %q, want 'Dep'", info.Department)
				}
			}
			if len(info.Contacts) != 0 {
				t.Errorf("expected 0 contacts, got %d", len(info.Contacts))
			}
		})
	}
}

// --- extractReadableText tests ---

func TestExtractReadableText(t *testing.T) {
	tests := []struct {
		name string
		html string
		want []string // all must be present in output
		deny []string // none should be present
	}{
		{
			name: "plain text",
			html: "<p>Hello world</p>",
			want: []string{"Hello world"},
		},
		{
			name: "nested divs",
			html: "<div><div>First</div><div>Second</div></div>",
			want: []string{"First", "Second"},
		},
		{
			name: "strips scripts",
			html: "<div><p>Visible</p><script>alert('xss')</script></div>",
			want: []string{"Visible"},
			deny: []string{"alert", "xss", "script"},
		},
		{
			name: "strips styles",
			html: "<div><p>Visible</p><style>.foo{color:red}</style></div>",
			want: []string{"Visible"},
			deny: []string{"color", "red", "style"},
		},
		{
			name: "br becomes newline",
			html: "<p>Line1<br>Line2</p>",
			want: []string{"Line1", "Line2"},
		},
		{
			name: "headings",
			html: "<h1>Title</h1><p>Body</p>",
			want: []string{"Title", "Body"},
		},
		{
			name: "empty input",
			html: "",
			want: []string{},
		},
		{
			name: "whitespace only",
			html: "<div>   \n\t  </div>",
			want: []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(tt.html))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			got := strings.TrimSpace(extractReadableText(doc))
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("output %q missing expected %q", got, w)
				}
			}
			for _, d := range tt.deny {
				if strings.Contains(got, d) {
					t.Errorf("output %q should not contain %q", got, d)
				}
			}
		})
	}
}

func TestExtractText(t *testing.T) {
	doc, err := html.Parse(strings.NewReader("<div>Hello <b>bold</b> world</div>"))
	if err != nil {
		t.Fatal(err)
	}
	got := normalizeWhitespace(extractText(doc))
	if !strings.Contains(got, "Hello") || !strings.Contains(got, "bold") || !strings.Contains(got, "world") {
		t.Errorf("extractText = %q, expected Hello bold world", got)
	}
}

func TestFormatNewsletterList(t *testing.T) {
	newsletters := []Newsletter{
		{ID: "1", Title: "First", Date: "01.01.2026"},
		{ID: "2", Title: "Semesterplan vår", Date: ""},
		{ID: "3", Title: "Third", Date: "03.01.2026"},
	}
	out := formatNewsletterList(newsletters, "", 20)
	for _, want := range []string{"3 av 3", "1 | 01.01.2026 | First", "2 |  | Semesterplan vår"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q: %q", want, out)
		}
	}

	out = formatNewsletterList(newsletters, "", 2)
	if !strings.Contains(out, "2 av 3") || !strings.Contains(out, "1 flere") || strings.Contains(out, "Third") {
		t.Errorf("limit not applied: %q", out)
	}

	out = formatNewsletterList(newsletters, "SEMESTER", 1)
	if !strings.Contains(out, "Semesterplan") || strings.Contains(out, "First") || strings.Contains(out, "flere") {
		t.Errorf("query not applied before limit: %q", out)
	}
}

func TestFormatNewsletterList_Empty(t *testing.T) {
	out := formatNewsletterList(nil, "", 20)
	if !strings.Contains(out, "0 av 0") {
		t.Errorf("expected '0 av 0' for empty list: %q", out)
	}
}

func TestNewsletterListSizeFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/newsletter_list.html")
	if err != nil {
		t.Skip("fixture missing")
	}
	nls, _ := parseNewsletterListHTML(data)
	t.Logf("all=%d default20=%d", len(formatNewsletterList(nls, "", 0)), len(formatNewsletterList(nls, "", 20)))
}

func TestNormalizeWhitespace(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"  hello   world  ", "hello world"},
		{"\n\t  foo  \n  bar  \t", "foo bar"},
		{"single", "single"},
		{"", ""},
	}
	for _, tt := range tests {
		got := normalizeWhitespace(tt.in)
		if got != tt.want {
			t.Errorf("normalizeWhitespace(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestHasClass(t *testing.T) {
	// Simulate a node with class "weekday weekday_second"
	// We can't easily create html.Node directly, so test via parsing
	data := []byte(`<div class="weekday weekday_second"></div>`)
	doc, err := html.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal("failed to parse fragment")
	}

	var div *html.Node
	findDiv(doc, &div)
	if div == nil {
		t.Fatal("div not found")
	}

	if !hasClass(div, "weekday") {
		t.Error("should have class 'weekday'")
	}
	if !hasClass(div, "weekday_second") {
		t.Error("should have class 'weekday_second'")
	}
	if hasClass(div, "other") {
		t.Error("should not have class 'other'")
	}
}

func TestFilterByGroup(t *testing.T) {
	days := []CalendarDay{
		{
			Name: "Man", Date: "Man 24. feb",
			Events: []CalendarEvent{
				{Time: "07:30 - 08:30", Title: "FROKOST"},
				{Time: "08:30 - 12:30", Title: "GUL HAR FØRSKOLEPROGRAM gjennom lekegrupper"},
				{Time: "08:30 - 12:30", Title: "BLÅ HAR TUR SAMMEN MED GRØNN-BLÅ"},
				{Time: "11:15 - 12:30", Title: "LUNSJ"},
			},
		},
		{
			Name: "Tirs", Date: "Tirs 25. feb",
			Events: []CalendarEvent{
				{Time: "07:30 - 08:30", Title: "FROKOST"},
				{Time: "08:30 - 12:30", Title: "LEK PÅ TVERS AV AVDELINGER"},
			},
		},
	}

	groups := splitGroups(" Blå, Gul ,")

	// Filter for Blå: should remove GUL event, keep Blå + shared
	blå := filterByGroup(days, "Blå", groups)
	if len(blå[0].Events) != 3 {
		t.Errorf("Blå filter day 0: got %d events, want 3", len(blå[0].Events))
		for _, e := range blå[0].Events {
			t.Logf("  %s", e.Title)
		}
	}
	for _, e := range blå[0].Events {
		if strings.Contains(strings.ToUpper(e.Title), "GUL") && !strings.Contains(strings.ToUpper(e.Title), "BLÅ") {
			t.Errorf("Blå filter should exclude GUL-only event: %s", e.Title)
		}
	}

	// Filter for Gul: should remove BLÅ event, keep Gul + shared
	hip := filterByGroup(days, "Gul", groups)
	if len(hip[0].Events) != 3 {
		t.Errorf("Gul filter day 0: got %d events, want 3", len(hip[0].Events))
		for _, e := range hip[0].Events {
			t.Logf("  %s", e.Title)
		}
	}
	for _, e := range hip[0].Events {
		if strings.Contains(strings.ToUpper(e.Title), "BLÅ") && !strings.Contains(strings.ToUpper(e.Title), "GUL") {
			t.Errorf("Gul filter should exclude BLÅ-only event: %s", e.Title)
		}
	}

	// No filter: all events kept
	noFilter := filterByGroup(days, "", groups)
	if len(noFilter[0].Events) != 4 {
		t.Errorf("no filter day 0: got %d events, want 4", len(noFilter[0].Events))
	}

	// Day 1 has no group-specific events: should be unchanged for all filters
	if len(blå[1].Events) != 2 {
		t.Errorf("Blå filter day 1: got %d events, want 2", len(blå[1].Events))
	}

	// No MYKID_GROUPS: nothing to exclude
	if got := filterByGroup(days, "Blå", nil); len(got[0].Events) != 4 {
		t.Errorf("no groups day 0: got %d events, want 4", len(got[0].Events))
	}
}

func TestParseNewsletterAttachments(t *testing.T) {
	data, err := os.ReadFile("testdata/newsletter_2004403.html")
	if err != nil {
		t.Skipf("fixture missing (testdata/ is gitignored PII; fetch with mise run test:fetch): %v", err)
	}

	attachments := parseNewsletterAttachments(data)
	if len(attachments) != 1 {
		t.Fatalf("expected 1 attachment, got %d", len(attachments))
	}

	att := attachments[0]
	if att.URL != "/_ajax/image/fetchimage/news_att/1223620/orig" {
		t.Errorf("unexpected URL: %q", att.URL)
	}
	if !strings.Contains(att.Name, "pass- og stell oppgaver 2025.pdf") {
		t.Errorf("unexpected name: %q", att.Name)
	}
}

func TestParseNewsletterAttachments_NoAttachments(t *testing.T) {
	data := []byte(`<div class="cke_editable"><p>Hello world</p></div>`)
	attachments := parseNewsletterAttachments(data)
	if len(attachments) != 0 {
		t.Errorf("expected 0 attachments, got %d", len(attachments))
	}
}

func TestExtractPDFText(t *testing.T) {
	// Test that convertPDFToText requires DOCLING_URL
	s := &MykidServer{}
	_, err := s.convertPDFToText(context.Background(), []byte("not a pdf"), "test.pdf")
	if err == nil {
		t.Error("expected error when DOCLING_URL not configured")
	}
}

// Test helpers

func findDiv(n *html.Node, result **html.Node) {
	if *result != nil {
		return
	}
	if n.Type == html.ElementNode && n.Data == "div" {
		*result = n
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		findDiv(c, result)
	}
}

func TestParsePostIts(t *testing.T) {
	data, err := os.ReadFile("testdata/posts.html")
	if err != nil {
		t.Skipf("fixture missing (testdata/ is gitignored PII; fetch with mise run test:fetch): %v", err)
	}

	posts := parsePostIts(data)
	if len(posts) != 2 {
		t.Fatalf("expected 2 posts, got %d", len(posts))
	}

	p0 := posts[0]
	if p0.ID != "18053" {
		t.Errorf("post 0 ID: got %q, want 18053", p0.ID)
	}
	if p0.Date != "19.02.2026" {
		t.Errorf("post 0 date: got %q, want 19.02.2026", p0.Date)
	}
	if p0.Author != "Barnehagen" {
		t.Errorf("post 0 author: got %q, want Barnehagen", p0.Author)
	}
	if !strings.Contains(p0.Content, "pass og stell") {
		t.Errorf("post 0 content missing 'pass og stell': %q", p0.Content)
	}

	p1 := posts[1]
	if p1.ID != "19001" {
		t.Errorf("post 1 ID: got %q, want 19001", p1.ID)
	}
	if p1.Author != "Lerkene" {
		t.Errorf("post 1 author: got %q, want Lerkene", p1.Author)
	}
	if !strings.Contains(p1.Content, "regntøy") {
		t.Errorf("post 1 content missing 'regntøy': %q", p1.Content)
	}
}

func TestParsePostIts_Empty(t *testing.T) {
	posts := parsePostIts([]byte("<html><body></body></html>"))
	if len(posts) != 0 {
		t.Errorf("expected 0 posts, got %d", len(posts))
	}
}

func TestFormatPostIts(t *testing.T) {
	posts := []PostIt{
		{Date: "19.02.2026", Author: "Barnehagen", Content: "Husk ekstra klær."},
		{Date: "20.02.2026", Author: "Lerkene", Content: "Tur i morgen!"},
	}
	result := formatPostIts(posts)
	if !strings.Contains(result, "Dato: 19.02.2026") {
		t.Errorf("missing date in formatted output: %q", result)
	}
	if !strings.Contains(result, "Fra: Barnehagen") {
		t.Errorf("missing author in formatted output: %q", result)
	}
	if !strings.Contains(result, "---") {
		t.Errorf("missing separator between posts: %q", result)
	}
}

func TestFormatNotifications(t *testing.T) {
	raw := `wall:3|news:{"local":"5","su":"2"}|notes:1`
	result, _ := formatNotifications(raw)
	if !strings.Contains(result, "3 uleste innlegg") {
		t.Errorf("missing wall count: %q", result)
	}
	if !strings.Contains(result, "7 uleste") {
		t.Errorf("missing newsletter total (5+2=7): %q", result)
	}
	if !strings.Contains(result, "1") && !strings.Contains(result, "Påminnelser") {
		t.Errorf("missing today notes: %q", result)
	}
}

func TestFormatNotifications_AllZero(t *testing.T) {
	raw := `wall:0|news:{"local":"0","su":"0"}|notes:0`
	result, _ := formatNotifications(raw)
	if !strings.Contains(result, "ingen uleste") {
		t.Errorf("expected 'ingen uleste' for zero wall: %q", result)
	}
	if strings.Contains(result, "uleste innlegg") {
		t.Errorf("should not say 'uleste innlegg' for zero: %q", result)
	}
}

func TestFilterRecentMessages(t *testing.T) {
	text := `Meldinger:

SMS: Fre 13. nov 2020, 19:58

Hei, viktig informasjon sendt på e-post.

SMS: Tirs 24. nov 2020, 18:02

Hei alle, imorgon onsdag 25.11.

Epost: Ons 6. mars 2024, 21:25

foreldresamtaler mars 2024

SMS: Fre 14. feb 2026, 10:00

Ny beskjed fra barnehagen i 2026.

Epost: Tors 20. feb 2026, 09:30

Viktig info februar 2026.`

	// Filter to last 12 months from a point where 2026 messages are recent
	filtered := filterRecentMessages(text, 365*24*time.Hour)

	if strings.Contains(filtered, "2020") {
		t.Errorf("should not contain 2020 messages: %s", filtered)
	}
	if strings.Contains(filtered, "mars 2024") {
		t.Errorf("should not contain 2024 messages: %s", filtered)
	}
	if !strings.Contains(filtered, "2026") {
		t.Errorf("should contain 2026 messages: %s", filtered)
	}
	if !strings.Contains(filtered, "Ny beskjed fra barnehagen") {
		t.Errorf("should contain Feb 2026 SMS: %s", filtered)
	}
	if !strings.Contains(filtered, "Viktig info februar") {
		t.Errorf("should contain Feb 2026 email: %s", filtered)
	}
}

func TestFilterRecentMessages_Empty(t *testing.T) {
	result := filterRecentMessages("No messages here", 365*24*time.Hour)
	if result != unknownFormatMark+"No messages here" {
		t.Errorf("expected unparsed text kept and marked, got: %q", result)
	}
}

func TestFilterRecentMessages_Fixture(t *testing.T) {
	data, err := os.ReadFile("testdata/messages.html")
	if err != nil {
		t.Skipf("fixture missing (testdata/ is gitignored PII; fetch with mise run test:fetch): %v", err)
	}

	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("parsing HTML: %v", err)
	}

	text := extractReadableText(doc)
	if text == "" {
		t.Fatal("extractReadableText returned empty")
	}

	// Verify unfiltered text contains old messages (the hallucination source)
	if !strings.Contains(text, "2020") {
		t.Error("fixture should contain 2020 messages")
	}
	if !strings.Contains(text, "2021") {
		t.Error("fixture should contain 2021 messages")
	}

	// Filter to last 6 months (matches default in handleMessages)
	filtered := filterRecentMessages(text, 24*30*24*time.Hour)

	// Old message date headers must be gone
	if strings.Contains(filtered, "nov 2020") {
		t.Error("filtered output should not contain 2020 date headers")
	}
	if strings.Contains(filtered, "feb 2021") {
		t.Error("filtered output should not contain 2021 date headers")
	}
	if strings.Contains(filtered, "juni 2022") {
		t.Error("filtered output should not contain 2022 date headers")
	}
	if strings.Contains(filtered, "okt 2023") {
		t.Error("filtered output should not contain 2023 date headers")
	}

	// Recent messages should remain
	if !strings.Contains(filtered, "2026") {
		t.Error("filtered output should contain 2026 messages")
	}

	// Filtered output should be dramatically smaller than unfiltered
	ratio := float64(len(filtered)) / float64(len(text))
	if ratio > 0.5 {
		t.Errorf("filter didn't reduce size enough: %d -> %d (%.0f%%)", len(text), len(filtered), ratio*100)
	}
	t.Logf("unfiltered: %d chars, filtered: %d chars (%.0f%% reduction)", len(text), len(filtered), (1-ratio)*100)
}

func TestFilterRecentMessages_AllMonths(t *testing.T) {
	for _, name := range []string{"jan", "feb", "mars", "apr", "mai", "jun", "jul", "aug", "sep", "okt", "nov", "des"} {
		if _, ok := norwegianMonths[name]; !ok {
			t.Errorf("missing Norwegian month mapping: %q", name)
		}
	}
}
