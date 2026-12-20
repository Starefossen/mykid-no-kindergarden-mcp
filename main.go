package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/starefossen/mcpauth"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"golang.org/x/net/html"

	"github.com/starefossen/mykid-no-kindergarden-mcp/internal/docling" //nolint:misspell // repo name
)

const (
	defaultPort     = "8080"
	defaultMykidURL = "https://mykid.no"
	browserUA       = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/132.0.0.0 Safari/537.36"

	cacheWeekPlan       = 30 * time.Minute
	cacheDailySummary   = 15 * time.Minute
	cacheNewsletterList = 1 * time.Hour
	cacheNewsletter     = 6 * time.Hour
	cacheMessages       = 5 * time.Minute
	cacheKindergarten   = 6 * time.Hour
	cachePosts          = 10 * time.Minute
	cacheNotifications  = 5 * time.Minute
)

var (
	oslo      *time.Location
	timeRe    = regexp.MustCompile(`^(\d{2}:\d{2})\s*-\s*(\d{2}:\d{2})\s+(.+)$`)
	msgDateRe = regexp.MustCompile(`^(SMS|Epost):\s+\pL+\.?\s+(\d{1,2})\.\s+(\pL+)\.?\s+(\d{4}),\s+(\d{2}[:.]\d{2})`)
)

func init() {
	var err error
	oslo, err = time.LoadLocation("Europe/Oslo")
	if err != nil {
		oslo = time.FixedZone("CET", 3600)
	}
}

func newHandler(auth *mcpauth.Auth, sseServer http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.Handle("/", auth.Require("read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Bypass DNS rebinding check in mcp-go v0.56.0.
		r.Host = "localhost"
		sseServer.ServeHTTP(w, r)
	})))
	return mux
}

// --- Types ---

type CalendarDay struct {
	Name       string
	Date       string
	Absent     bool
	Attendance string
	Events     []CalendarEvent
}

type PostIt struct {
	ID      string
	Date    string
	Author  string
	Content string
}

type CalendarEvent struct {
	Time        string
	Title       string
	Description string
}

type Newsletter struct {
	ID    string
	Title string
	Date  string
}

type KindergartenInfo struct {
	Name       string
	Department string
	Address    string
	Contacts   []Contact
}

type Contact struct {
	Section string
	Role    string
	Name    string
	Phone   string
	Email   string
	Web     string
}

type Attachment struct {
	Name string
	URL  string
}

type responseCache struct {
	data      []byte
	expiresAt time.Time
}

// --- Server ---

type uaTransport struct {
	ua string
	rt http.RoundTripper
}

func (t *uaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("User-Agent", t.ua)
	return t.rt.RoundTrip(req)
}

type KidConfig struct {
	Name  string `json:"name"`
	Group string `json:"group"`
}

type MykidServer struct {
	httpClient  *http.Client
	docling     *docling.Client
	mykidURL    string
	phone       string
	password    string
	childGroups map[string]string
	groups      []string

	mu            sync.Mutex
	sessionCookie string
	csrfToken     string
	loginFailedAt time.Time
	ntfyTopic     string
	lastAlert     time.Time

	cacheMu sync.RWMutex
	cache   map[string]*responseCache
}

