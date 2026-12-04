package main

import (
	"bytes"
	"context"
	"fmt"
	"golang.org/x/net/html"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

// notifServer serves the three notification endpoints; status maps path to HTTP status (default 200).
func notifServer(t *testing.T, status map[string]int, bodies map[string]string) *MykidServer {
	mux := http.NewServeMux()
	mux.HandleFunc("/foreldre", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<meta name="_csrf_token" content="app">`))
	})
	for _, src := range notificationSources {
		path := src.path
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if code := status[path]; code != 0 {
				w.WriteHeader(code)
				return
			}
			w.Write([]byte(bodies[path]))
		})
	}
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return newTestServer(t, ts.URL, "good")
}

var zeroBodies = map[string]string{
	"/_ajax/wall/get_unseen_count":          "0",
	"/_ajax/nyhetsbrev/get_unseen_news":     `{"local":"0"}`,
	"/_ajax/kalender/get_today_note_parent": "0",
}

func resultText(t *testing.T, r *mcp.CallToolResult) string {
	t.Helper()
	var sb strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func TestNotifications_PartialFailureSurfacesAndIsNotCached(t *testing.T) {
	ms := notifServer(t, map[string]int{"/_ajax/wall/get_unseen_count": 500}, zeroBodies)
	r, _ := ms.handleNotifications(context.Background(), mcp.CallToolRequest{})
	text := resultText(t, r)
	if !strings.Contains(text, "Fikk ikke hentet oppslagstavla") {
		t.Errorf("failed sub-call not named: %q", text)
	}
	if strings.Contains(text, "Oppslagstavla: ingen uleste") {
		t.Errorf("failure reported as zero: %q", text)
	}
	if _, cached := ms.getCachedResponse("notifications"); cached {
		t.Error("result with a failed sub-call was cached")
	}
}

func TestNotifications_AllFailedIsToolError(t *testing.T) {
	ms := notifServer(t, map[string]int{
		"/_ajax/wall/get_unseen_count":          404,
		"/_ajax/nyhetsbrev/get_unseen_news":     500,
		"/_ajax/kalender/get_today_note_parent": 503,
	}, nil)
	r, _ := ms.handleNotifications(context.Background(), mcp.CallToolRequest{})
	if !r.IsError {
		t.Errorf("all sub-calls failed but result is not an error: %q", resultText(t, r))
	}
}

func TestNotifications_SuccessIsCached(t *testing.T) {
	ms := notifServer(t, nil, zeroBodies)
	r, _ := ms.handleNotifications(context.Background(), mcp.CallToolRequest{})
	if r.IsError || !strings.Contains(resultText(t, r), "ingen uleste") {
		t.Fatalf("unexpected: %q", resultText(t, r))
	}
	if _, cached := ms.getCachedResponse("notifications"); !cached {
		t.Error("successful result not cached")
	}
}

func TestFormatNotifications_UnparseableIsNotZero(t *testing.T) {
	for _, raw := range []string{
		`wall:<html>login</html>|news:{"local":"0"}|notes:0`,
		`wall:0|news:not json|notes:0`,
		`wall:0|news:{"local":"x"}|notes:0`,
		`wall:0|news:{"local":"0"}|notes:`,
	} {
		text, ok := formatNotifications(raw)
		if ok {
			t.Errorf("%q: ok=true, want false", raw)
		}
		if !strings.Contains(text, "fikk ikke tolket") {
			t.Errorf("%q: unparseable value not flagged: %q", raw, text)
		}
	}
}

func TestFilterRecentMessages_MonthForms(t *testing.T) {
	now := time.Now().In(oslo)
	year := now.Year()
	recentMonth := now.Month()
	names := map[time.Month][]string{
		time.January: {"jan", "januar", "Jan"}, time.February: {"feb", "februar"},
		time.March: {"mar", "mars"}, time.April: {"apr", "april"}, time.May: {"mai"},
		time.June: {"jun", "juni"}, time.July: {"jul", "juli"}, time.August: {"aug", "august"},
		time.September: {"sep", "sept", "september"}, time.October: {"okt", "oktober"},
		time.November: {"nov", "november"}, time.December: {"des", "desember"},
	}
	for m, forms := range names {
		for _, f := range forms {
			if got, ok := norwegianMonths[strings.ToLower(f)]; !ok || got != m {
				t.Errorf("month %q = %v, %v; want %v", f, got, ok, m)
			}
		}
	}
	for _, form := range names[recentMonth] {
		for _, kind := range []string{"SMS", "Epost"} {
			header := fmt.Sprintf("%s: Tors 1. %s %d, 09:30", kind, form, year)
			text := "Meldinger:\n\n" + header + "\n\nHusk matpakke.\n"
			got := filterRecentMessages(text, 60*24*time.Hour)
			if !strings.Contains(got, "Husk matpakke") {
				t.Errorf("%q: recent message dropped", header)
			}
			if strings.Contains(got, unknownDateMark) {
				t.Errorf("%q: known month marked unknown", header)
			}
		}
	}
}

func TestFilterRecentMessages_UnknownMonthKept(t *testing.T) {
	text := "SMS: Tors 1. foo 2026, 09:30\n\nViktig beskjed.\n\nSMS: Fre 13. nov 2020, 19:58\n\nGammel."
	got := filterRecentMessages(text, 30*24*time.Hour)
	if !strings.Contains(got, "Viktig beskjed") || !strings.Contains(got, unknownDateMark) {
		t.Errorf("undated message not kept and marked: %q", got)
	}
	if strings.Contains(got, "Gammel") {
		t.Errorf("old message kept: %q", got)
	}
}

func TestFilterRecentMessages_FixtureNoUnknownMonths(t *testing.T) {
	data, err := os.ReadFile("testdata/messages.html")
	if err != nil {
		t.Skip("fixture missing (testdata/ is gitignored PII; fetch with mise run test:fetch)")
	}
	doc, _ := html.Parse(bytes.NewReader(data))
	text := extractReadableText(doc)
	if got := filterRecentMessages(text, 100*365*24*time.Hour); strings.Contains(got, unknownDateMark) {
		t.Errorf("fixture has a month the table does not know")
	}
}

func TestFilterRecentMessages_BodyLineIsNotHeader(t *testing.T) {
	now := time.Now().In(oslo)
	short := []string{"jan", "feb", "mars", "apr", "mai", "juni", "juli", "aug", "sept", "okt", "nov", "des"}[now.Month()-1]
	text := fmt.Sprintf("Meldinger:\n\nEpost: Tors 1. %s %d, 09:30\n\nJuleavslutning snart.\nHusk: Fredag 12. desember 2019, 17:00 var forrige gang.\nTa med nisselue.\n", short, now.Year())
	got := filterRecentMessages(text, 60*24*time.Hour)
	if !strings.Contains(got, "Ta med nisselue") || !strings.Contains(got, "Juleavslutning") {
		t.Errorf("body line split the message: %q", got)
	}
}

func TestFilterRecentMessages_UnmatchedTextKept(t *testing.T) {
	got := filterRecentMessages("Melding 3.12: Husk ullklær i morgen.", 30*24*time.Hour)
	if !strings.Contains(got, "Husk ullklær") || !strings.Contains(got, unknownFormatMark) {
		t.Errorf("unparsed text dropped or unmarked: %q", got)
	}
}

func TestFormatNotifications_BadSourceDoesNotTaintGood(t *testing.T) {
	text, _ := formatNotifications(`wall:x|news:{"local":"2"}|notes:1`)
	if !strings.Contains(text, "Nyhetsbrev: 2 uleste") || !strings.Contains(text, "Påminnelser i dag: 1") {
		t.Errorf("good sources lost: %q", text)
	}
}

func TestFormatNotifications_NewsNullOrEmpty(t *testing.T) {
	for _, v := range []string{"null", "", "[]", "nope"} {
		text, ok := formatNotifications("wall:0|news:" + v + "|notes:0")
		if ok || strings.Contains(text, "Nyhetsbrev: ingen") {
			t.Errorf("news:%s reported as none (ok=%v): %q", v, ok, text)
		}
	}
}

// MyKid's live "nothing unread" newsletter value is the empty per-source map.
func TestFormatNotifications_NewsEmptyMapIsZero(t *testing.T) {
	text, ok := formatNotifications(`wall:0|news:{}|notes:0`)
	if !ok || !strings.Contains(text, "Nyhetsbrev: ingen uleste") {
		t.Errorf("news:{} not read as zero (ok=%v): %q", ok, text)
	}
}

// Live MyKid (probed 2026-12-04) sends the per-source counts as JSON numbers, not strings.
func TestFormatNotifications_NewsNumberValues(t *testing.T) {
	text, ok := formatNotifications(`wall:0|news:{"a":1,"bb":0,"ccc":5}|notes:0`)
	if !ok || !strings.Contains(text, "Nyhetsbrev: 6 uleste") {
		t.Errorf("numeric news counts not read (ok=%v): %q", ok, text)
	}
	text, ok = formatNotifications(`wall:0|news:{"a":0,"bb":0}|notes:0`)
	if !ok || !strings.Contains(text, "Nyhetsbrev: ingen uleste") {
		t.Errorf("numeric zero news counts not read as zero (ok=%v): %q", ok, text)
	}
	if _, ok := formatNotifications(`wall:0|news:{"a":1.5}|notes:0`); ok {
		t.Error("fractional news count accepted")
	}
}
