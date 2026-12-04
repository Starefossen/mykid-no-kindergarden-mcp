package main

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		text   string
		action bool
	}{
		{"Husk regntøy og ekstra skift i morgen!", true},
		{"Barnehagen er stengt fredag", true},
		{"Fredag er det planleggingsdag", true},
		{"Endring i hentetider neste uke", true},
		{"Turen i morgen er avlyst", true},
		{"Flere barn er syke på avdelingen", true},
		{"Barna kan hentes fra kl. 15", true},
		{"Ta med matpakke på tur", true},
		{"Vi stenger tidligere på fredag", true},
		{"Det blir kortere dag i morgen", true},
		{"Fristen er mandag", true},
		{"Påmeldingen til juleverksted er åpen", true},
		{"Husk å betale for bildene", true},
		{"Bildene er betalt", true},
		{"Turen går til Fløyen", true},
		{"Velkommen til foreldremøtet", true},
		{"Foreldremøte 12. januar", true},
		{"Vi så en turtle i boka", false},
		{"Turnusen er klar", false},
		{"Husk å ta\nmed   matpakke", true},
		{"Kortere\ndag i morgen", true},
		{"Påmeldingsfrist fredag", true},
		{"Betalingsfrist 1. des", true},
		{"Svarfrist mandag", true},
		{"Vi skal på skogstur", true},
		{"Fredag er turdag", true},
		{"Kan dere hent tidlig", true},
		{"Vi stengte kl 15", true},
		{"Planen endrer seg", true},
		{"Det går omgangssyke", true},
		{"Vi utforsker naturen", false},
		{"Temperaturen er lav", false},
		{"Vi har hatt en fin dag i skogen", false},
		{"Bilder fra uka ligger ute", false},
		{"Sykkeldag på fredag", false},
		{"Huskelappen er hengt opp", false},
		{"Vi har pyntet til jul", false},
	}
	for _, c := range cases {
		got, line := classify("oppslag", c.text)
		if got != c.action {
			t.Errorf("classify(%q) = %v, want %v", c.text, got, c.action)
		}
		if !strings.HasPrefix(line, "Barnehagen (oppslag): ") {
			t.Errorf("line %q lacks prefix", line)
		}
	}
}

func TestClassifyLineCap(t *testing.T) {
	_, line := classify("melding", strings.Repeat("æ", 400))
	body := strings.TrimPrefix(line, "Barnehagen (melding): ")
	if n := len([]rune(body)); n != watchLineMax || !strings.HasSuffix(body, "…") {
		t.Errorf("body runes = %d, want %d ending in …", n, watchLineMax)
	}
}

func msgText(now time.Time) string {
	d := func(t time.Time) string {
		months := []string{"jan", "feb", "mars", "apr", "mai", "juni", "juli", "aug", "sep", "okt", "nov", "des"}
		return fmt.Sprintf("Man %d. %s %d, 10:00", t.Day(), months[t.Month()-1], t.Year())
	}
	return "Meldinger:\n\nSMS: " + d(now.AddDate(0, 0, -1)) + "\n\nHusk ekstra skift.\n\nEpost: " +
		d(now.AddDate(0, 0, -3)) + "\n\nFin dag i dag.\n\nSMS: " + d(now.AddDate(-1, 0, 0)) + "\n\nGammel."
}

func TestMessageItems(t *testing.T) {
	now := time.Now().In(oslo)
	items, err := messageItems(msgText(now))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2 (old one outside window): %+v", len(items), items)
	}
	if !items[0].Action || items[1].Action {
		t.Errorf("actions = %v %v, want true false", items[0].Action, items[1].Action)
	}
	again, _ := messageItems(msgText(now))
	if again[0].Key != items[0].Key || items[0].Key == items[1].Key || !strings.HasPrefix(items[0].Key, "m:") {
		t.Errorf("keys not stable/unique: %s %s %s", items[0].Key, again[0].Key, items[1].Key)
	}
}

func TestMessageItemsUnknownFormatIsError(t *testing.T) {
	if _, err := messageItems("Noe helt annet"); err == nil {
		t.Fatal("want error on text with no message header")
	}
}

func TestPostItems(t *testing.T) {
	a := postItems([]PostIt{{ID: "1", Content: "Husk regntøy"}, {ID: "2", Content: "Fin dag"}})
	b := postItems([]PostIt{{ID: "1", Content: "Husk regntøy og støvler"}})
	if !a[0].Action || a[1].Action {
		t.Errorf("actions wrong: %+v", a)
	}
	if a[0].Key == b[0].Key || !strings.HasPrefix(a[0].Key, "p:1:") {
		t.Errorf("edited post must get a new key: %s %s", a[0].Key, b[0].Key)
	}
}

func TestPostItemsKeys(t *testing.T) {
	a := postItems([]PostIt{{ID: "1", Content: "Husk  regntøy\n"}})
	b := postItems([]PostIt{{ID: "1", Content: "Husk regntøy"}})
	if a[0].Key != b[0].Key {
		t.Errorf("whitespace edit changed key: %s %s", a[0].Key, b[0].Key)
	}
	c := postItems([]PostIt{{ID: "1/../x y", Content: "Hei"}, {ID: "2", Content: "  "}, {ID: "3", Content: "Ok"}})
	if len(c) != 2 {
		t.Fatalf("want empty post skipped, got %d items", len(c))
	}
	if !regexp.MustCompile(`^p:[A-Za-z0-9_-]+:[0-9a-f]+$`).MatchString(c[0].Key) || c[1].Key[:4] != "p:3:" {
		t.Errorf("odd id must be encoded, others kept: %s %s", c[0].Key, c[1].Key)
	}
}

func TestMessageItemsWhitespaceKeyAndEmpty(t *testing.T) {
	now := time.Now().In(oslo)
	a, _ := messageItems(msgText(now))
	b, _ := messageItems(strings.Replace(msgText(now), "Husk ekstra skift.", "Husk  ekstra\nskift.", 1))
	if a[0].Key != b[0].Key {
		t.Errorf("whitespace edit changed message key")
	}
}

func TestWatchPostsUnknownFormat(t *testing.T) {
	if _, err := watchPosts([]byte("<html><body>Logg inn</body></html>")); err == nil {
		t.Error("want error for a wall page with no notes and no session marker")
	}
	if items, err := watchPosts([]byte(`<html><head><meta name="_csrf_token" content="x"></head><body></body></html>`)); err != nil || len(items) != 0 {
		t.Errorf("logged-in page with no notes: got %v %v, want 0 items", items, err)
	}
	if _, err := watchMessages([]byte("<html><body></body></html>")); err == nil {
		t.Error("want error for an empty messages page")
	}
}