func NewMykidServer() (*MykidServer, error) {
	phone := os.Getenv("MYKID_PHONE")
	if phone == "" {
		return nil, fmt.Errorf("MYKID_PHONE is required")
	}

	password := os.Getenv("MYKID_PASSWORD")
	if password == "" {
		return nil, fmt.Errorf("MYKID_PASSWORD is required")
	}

	mykidURL := os.Getenv("MYKID_URL")
	if mykidURL == "" {
		mykidURL = defaultMykidURL
	}

	jar, _ := cookiejar.New(nil)
	childGroups := make(map[string]string)
	if kc := os.Getenv("KIDS_CONFIG"); kc != "" {
		var kids []KidConfig
		if err := json.Unmarshal([]byte(kc), &kids); err != nil {
			return nil, fmt.Errorf("invalid KIDS_CONFIG: %v", err)
		}
		for _, k := range kids {
			childGroups[strings.ToLower(k.Name)] = k.Group
		}
	}

	s := &MykidServer{
		httpClient: &http.Client{
			Timeout:   30 * time.Second,
			Jar:       jar,
			Transport: &uaTransport{ua: browserUA, rt: http.DefaultTransport},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		mykidURL:      mykidURL,
		phone:         phone,
		password:      password,
		childGroups:   childGroups,
		groups:        splitGroups(os.Getenv("MYKID_GROUPS")),
		sessionCookie: os.Getenv("MYKID_SESSION_COOKIE"),
		ntfyTopic:     strings.TrimSpace(os.Getenv("NTFY_TOPIC")),
		cache:         make(map[string]*responseCache),
	}

	if doclingURL := os.Getenv("DOCLING_URL"); doclingURL != "" {
		s.docling = docling.New(doclingURL)
	}

	if s.sessionCookie != "" {
		u, _ := url.Parse(s.mykidURL)
		jar.SetCookies(u, []*http.Cookie{{Name: "MYKIDUID", Value: s.sessionCookie, Path: "/"}})
	}

	return s, nil
}

// --- Session Management ---

func (s *MykidServer) login() error {
	loginCSRF, err := s.fetchLoginCSRF()
	if err != nil {
		return fmt.Errorf("fetching login CSRF: %w", err)
	}

	form := url.Values{
		"_csrf_token": {loginCSRF},
		"pp":          {"47"},
		"m":           {s.phone},
		"p":           {s.password},
	}

	req, err := http.NewRequestWithContext(context.Background(), "POST", s.mykidURL+"/forside/forside/login", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("creating login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("login request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading login response: %w", err)
	}

	var loginResp struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &loginResp); err != nil {
		return fmt.Errorf("parsing login response (status %d): %w", resp.StatusCode, err)
	}
	if loginResp.Status != "ok" {
		return fmt.Errorf("login failed: %s", loginResp.Message)
	}

	for _, cookie := range resp.Cookies() {
		if cookie.Name == "MYKIDUID" {
			s.sessionCookie = cookie.Value
			log.Printf("Login successful, new session obtained")
			break
		}
	}

	if s.sessionCookie == "" {
		return fmt.Errorf("login succeeded but no MYKIDUID cookie received")
	}

	// Ensure MYKIDUID is available for all paths (login POST default path
	// would be /forside/forside/ which won't match /_ajax/* requests)
	u, _ := url.Parse(s.mykidURL)
	s.httpClient.Jar.SetCookies(u, []*http.Cookie{{Name: "MYKIDUID", Value: s.sessionCookie, Path: "/"}})

	return s.fetchCSRF()
}

func (s *MykidServer) fetchLoginCSRF() (string, error) {
	req, err := http.NewRequestWithContext(context.Background(), "GET", s.mykidURL+"/nb/logg_inn", nil)
	if err != nil {
		return "", err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	doc, err := html.Parse(resp.Body)
	if err != nil {
		return "", err
	}

	var csrf string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if csrf != "" {
			return
		}
		if n.Type == html.ElementNode && n.Data == "input" {
			var name, value string
			for _, a := range n.Attr {
				switch a.Key {
				case "name":
					name = a.Val
				case "value":
					value = a.Val
				}
			}
			if name == "_csrf_token" && value != "" {
				csrf = value
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	if csrf == "" {
		return "", fmt.Errorf("CSRF token not found on login page")
	}
	return csrf, nil
}

func (s *MykidServer) fetchCSRF() error {
	req, err := http.NewRequestWithContext(context.Background(), "GET", s.mykidURL+"/foreldre", nil)
	if err != nil {
		return err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	doc, err := html.Parse(resp.Body)
	if err != nil {
		return err
	}

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "meta" {
			var name, content string
			for _, a := range n.Attr {
				switch a.Key {
				case "name":
					name = a.Val
				case "content":
					content = a.Val
				}
			}
			if name == "_csrf_token" && content != "" {
				s.csrfToken = content
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	if s.csrfToken == "" {
		return fmt.Errorf("CSRF token not found on main page")
	}
	return nil
}

const loginBackoff = 15 * time.Minute

type loginError struct{ wait time.Duration }

func (e loginError) Error() string {
	return fmt.Sprintf("Innlogging mot MyKid feilet (prøver igjen om %d min)", int(e.wait.Round(time.Minute)/time.Minute))
}

// ensureSession reuses the seeded or current MYKIDUID cookie and logs in only
// when it is missing or rejected. After a failed login no upstream calls are
// made for loginBackoff, so a wrong password cannot lock the account.
func (s *MykidServer) ensureSession() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.csrfToken != "" {
		return nil
	}
	if wait := loginBackoff - time.Since(s.loginFailedAt); !s.loginFailedAt.IsZero() && wait > 0 {
		return loginError{wait}
	}
	if s.sessionCookie != "" {
		if err := s.fetchCSRF(); err == nil {
			return nil
		}
		log.Printf("Saved session rejected, logging in")
		s.sessionCookie = ""
	}
	if err := s.login(); err != nil {
		log.Printf("MyKid login failed: %v", err)
		s.csrfToken = ""
		s.loginFailedAt = time.Now()
		s.alert("Innlogging mot MyKid feilet. Sjekk passordet i Secret mykid-credentials (se apps/mykid/README.md). Nytt forsøk om 15 min.")
		return loginError{loginBackoff}
	}
	s.loginFailedAt = time.Time{}
	return nil
}

// invalidate drops the session if token is still current, so the next call logs in again.
func (s *MykidServer) invalidate(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.csrfToken == token {
		s.csrfToken = ""
		s.sessionCookie = ""
	}
}

// alert posts to the ntfy drift topic at most once a day. Never include credentials.
func (s *MykidServer) alert(msg string) {
	if s.ntfyTopic == "" || time.Since(s.lastAlert) < 24*time.Hour {
		return
	}
	s.lastAlert = time.Now()
	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://ntfy.sh/"+s.ntfyTopic, strings.NewReader(msg))
		if err != nil {
			return
		}
		req.Header.Set("Title", "MyKid-innlogging")
		req.Header.Set("Tags", "warning")
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			log.Printf("ntfy: %v", err)
			return
		}
		resp.Body.Close()
	}()
}

func (s *MykidServer) getCachedResponse(key string) ([]byte, bool) {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	if entry, ok := s.cache[key]; ok && time.Now().Before(entry.expiresAt) {
		return entry.data, true
	}
	return nil, false
}

func (s *MykidServer) setCacheResponse(key string, data []byte, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.cache[key] = &responseCache{
		data:      data,
		expiresAt: time.Now().Add(ttl),
	}
}

// --- HTTP Helpers ---

func (s *MykidServer) doPost(path string, form url.Values) ([]byte, error) {
	if form == nil {
		form = url.Values{}
	}
	return s.do(context.Background(), "POST", path, form)
}

func (s *MykidServer) doGet(path string) ([]byte, error) {
	return s.do(context.Background(), "GET", path, nil)
}

// do sends one request and, if MyKid answers with a redirect to login or 401,
// logs in once and retries.
func (s *MykidServer) do(ctx context.Context, method, path string, form url.Values) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		if err := s.ensureSession(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		token := s.csrfToken
		s.mu.Unlock()

		var body io.Reader
		if form != nil {
			form.Set("_csrf_token", token)
			body = strings.NewReader(form.Encode())
		}
		target, err := resolveMykidURL(s.mykidURL, path)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, target, body)
		if err != nil {
			return nil, err
		}
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("X-Requested-With", "XMLHttpRequest")
		}

		resp, err := s.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}

		switch {
		case resp.StatusCode == http.StatusOK:
			return data, nil
		case (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusFound) && attempt == 0:
			log.Printf("%s: session expired (%d), re-login", path, resp.StatusCode)
			s.invalidate(token)
		default:
			return nil, fmt.Errorf("MyKid svarte %d på %s", resp.StatusCode, path)
		}
	}
}

// --- HTML Helpers ---

func extractText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var sb strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "br" {
			sb.WriteString("\n")
		} else {
			sb.WriteString(extractText(c))
		}
	}
	return sb.String()
}

func extractReadableText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	if n.Type == html.ElementNode {
		switch n.Data {
		case "script", "style":
			return ""
		}
	}
	var sb strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			switch c.Data {
			case "br":
				sb.WriteString("\n")
				continue
			case "p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "li", "tr":
				text := strings.TrimSpace(extractReadableText(c))
				if text != "" {
					sb.WriteString(text)
					sb.WriteString("\n")
				}
				continue
			case "script", "style":
				continue
			}
		}
		sb.WriteString(extractReadableText(c))
	}
	return sb.String()
}

func normalizeWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func hasClass(n *html.Node, class string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, c := range strings.Fields(a.Val) {
				if c == class {
					return true
				}
			}
		}
	}
	return false
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// --- Message Filtering ---

var norwegianMonths = map[string]time.Month{
	"jan": time.January, "januar": time.January, "january": time.January,
	"feb": time.February, "februar": time.February, "february": time.February,
	"mar": time.March, "mars": time.March, "march": time.March,
	"apr": time.April, "april": time.April,
	"mai": time.May, "may": time.May,
	"jun": time.June, "juni": time.June, "june": time.June,
	"jul": time.July, "juli": time.July, "july": time.July,
	"aug": time.August, "august": time.August,
	"sep": time.September, "sept": time.September, "september": time.September,
	"okt": time.October, "oktober": time.October, "oct": time.October, "october": time.October,
	"nov": time.November, "november": time.November,
	"des": time.December, "desember": time.December, "dec": time.December, "december": time.December,
}

const (
	unknownDateMark   = "[dato ukjent] "
	unknownFormatMark = "[ukjent format] "
)

func filterRecentMessages(text string, maxAge time.Duration) string {
	now := time.Now().In(oslo)
	cutoff := now.Add(-maxAge)

	lines := strings.Split(text, "\n")
	var result []string
	var currentMsg []string
	var currentDate time.Time
	include := false
	matched := false

	flush := func() {
		if include && len(currentMsg) > 0 {
			result = append(result, currentMsg...)
		}
		currentMsg = nil
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if m := msgDateRe.FindStringSubmatch(trimmed); m != nil {
			flush()
			matched = true

			day, _ := strconv.Atoi(m[2])
			month, ok := norwegianMonths[strings.ToLower(m[3])]
			if !ok {
				// Keep what we cannot date: dropping it would hide a message as "too old".
				log.Printf("mykid: unknown month %q in message header, keeping message", m[3])
				include = true
				currentMsg = append(currentMsg, unknownDateMark+line)
				continue
			}
			year, _ := strconv.Atoi(m[4])
			currentDate = time.Date(year, month, day, 0, 0, 0, 0, oslo)
			include = currentDate.After(cutoff)
			currentMsg = append(currentMsg, line)
		} else {
			currentMsg = append(currentMsg, line)
		}
	}
	flush()

	if !matched {
		if t := strings.TrimSpace(text); t != "" {
			// Never answer "no messages" on text we could not parse.
			log.Printf("mykid: no message header matched in %d chars, returning text as is", len(t))
			return unknownFormatMark + t
		}
	}
	if len(result) == 0 {
		return ""
	}
	return strings.TrimSpace(strings.Join(result, "\n"))
}

// --- Post-it / Wall Parsing ---

func parsePostIts(data []byte) []PostIt {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil
	}

	var posts []PostIt
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "newnote") {
			p := PostIt{ID: getAttr(n, "data-id")}

			// Find the innhold wrapper, then extract children from it
			container := n
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && hasClass(c, "innhold") {
					container = c
					break
				}
			}

			for c := container.FirstChild; c != nil; c = c.NextSibling {
				if c.Type != html.ElementNode {
					continue
				}
				if hasClass(c, "dato") {
					p.Date = normalizeWhitespace(extractText(c))
				} else if hasClass(c, "heading") {
					p.Author = normalizeWhitespace(extractText(c))
				} else if hasClass(c, "mrbread") {
					p.Content = strings.TrimSpace(extractReadableText(c))
				}
			}

			if p.Content != "" || p.Date != "" {
				posts = append(posts, p)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	return posts
}

func formatPostIts(posts []PostIt) string {
	var sb strings.Builder
	for i, p := range posts {
		if i > 0 {
			sb.WriteString("\n---\n\n")
		}
		if p.Date != "" {
			sb.WriteString(fmt.Sprintf("Dato: %s\n", p.Date))
		}
		if p.Author != "" {
			sb.WriteString(fmt.Sprintf("Fra: %s\n", p.Author))
		}
		if p.Date != "" || p.Author != "" {
			sb.WriteString("\n")
		}
		sb.WriteString(p.Content)
		sb.WriteString("\n")
	}
	return sb.String()
}

// --- PDF Helpers ---

func parseNewsletterAttachments(data []byte) []Attachment {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil
	}

	var attachments []Attachment
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" && hasClass(n, "show_vedlegg") {
			href := getAttr(n, "href")
			name := strings.TrimSpace(extractText(n))
			if href != "" {
				attachments = append(attachments, Attachment{Name: name, URL: href})
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	return attachments
}

// resolveMykidURL resolves ref (often a scraped href) against base and refuses
// anything that leaves base's scheme and host, so "//evil.com" cannot turn a
// fetch into SSRF. Redirects are already disabled on the client.
func resolveMykidURL(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("invalid mykid URL: %w", err)
	}
	r, err := url.Parse(ref)
	if err != nil {
		return "", fmt.Errorf("invalid path %q: %w", ref, err)
	}
	if !r.IsAbs() && r.Host == "" && !strings.HasPrefix(r.Path, "/") {
		r.Path = "/" + r.Path
	}
	u := b.ResolveReference(r)
	if u.Scheme != b.Scheme || u.Host != b.Host || u.User != nil {
		return "", fmt.Errorf("refusing off-host mykid URL %q", ref)
	}
	return u.String(), nil
}

func (s *MykidServer) downloadPDF(ctx context.Context, path string) ([]byte, error) {
	return s.do(ctx, "GET", path, nil)
}

func (s *MykidServer) convertPDFToText(ctx context.Context, data []byte, filename string) (string, error) {
	if s.docling != nil {
		return s.docling.ConvertPDFToText(ctx, data, filename)
	}
	return "", fmt.Errorf("DOCLING_URL not configured")
}

// --- Calendar Parser ---

func parseCalendarHTML(data []byte) ([]CalendarDay, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	// Find the weekplan_parents div
	var weekplanDiv *html.Node
	var findWeekplan func(*html.Node)
	findWeekplan = func(n *html.Node) {
		if weekplanDiv != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "weekplan_parents") {
			weekplanDiv = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findWeekplan(c)
		}
	}
	findWeekplan(doc)

	if weekplanDiv == nil {
		return nil, fmt.Errorf("weekplan_parents not found")
	}

	var days []CalendarDay
	var currentDay *CalendarDay

	for c := weekplanDiv.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || c.Data != "div" {
			continue
		}

		if hasClass(c, "weekday") {
			day := parseWeekdayHeader(c)
			days = append(days, day)
			currentDay = &days[len(days)-1]
		}

		if hasClass(c, "linetable_wrapper") && currentDay != nil {
			currentDay.Events = parseEvents(c)
		}
	}

	return days, nil
}

func parseWeekdayHeader(n *html.Node) CalendarDay {
	day := CalendarDay{}

	var findH4 func(*html.Node)
	findH4 = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "h4" {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					text := normalizeWhitespace(c.Data)
					if text != "" {
						day.Date = text
						parts := strings.SplitN(text, " ", 2)
						if len(parts) > 0 {
							day.Name = parts[0]
						}
					}
				}
				if c.Type == html.ElementNode {
					if hasClass(c, "event-absent") {
						day.Absent = true
					}
					if hasClass(c, "event-attendance") {
						day.Attendance = normalizeWhitespace(extractText(c))
					}
				}
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findH4(c)
		}
	}
	findH4(n)

	return day
}

func parseEvents(wrapper *html.Node) []CalendarEvent {
	var events []CalendarEvent

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "td" && hasClass(n, "event") {
			event := CalendarEvent{}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type != html.ElementNode {
					continue
				}
				if hasClass(c, "eventheading") {
					text := normalizeWhitespace(extractText(c))
					if m := timeRe.FindStringSubmatch(text); m != nil {
						event.Time = m[1] + " - " + m[2]
						event.Title = m[3]
					} else {
						event.Title = text
					}
				}
				if hasClass(c, "desc") {
					event.Description = strings.TrimSpace(extractText(c))
				}
			}
			if event.Title != "" {
				events = append(events, event)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(wrapper)

	return events
}

func splitGroups(v string) []string {
	var groups []string
	for _, g := range strings.Split(v, ",") {
		if g = strings.TrimSpace(g); g != "" {
			groups = append(groups, strings.ToUpper(g))
		}
	}
	return groups
}

// filterByGroup removes events belonging to the department's other groups (MYKID_GROUPS).
// E.g., group="Blå" with groups BLÅ,GUL removes events with "GUL" in the title (but not shared events).
func filterByGroup(days []CalendarDay, group string, groups []string) []CalendarDay {
	if group == "" {
		return days
	}
	groupUpper := strings.ToUpper(group)
	var others []string
	for _, g := range groups {
		if g != groupUpper {
			others = append(others, g)
		}
	}

	filtered := make([]CalendarDay, 0, len(days))
	for _, day := range days {
		fd := CalendarDay{
			Name:       day.Name,
			Date:       day.Date,
			Absent:     day.Absent,
			Attendance: day.Attendance,
		}
		for _, e := range day.Events {
			titleUpper := strings.ToUpper(e.Title)
			exclude := false
			for _, other := range others {
				if strings.Contains(titleUpper, other) && !strings.Contains(titleUpper, groupUpper) {
					exclude = true
					break
				}
			}
			if !exclude {
				fd.Events = append(fd.Events, e)
			}
		}
		filtered = append(filtered, fd)
	}
	return filtered
}

func formatCalendar(days []CalendarDay) string {
	var sb strings.Builder
	for _, day := range days {
		sb.WriteString(day.Date)
		if day.Absent {
			sb.WriteString(" (Fri)")
		}
		if day.Attendance != "" {
			sb.WriteString(" [" + day.Attendance + "]")
		}
		sb.WriteString("\n")

		for _, e := range day.Events {
			if e.Time != "" {
				sb.WriteString(fmt.Sprintf("  %s  %s\n", e.Time, e.Title))
			} else {
				sb.WriteString(fmt.Sprintf("  %s\n", e.Title))
			}
			if e.Description != "" {
				for _, line := range strings.Split(e.Description, "\n") {
					line = strings.TrimSpace(line)
					if line != "" {
						sb.WriteString(fmt.Sprintf("    %s\n", line))
					}
				}
			}
		}
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

// --- Newsletter List Parser ---

func parseNewsletterListHTML(data []byte) ([]Newsletter, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	var newsletters []Newsletter

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "li" && hasClass(n, "newslist") {
			nl := Newsletter{}

			var findContent func(*html.Node)
			findContent = func(n *html.Node) {
				if n.Type == html.ElementNode && n.Data == "a" && hasClass(n, "select_news") {
					nl.ID = getAttr(n, "id")
				}
				if n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "title") {
					nl.Title = normalizeWhitespace(extractText(n))
				}
				if n.Type == html.ElementNode && n.Data == "p" && hasClass(n, "date") {
					nl.Date = normalizeWhitespace(extractText(n))
				}
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					findContent(c)
				}
			}
			findContent(n)

			if nl.ID != "" && nl.Title != "" {
				newsletters = append(newsletters, nl)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	return newsletters, nil
}

const defaultNewsletterLimit = 20

// formatNewsletterList expects the source order (newest first); query is a
// case-insensitive title substring filter applied before the limit.
func formatNewsletterList(newsletters []Newsletter, query string, limit int) string {
	if q := strings.ToLower(strings.TrimSpace(query)); q != "" {
		var matched []Newsletter
		for _, nl := range newsletters {
			if strings.Contains(strings.ToLower(nl.Title), q) {
				matched = append(matched, nl)
			}
		}
		newsletters = matched
	}
	total := len(newsletters)
	if limit > 0 && total > limit {
		newsletters = newsletters[:limit]
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Nyhetsbrev (%d av %d, id | dato | tittel):\n", len(newsletters), total))
	for _, nl := range newsletters {
		sb.WriteString(fmt.Sprintf("%s | %s | %s\n", nl.ID, nl.Date, nl.Title))
	}
	if n := total - len(newsletters); n > 0 {
		sb.WriteString(fmt.Sprintf("%d flere – bruk query eller høyere limit\n", n))
	}
	return strings.TrimSpace(sb.String())
}

// --- Kindergarten Info Parser ---

func parseKindergartenHTML(data []byte) (*KindergartenInfo, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	info := &KindergartenInfo{}
	currentSection := ""

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "span" && hasClass(n, "kid_name") {
			info.Name = normalizeWhitespace(extractText(n))
		}
		if n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "memberof") {
			info.Department = normalizeWhitespace(extractText(n))
		}

		// Parse contact table
		if n.Type == html.ElementNode && n.Data == "td" && hasClass(n, "avd_label") {
			currentSection = normalizeWhitespace(extractText(n))
		}
		if n.Type == html.ElementNode && n.Data == "table" && hasClass(n, "card_table") {
			parseContactTable(n, info, &currentSection)
			return
		}

		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	return info, nil
}

func parseContactTable(table *html.Node, info *KindergartenInfo, section *string) {
	var lastContact *Contact

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "tr" {
			cells := collectCells(n)

			// Check for section label
			if len(cells) == 1 && hasClass(cells[0], "avd_label") {
				*section = normalizeWhitespace(extractText(cells[0]))
				return
			}

			// Parse cells pairwise: (label, value), (label, value)
			if len(cells) >= 2 {
				pairs := make(map[string]string)
				for i := 0; i+1 < len(cells); i += 2 {
					label := normalizeWhitespace(extractText(cells[i]))
					value := normalizeWhitespace(extractText(cells[i+1]))
					pairs[label] = value
				}

				// If this row has a role, start a new contact
				for _, role := range []string{"Styrer", "Ped.leder", "Assistent"} {
					if name, ok := pairs[role]; ok && name != "" {
						contact := Contact{Section: *section, Role: role, Name: name}
						if email, ok := pairs["E-post"]; ok {
							contact.Email = email
						}
						info.Contacts = append(info.Contacts, contact)
						lastContact = &info.Contacts[len(info.Contacts)-1]
						return
					}
				}

				// Otherwise, add details to the last contact
				if phone, ok := pairs["Mobil"]; ok && phone != "" && lastContact != nil {
					if lastContact.Phone == "" {
						lastContact.Phone = phone
					}
				}
				if phone, ok := pairs["Telefon"]; ok && phone != "" && lastContact != nil {
					if lastContact.Phone == "" {
						lastContact.Phone = phone
					}
				}
				if web, ok := pairs["Web"]; ok && web != "" && lastContact != nil {
					lastContact.Web = web
				}
				if addr, ok := pairs["Adresse"]; ok && addr != "" {
					info.Address = strings.ReplaceAll(addr, "\n", ", ")
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(table)
}

func collectCells(tr *html.Node) []*html.Node {
	var cells []*html.Node
	for c := tr.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "td" {
			cells = append(cells, c)
		}
	}
	return cells
}

func formatKindergarten(info *KindergartenInfo) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Barnehage: %s\n", info.Name))
	if info.Department != "" {
		sb.WriteString(fmt.Sprintf("Avdeling: %s\n", info.Department))
	}
	if info.Address != "" {
		sb.WriteString(fmt.Sprintf("Adresse: %s\n", info.Address))
	}
	sb.WriteString("\nKontakter:\n")
	for _, c := range info.Contacts {
		header := c.Role
		if c.Section != "" {
			header = c.Section + " — " + c.Role
		}
		sb.WriteString(fmt.Sprintf("  %s: %s\n", header, c.Name))
		if c.Phone != "" {
			sb.WriteString(fmt.Sprintf("    Tlf: %s\n", c.Phone))
		}
		if c.Email != "" {
			sb.WriteString(fmt.Sprintf("    E-post: %s\n", c.Email))
		}
	}
	return strings.TrimSpace(sb.String())
}

// --- Tool Handlers ---

func getStringArg(req mcp.CallToolRequest, key string) (string, bool) {
	v, ok := req.GetArguments()[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok && s != ""
}

func (s *MykidServer) handleWeekPlan(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	week, _ := getStringArg(req, "week")
	group, _ := getStringArg(req, "group")

	if child, ok := getStringArg(req, "child"); ok {
		if g, found := s.childGroups[strings.ToLower(child)]; found {
			group = g
		} else {
			return mcp.NewToolResultError(fmt.Sprintf("Ukjent barn: %q. Konfigurer KIDS_CONFIG.", child)), nil
		}
	}

	path := "/_ajax/calendar/fetch_calendar_week"
	if week == "next" {
		path = "/_ajax/calendar/fetch_calendar_next_week"
	}

	cacheKey := "weekplan:" + path
	data, ok := s.getCachedResponse(cacheKey)
	if !ok {
		var err error
		data, err = s.doPost(path, nil)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke hente ukeplan: %v", err)), nil
		}
		s.setCacheResponse(cacheKey, data, cacheWeekPlan)
	}

	days, err := parseCalendarHTML(data)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke tolke ukeplan: %v", err)), nil
	}

	if len(days) == 0 {
		return mcp.NewToolResultText("Ingen aktiviteter funnet for denne uken."), nil
	}

	days = filterByGroup(days, group, s.groups)

	return mcp.NewToolResultText(formatCalendar(days)), nil
}

func (s *MykidServer) handleDailySummary(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	dateStr, _ := getStringArg(req, "date")
	if dateStr == "" {
		dateStr = time.Now().In(oslo).Format("2006-01-02")
	}

	cacheKey := "daily:" + dateStr
	data, ok := s.getCachedResponse(cacheKey)
	if !ok {
		form := url.Values{
			"date": {dateStr + " 00:00:00"},
		}
		var err error
		data, err = s.doPost("/_ajax/dagenmin/show_myday", form)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke hente daglig oppsummering: %v", err)), nil
		}
		s.setCacheResponse(cacheKey, data, cacheDailySummary)
	}

	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke tolke HTML: %v", err)), nil
	}

	text := strings.TrimSpace(extractReadableText(doc))
	if text == "" {
		return mcp.NewToolResultText(fmt.Sprintf("Ingen oppsummering for %s.", dateStr)), nil
	}

	return mcp.NewToolResultText(fmt.Sprintf("Daglig oppsummering %s:\n\n%s", dateStr, text)), nil
}

func (s *MykidServer) handleNewsletters(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	cacheKey := "newsletter-list"
	data, ok := s.getCachedResponse(cacheKey)
	if !ok {
		form := url.Values{
			"filter[page]":            {"alle"},
			"newsid":                  {""},
			"news_type":               {""},
			"editmode":                {"0"},
			"filter[is_hms]":          {"0"},
			"location":                {"0"},
			"filter[filter_fritekst]": {""},
		}
		var err error
		data, err = s.doPost("/_ajax/nyhetsbrev/list_news_letters", form)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke hente nyhetsbrev: %v", err)), nil
		}
		s.setCacheResponse(cacheKey, data, cacheNewsletterList)
	}

	newsletters, err := parseNewsletterListHTML(data)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke tolke nyhetsbrevliste: %v", err)), nil
	}

	if len(newsletters) == 0 {
		return mcp.NewToolResultText("Ingen nyhetsbrev funnet."), nil
	}

	limit := defaultNewsletterLimit
	if v, ok := req.GetArguments()["limit"].(float64); ok && v > 0 {
		limit = int(v)
	}
	query, _ := getStringArg(req, "query")
	return mcp.NewToolResultText(formatNewsletterList(newsletters, query, limit)), nil
}

func (s *MykidServer) handleNewsletter(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, ok := getStringArg(req, "id")
	if !ok {
		return mcp.NewToolResultError("id er påkrevd (bruk get_newsletters for å finne ID-er)"), nil
	}

	cacheKey := "newsletter:" + id
	data, cached := s.getCachedResponse(cacheKey)
	if !cached {
		form := url.Values{
			"filter[page]":            {"alle"},
			"newsid":                  {id},
			"news_type":               {""},
			"editmode":                {"0"},
			"filter[is_hms]":          {"0"},
			"location":                {"0"},
			"filter[filter_fritekst]": {""},
		}
		var err error
		data, err = s.doPost("/_ajax/nyhetsbrev/hent_news_letter_local", form)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke hente nyhetsbrev: %v", err)), nil
		}
		s.setCacheResponse(cacheKey, data, cacheNewsletter)
	}

	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke tolke HTML: %v", err)), nil
	}

	var sb strings.Builder

	// Extract inline HTML content
	text := strings.TrimSpace(extractReadableText(doc))
	if text != "" {
		sb.WriteString(text)
	}

	// Extract and download PDF attachments
	attachments := parseNewsletterAttachments(data)
	for _, att := range attachments {
		if !strings.HasSuffix(strings.ToLower(att.Name), ".pdf") {
			continue
		}
		pdfData, err := s.downloadPDF(ctx, att.URL)
		if err != nil {
			log.Printf("Failed to download attachment %q: %v", att.Name, err)
			sb.WriteString(fmt.Sprintf("\n\n[Vedlegg: %s — kunne ikke lastes ned]\n", att.Name))
			continue
		}
		pdfText, err := s.convertPDFToText(ctx, pdfData, att.Name)
		if err != nil {
			log.Printf("Failed to parse PDF %q: %v", att.Name, err)
			sb.WriteString(fmt.Sprintf("\n\n[Vedlegg: %s — kunne ikke leses]\n", att.Name))
			continue
		}
		pdfText = strings.TrimSpace(pdfText)
		if pdfText != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(fmt.Sprintf("=== Vedlegg: %s ===\n\n%s", att.Name, pdfText))
		}
	}

	result := strings.TrimSpace(sb.String())
	if result == "" {
		return mcp.NewToolResultText("Nyhetsbrevet er tomt."), nil
	}

	return mcp.NewToolResultText(result), nil
}

func (s *MykidServer) handleMessages(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	cacheKey := "messages"
	data, ok := s.getCachedResponse(cacheKey)
	if !ok {
		var err error
		data, err = s.doPost("/_ajax/kommunikasjon/get_sms_conversation", nil)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke hente meldinger: %v", err)), nil
		}
		s.setCacheResponse(cacheKey, data, cacheMessages)
	}

	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke tolke HTML: %v", err)), nil
	}

	text := strings.TrimSpace(extractReadableText(doc))
	if text == "" {
		return mcp.NewToolResultText("Ingen meldinger funnet."), nil
	}

	months := 6
	if ms, ok := getStringArg(req, "months"); ok {
		if m, err := strconv.Atoi(ms); err == nil && m > 0 {
			months = m
		}
	}
	maxAge := time.Duration(months) * 30 * 24 * time.Hour
	filtered := filterRecentMessages(text, maxAge)
	if filtered == "" {
		return mcp.NewToolResultText(fmt.Sprintf("Ingen meldinger fra de siste %d månedene.", months)), nil
	}

	return mcp.NewToolResultText(fmt.Sprintf("Meldinger (siste %d mnd):\n\n%s", months, filtered)), nil
}

func (s *MykidServer) handleKindergartenInfo(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	cacheKey := "kindergarten"
	data, ok := s.getCachedResponse(cacheKey)
	if !ok {
		var err error
		data, err = s.doPost("/_ajax/kindergarten/barnehage_show", url.Values{})
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke hente barnehageinfo: %v", err)), nil
		}
		s.setCacheResponse(cacheKey, data, cacheKindergarten)
	}

	info, err := parseKindergartenHTML(data)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke tolke barnehageinfo: %v", err)), nil
	}

	return mcp.NewToolResultText(formatKindergarten(info)), nil
}

func (s *MykidServer) handlePosts(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	cacheKey := "posts"
	data, ok := s.getCachedResponse(cacheKey)
	if !ok {
		var err error
		data, err = s.doGet("/foreldre")
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke hente oppslagstavla: %v", err)), nil
		}
		s.setCacheResponse(cacheKey, data, cachePosts)
	}

	posts := parsePostIts(data)
	if len(posts) == 0 {
		return mcp.NewToolResultText("Ingen innlegg på oppslagstavla."), nil
	}

	return mcp.NewToolResultText(fmt.Sprintf("Oppslagstavla (%d innlegg):\n\n%s", len(posts), formatPostIts(posts))), nil
}

var notificationSources = []struct{ key, label, path string }{
	{"wall", "oppslagstavla", "/_ajax/wall/get_unseen_count"},
	{"news", "nyhetsbrev", "/_ajax/nyhetsbrev/get_unseen_news"},
	{"notes", "påminnelser i dag", "/_ajax/kalender/get_today_note_parent"},
}

func (s *MykidServer) handleNotifications(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	cacheKey := "notifications"
	if data, ok := s.getCachedResponse(cacheKey); ok {
		text, _ := formatNotifications(string(data))
		return mcp.NewToolResultText(text), nil
	}

	var parts, failed []string
	for _, src := range notificationSources {
		d, err := s.doPost(src.path, nil)
		if err != nil {
			log.Printf("notifications: %s: %v", src.key, err)
			failed = append(failed, fmt.Sprintf("%s (%v)", src.label, err))
			continue
		}
		parts = append(parts, src.key+":"+strings.TrimSpace(string(d)))
	}
	if len(parts) == 0 {
		return mcp.NewToolResultError("Fikk ikke hentet varsler fra MyKid: " + strings.Join(failed, "; ")), nil
	}

	raw := strings.Join(parts, "|")
	text, ok := formatNotifications(raw)
	for _, f := range failed {
		text += "\n- Fikk ikke hentet " + f + ". Antallet er ukjent, ikke null."
	}
	if ok && len(failed) == 0 {
		s.setCacheResponse(cacheKey, []byte(raw), cacheNotifications)
	}
	return mcp.NewToolResultText(text), nil
}

// formatNotifications renders the raw counts. ok is false when a value could not be parsed;
// that part says so instead of reporting zero.
func formatNotifications(raw string) (string, bool) {
	var sb strings.Builder
	sb.WriteString("Varsler fra barnehagen:\n\n")
	ok := true
	unparsed := func(label string) {
		ok = false
		sb.WriteString(fmt.Sprintf("- %s: fikk ikke tolket svaret fra MyKid. Antallet er ukjent, ikke null.\n", label))
	}

	for _, part := range strings.Split(raw, "|") {
		kv := strings.SplitN(part, ":", 2)
		if len(kv) != 2 {
			continue
		}
		key, val := kv[0], kv[1]

		switch key {
		case "wall":
			n, err := strconv.Atoi(val)
			switch {
			case err != nil:
				unparsed("Oppslagstavla")
			case n > 0:
				sb.WriteString(fmt.Sprintf("- Oppslagstavla: %d uleste innlegg\n", n))
			default:
				sb.WriteString("- Oppslagstavla: ingen uleste\n")
			}
		case "news":
			// MyKid sends numbers; json.Number also accepts the older quoted form.
			var newsMap map[string]json.Number
			newsOK := json.Unmarshal([]byte(val), &newsMap) == nil && newsMap != nil
			total := 0
			for _, v := range newsMap {
				n, err := strconv.Atoi(v.String())
				if err != nil {
					newsOK = false
				}
				total += n
			}
			switch {
			case !newsOK:
				unparsed("Nyhetsbrev")
			case total > 0:
				sb.WriteString(fmt.Sprintf("- Nyhetsbrev: %d uleste\n", total))
			default:
				sb.WriteString("- Nyhetsbrev: ingen uleste\n")
			}
		case "notes":
			n, err := strconv.Atoi(val)
			switch {
			case err != nil:
				unparsed("Påminnelser i dag")
			case n > 0:
				sb.WriteString(fmt.Sprintf("- Påminnelser i dag: %d\n", n))
			default:
				sb.WriteString("- Påminnelser i dag: ingen\n")
			}
		}
	}

	return strings.TrimSpace(sb.String()), ok
}

// --- Watch items (RFC-025, home-zlkp) ---

// watchItem is one MyKid item for the model-free watcher on mediaserver3. The
// watcher keeps the keys it has seen and passes on only new ones; the service
// decides which items need a parent (Action) and the line to send.
type watchItem struct {
	Key    string `json:"key"`
	Source string `json:"source"`
	Action bool   `json:"action"`
	Line   string `json:"line"`
}

const (
	watchWindow  = 31 * 24 * time.Hour
	watchLineMax = 160
)

// Words that mean a parent has to do something: pickup, bring, closed, changed, cancelled, ill,
// earlier or shorter day, deadline, sign-up, payment, trip, parents' meeting.
var actionRe = regexp.MustCompile(`(?i)(^|[^\pL])(hent(e|es|et|ing)?|ta med|husk(e)?|steng(t|te|er|es|ing)|planleggingsdag(en|er)?|endr(ing|inger|et|es|er)|avlys(t|es|ning)|\pL*syk(e|dom)?|tidligere|kortere dag|\pL*frist(en|er)?|påmelding(en|er)?|betal(e|es|t|ing|ingen)|(skogs|fjell|fjære|ski|svømme|bade|sykkel|aking|by)?tur(en|er|ene|dag|dagen)?|foreldremøte(t|r)?)([^\pL]|$)`)

// classify returns whether text needs parent action and the one short line to relay.
func classify(source, text string) (bool, string) {
	body := normalizeWhitespace(text)
	if r := []rune(body); len(r) > watchLineMax {
		body = strings.TrimSpace(string(r[:watchLineMax-1])) + "…"
	}
	return actionRe.MatchString(normalizeWhitespace(text)), "Barnehagen (" + source + "): " + body
}

var safeIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

func shortHash(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:8])
}

// messageItems splits get_sms_conversation text into one item per header block from the last 31 days.
// Text with no header at all is an error: the watcher must not read it as "nothing new".
func messageItems(text string) ([]watchItem, error) {
	filtered := filterRecentMessages(text, watchWindow)
	if strings.HasPrefix(filtered, unknownFormatMark) {
		return nil, fmt.Errorf("ukjent meldingsformat")
	}
	var items []watchItem
	var header string
	var body []string
	flush := func() {
		if header == "" {
			return
		}
		b := strings.TrimSpace(strings.Join(body, "\n"))
		if b == "" {
			return
		}
		action, line := classify("melding", b)
		items = append(items, watchItem{Key: "m:" + shortHash(normalizeWhitespace(header), normalizeWhitespace(b)), Source: "melding", Action: action, Line: line})
	}
	for _, l := range strings.Split(filtered, "\n") {
		t := strings.TrimPrefix(strings.TrimSpace(l), unknownDateMark)
		if msgDateRe.MatchString(t) {
			flush()
			header, body = t, nil
			continue
		}
		body = append(body, l)
	}
	flush()
	return items, nil
}

func postItems(posts []PostIt) []watchItem {
	items := make([]watchItem, 0, len(posts))
	for _, p := range posts {
		content := normalizeWhitespace(p.Content)
		if content == "" {
			continue
		}
		id := p.ID
		if !safeIDRe.MatchString(id) {
			id = "h" + shortHash(id)
		}
		action, line := classify("oppslag", p.Content)
		items = append(items, watchItem{Key: "p:" + id + ":" + shortHash(content), Source: "oppslag", Action: action, Line: line})
	}
	return items
}

// watchMessages turns the get_sms_conversation page into items. An empty page is an
// error: the account has messages, so empty means MyKid answered something else.
func watchMessages(data []byte) ([]watchItem, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("kunne ikke tolke HTML: %v", err)
	}
	text := strings.TrimSpace(extractReadableText(doc))
	if text == "" {
		return nil, fmt.Errorf("tom meldingsside")
	}
	return messageItems(text)
}

// watchPosts turns the /foreldre page into items. No notes is valid only on a logged-in
// parent page (it carries the _csrf_token meta); anything else is an unknown format.
func watchPosts(data []byte) ([]watchItem, error) {
	posts := parsePostIts(data)
	if len(posts) == 0 && !bytes.Contains(data, []byte("_csrf_token")) {
		return nil, fmt.Errorf("ukjent format på oppslagstavla")
	}
	return postItems(posts), nil
}

func (s *MykidServer) handleWatchItems(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	data, ok := s.getCachedResponse("messages")
	if !ok {
		var err error
		if data, err = s.doPost("/_ajax/kommunikasjon/get_sms_conversation", nil); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke hente meldinger: %v", err)), nil
		}
		s.setCacheResponse("messages", data, cacheMessages)
	}
	items, err := watchMessages(data)
	if err != nil {
		return mcp.NewToolResultError("Kunne ikke lese meldinger: " + err.Error()), nil
	}

	page, ok := s.getCachedResponse("posts")
	if !ok {
		if page, err = s.doGet("/foreldre"); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Kunne ikke hente oppslagstavla: %v", err)), nil
		}
		s.setCacheResponse("posts", page, cachePosts)
	}
	posts, err := watchPosts(page)
	if err != nil {
		return mcp.NewToolResultError("Kunne ikke lese oppslagstavla: " + err.Error()), nil
	}
	items = append(items, posts...)
	if items == nil {
		items = []watchItem{}
	}

	out, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(string(out)), nil
}

// --- Main ---

func main() {
	ms, err := NewMykidServer()
	if err != nil {
		log.Fatalf("Configuration error: %v", err)
	}

	if err := ms.ensureSession(); err != nil {
		log.Printf("Warning: initial session setup failed: %v (will retry on first request)", err)
	}

	s := server.NewMCPServer(
		"mykid",
		"1.0.0",
		server.WithToolCapabilities(false),
	)

	s.AddTool(mcp.NewTool("get_week_plan",
		mcp.WithDescription("Hent ukeplanen fra barnehagen. Viser aktiviteter, måltider og turer for hver dag. Inkluderer oppmøtetider og fraværsmarkering. Bruk child-parameter for å filtrere på barn."),
		mcp.WithString("week",
			mcp.Description("'current' (standard) eller 'next' for neste uke"),
			mcp.Enum("current", "next"),
		),
		mcp.WithString("child",
			mcp.Description("Barnets fornavn (f.eks. 'Emma'). Slår opp barnegruppe automatisk via KIDS_CONFIG."),
		),
		mcp.WithString("group",
			mcp.Description("Filtrer på barnegruppe direkte (f.eks. 'Blå'). Bruk child i stedet når mulig."),
		),
	), ms.handleWeekPlan)

	s.AddTool(mcp.NewTool("get_daily_summary",
		mcp.WithDescription("Hent daglig oppsummering fra barnehagen for en gitt dato. Viser hva barnet har gjort den dagen."),
		mcp.WithString("date",
			mcp.Description("Dato i format YYYY-MM-DD. Standard: i dag."),
		),
	), ms.handleDailySummary)

	s.AddTool(mcp.NewTool("get_newsletters",
		mcp.WithDescription("List nyhetsbrev fra barnehagen. Viser tittel, dato og ID for hvert nyhetsbrev. Nyeste først, maks limit (standard 20); query filtrerer på tittel (delstreng, uavhengig av store/små bokstaver) før limit. Bruk ID med get_newsletter for å lese innholdet."),
		mcp.WithNumber("limit",
			mcp.Description("Maks antall nyhetsbrev (standard: 20)."),
		),
		mcp.WithString("query",
			mcp.Description("Kun nyhetsbrev der tittelen inneholder teksten."),
		),
	), ms.handleNewsletters)

	s.AddTool(mcp.NewTool("get_newsletter",
		mcp.WithDescription("Hent et spesifikt nyhetsbrev fra barnehagen. Bruk get_newsletters først for å finne ID."),
		mcp.WithString("id",
			mcp.Required(),
			mcp.Description("Nyhetsbrev-ID fra get_newsletters"),
		),
	), ms.handleNewsletter)

	s.AddTool(mcp.NewTool("get_messages",
		mcp.WithDescription("Hent meldinger (SMS/e-post) mellom foreldre og barnehage. Returnerer kun nylige meldinger (standard: siste 6 måneder). Bruk months-parameter for å justere. MyKid sender hele historikken i ett svar (ingen sider). Meldinger med ukjent dato tas med og merkes «[dato ukjent]»."),
		mcp.WithString("months", mcp.Description("Antall måneder å hente meldinger for (standard: 6)")),
	), ms.handleMessages)

	s.AddTool(mcp.NewTool("get_kindergarten_info",
		mcp.WithDescription("Hent kontaktinformasjon om barnehagen: navn, adresse, styrer, avdelingsleder, telefon og e-post."),
	), ms.handleKindergartenInfo)

	s.AddTool(mcp.NewTool("get_posts",
		mcp.WithDescription("Hent innlegg fra oppslagstavla (Oppslagstavla/foreldre-siden). Viser gule lapper (post-it) med beskjeder fra barnehagen. Leser bare lappene som står på forsiden nå (vanligvis de siste få); eldre lapper som er skjøvet bort, kommer ikke med."),
	), ms.handlePosts)

	s.AddTool(mcp.NewTool("get_notifications",
		mcp.WithDescription("Hent varsler: antall uleste innlegg på oppslagstavla, uleste nyhetsbrev, og påminnelser for i dag."),
	), ms.handleNotifications)

	s.AddTool(mcp.NewTool("get_watch_items",
		mcp.WithDescription("For MyKid-vakta (skript, ikke samtale): meldinger fra de siste 31 dagene og lappene på oppslagstavla som JSON {items:[{key,source,action,line}]}. action=true betyr at en forelder må gjøre noe (henting, ta med, stengt, endring, avlyst, syk). Feiler i stedet for å svare tomt når MyKid ikke svarer."),
	), ms.handleWatchItems)

	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:" + defaultPort
	}

	sseServer := server.NewSSEServer(s,
		server.WithBaseURL(baseURL),
	)

	auth, err := mcpauth.Load(os.Getenv("MCP_CALLERS_DIR"))
	if err != nil {
		log.Fatalf("auth config: %v", err)
	}
	finalHandler := newHandler(auth, sseServer)

	port := defaultPort
	if p := os.Getenv("PORT"); p != "" {
		port = p
	}

	log.Printf("mykid MCP server starting on :%s (auth enabled)", port)

	httpServer := &http.Server{
		Addr:         ":" + port,
		Handler:      finalHandler,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 180 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	if err := httpServer.ListenAndServe(); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
