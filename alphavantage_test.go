package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/grodt-app/grodt/sdk"
	"github.com/grodt-app/grodt/sdk/sdktest"
)

// saturday is when the responses in testdata were recorded: 2026-11-21, the day after the last close in them.
var saturday = time.Date(2026, 11, 21, 18, 0, 0, 0, time.UTC)

// key is the key in the tests; it must never appear in what the plugin returns.
const key = "KEY-IN-FIXTURE"

// fake is Alpha Vantage answering with the files of testdata, by the query of each request: answer gives the file and
// status for a request, and requests are the queries it was sent.
type fake struct {
	answer   func(q map[string][]string) (file string, status int)
	settings map[string]string
	requests []string
	takes    int
	url      string
}

func (f *fake) alphaVantage(t *testing.T) *alphaVantage {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		rapid := strings.ToLower(strings.TrimSpace(f.settings["keySource"])) != "alphavantage"
		if r.URL.Path != "/query" || rapid != (r.Header.Get("X-RapidAPI-Key") == key) ||
			rapid != (r.Header.Get("X-RapidAPI-Host") == "alpha-vantage.p.rapidapi.com") || rapid == (q.Get("apikey") == key) {
			t.Errorf("rapid %v: %s %s, headers %v", rapid, r.URL.Path, r.URL.RawQuery, r.Header)
		}
		q.Del("apikey")
		f.requests = append(f.requests, q.Encode())
		file, status := f.answer(q)
		b := []byte{}
		if file != "" {
			var err error
			if b, err = os.ReadFile("testdata/" + file); err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(file, ".gz") {
				z, err := gzip.NewReader(bytes.NewReader(b))
				if err != nil {
					t.Fatal(err)
				}
				b, _ = io.ReadAll(z)
			}
		}
		w.WriteHeader(status)
		w.Write(b)
	}))
	t.Cleanup(s.Close)
	f.url = s.URL
	return &alphaVantage{s.URL, s.URL, s.Client(), func() time.Time { return saturday }}
}

// call is a call whose limit always allows, counting its takes, with f's settings and the key.
func (f *fake) call() call {
	return call{context.Background(), func() (bool, time.Time, error) {
		f.takes++
		return true, time.Time{}, nil
	}, func(k string) (string, error) {
		if k == "apiKey" {
			return key, nil
		}
		return f.settings[k], nil
	}}
}

// files answers each query of keywords or symbol and outputsize with its file, 200; a SPLITS query by "SPLITS
// <symbol>"; any other with 404.
func files(m map[string]string) func(q map[string][]string) (string, int) {
	return func(q map[string][]string) (string, int) {
		k := strings.Join(append(append(q["keywords"], q["symbol"]...), q["outputsize"]...), " ")
		if len(q["function"]) > 0 && q["function"][0] == "SPLITS" {
			k = "SPLITS " + strings.Join(q["symbol"], " ")
		}
		if file, ok := m[k]; ok {
			return file, 200
		}
		return "", 404
	}
}

func TestSearch(t *testing.T) {
	for _, c := range []struct {
		query, file string
		want        []sdk.Candidate
	}{
		{"tesco", "search-tesco.json", []sdk.Candidate{
			{Symbol: "TSCO", Exchange: "XLON", Currency: "GBP", Name: "Tesco PLC", Code: "TSCO.LON"},
			{Symbol: "TCO2", Exchange: "XFRA", Currency: "EUR", Name: "TESCO PLC ADR/1 LS-05", Code: "TCO2.FRK"},
			{Symbol: "TCO0", Exchange: "XFRA", Currency: "EUR", Name: "TESCO PLC LS-0633333", Code: "TCO0.FRK"},
		}},
		// Not the US listings, nor the mutual funds; the ETF on Toronto; London in pence and in pounds.
		{"BA", "search-ba.json", []sdk.Candidate{
			{Symbol: "BA", Exchange: "XLON", Currency: "GBP", Name: "BAE Systems plc", Code: "BA.LON"},
			{Symbol: "BA69", Exchange: "XLON", Currency: "GBP", Name: "BA69", Code: "BA69.LON"},
			{Symbol: "BA3", Exchange: "XFRA", Currency: "EUR", Name: "Brooks Automation Inc", Code: "BA3.FRK"},
			{Symbol: "BAAA", Exchange: "XTSE", Currency: "CAD", Name: "Brompton Wellington Square AAA CLO ETF", Code: "BAAA.TRT"},
		}},
		{"SAIC", "search-saic.json", []sdk.Candidate{
			{Symbol: "SAICAPI", Exchange: "XBOM", Currency: "INR", Name: "SAI CAPITAL LTD.", Code: "SAICAPI.BSE"},
			{Symbol: "600104", Exchange: "XSHG", Currency: "CNY", Name: "SAIC Motor Corporation Ltd", Code: "600104.SHH"},
		}},
	} {
		f := &fake{answer: files(map[string]string{c.query: c.file})}
		found, err := f.alphaVantage(t).search(f.call(), c.query)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(found, c.want) {
			t.Errorf("%s: found %+v, want %+v", c.query, found, c.want)
		}
		if f.takes != 1 || len(f.requests) != 1 || f.requests[0] != "function=SYMBOL_SEARCH&keywords="+c.query {
			t.Errorf("%s: %d takes, requests %v", c.query, f.takes, f.requests)
		}
	}
}

func TestCode(t *testing.T) {
	f := &fake{answer: files(map[string]string{"TSCO.LON": "search-tesco.json", "BA.LON": "search-ba.json",
		"BAAA.TRT": "search-ba.json", "TCO0.FRK": "search-tesco.json"})}
	a := f.alphaVantage(t)
	for _, c := range []struct {
		i     sdk.Instrument
		code  string
		takes int
	}{
		{sdk.Instrument{Symbol: "TSCO", Exchange: "XLON", Currency: "GBP"}, "TSCO.LON", 1},
		{sdk.Instrument{Symbol: "BA", Exchange: "XLON", Currency: "GBP"}, "BA.LON", 1},
		{sdk.Instrument{Symbol: "BAAA", Exchange: "XTSE", Currency: "CAD"}, "BAAA.TRT", 1},
		{sdk.Instrument{Symbol: "TCO0", Exchange: "XFRA", Currency: "EUR"}, "TCO0.FRK", 1},
		// Another currency is another listing.
		{sdk.Instrument{Symbol: "TSCO", Exchange: "XLON", Currency: "USD"}, "", 1},
		// The search does not find that symbol.
		{sdk.Instrument{Symbol: "TCO9", Exchange: "XFRA", Currency: "EUR"}, "", 1},
		// An exchange not in the table, and the US: not asked.
		{sdk.Instrument{Symbol: "VWCE", Exchange: "XAMS", Currency: "EUR"}, "", 0},
		{sdk.Instrument{Symbol: "BA", Exchange: "XNYS", Currency: "USD"}, "", 0},
	} {
		f.takes = 0
		if c.i.Symbol == "TCO9" {
			f.answer = files(map[string]string{"TCO9.FRK": "search-tesco.json"})
		}
		code, ok, err := a.code(f.call(), c.i)
		if err != nil || code != c.code || ok != (c.code != "") || f.takes != c.takes {
			t.Errorf("%+v: %q, %v, %v after %d takes; want %q after %d", c.i, code, ok, err, f.takes, c.code, c.takes)
		}
	}
}

// prices are the dates and prices of quotes, oldest first, as text: the first two and the last three of more.
func prices(quotes []sdk.Quote) string {
	var s []string
	for _, q := range quotes {
		s = append(s, q.Date+" "+q.Price.String())
	}
	slices.Sort(s)
	if len(s) > 5 {
		s = append(s[:2:2], append([]string{"…"}, s[len(s)-3:]...)...)
	}
	return strings.Join(s, ", ")
}

// splitsText is the splits oldest first as "date new:old", as text.
func splitsText(splits []sdk.Split) string {
	var s []string
	for _, x := range splits {
		s = append(s, fmt.Sprintf("%s %s:%s", x.Date, x.New, x.Old))
	}
	return strings.Join(s, ", ")
}

func TestPrices(t *testing.T) {
	f := &fake{answer: files(map[string]string{"MBG.DEX full": "daily-mbg-dex-full.json.gz", "IBM compact": "daily-ibm-compact.json",
		"TSCO.LON full": "daily-tsco-lon-full.json.gz", "TSCO.LON": "search-tesco.json", "BA69.LON compact": "daily-ibm-compact.json",
		"BA69.LON": "search-ba.json", "SPLITS MBG.DEX": "crafted-splits-empty.json", "SPLITS IBM": "splits-ibm.json",
		"SPLITS TSCO.LON": "crafted-splits-empty.json", "SPLITS BA69.LON": "crafted-splits-empty.json"})}
	a := f.alphaVantage(t)
	for _, c := range []struct {
		code, from string
		want       string
		requests   []string
	}{
		// All of it: full output, then SPLITS.
		{"MBG.DEX", "", "2005-01-03 35.68, 2005-01-04 36.05, …, 2026-11-18 38.96, 2026-11-19 38.265, 2026-11-20 37.62",
			[]string{"function=TIME_SERIES_DAILY&outputsize=full&symbol=MBG.DEX", "function=SPLITS&symbol=MBG.DEX"}},
		// From a day long ago: full output too; the jump before from does not ask SPLITS.
		{"MBG.DEX", "2026-01-01", "2026-01-02 61.93, 2026-01-05 60.44, …, 2026-11-18 38.96, 2026-11-19 38.265, 2026-11-20 37.62",
			[]string{"function=TIME_SERIES_DAILY&outputsize=full&symbol=MBG.DEX"}},
		// From a recent day: compact is enough; the recorded jump before from does not ask SPLITS.
		{"IBM", "2026-11-19", "2026-11-19 223.88, 2026-11-20 224.44",
			[]string{"function=TIME_SERIES_DAILY&outputsize=compact&symbol=IBM"}},
		{"IBM", "2026-11-21", "", []string{"function=TIME_SERIES_DAILY&outputsize=compact&symbol=IBM"}},
		// Pence into pounds, the currency from the search, then SPLITS.
		{"TSCO.LON", "", "2005-01-04 3.180001, 2005-01-05 3.150001, …, 2026-11-18 5.55, 2026-11-19 5.5, 2026-11-20 5.53",
			[]string{"function=TIME_SERIES_DAILY&outputsize=full&symbol=TSCO.LON", "function=SYMBOL_SEARCH&keywords=TSCO.LON", "function=SPLITS&symbol=TSCO.LON"}},
		// A London listing in pounds stays (IBM's closes, standing in); its jump is before from, so no SPLITS.
		{"BA69.LON", "2026-11-20", "2026-11-20 224.44",
			[]string{"function=TIME_SERIES_DAILY&outputsize=compact&symbol=BA69.LON", "function=SYMBOL_SEARCH&keywords=BA69.LON"}},
	} {
		f.requests = nil
		h, err := a.prices(f.call(), c.code, c.from)
		if err != nil || prices(h.Quotes) != c.want || !reflect.DeepEqual(f.requests, c.requests) || h.Splits == nil {
			t.Errorf("%s from %q: %s, %v after %v; want %s after %v", c.code, c.from, prices(h.Quotes), err, f.requests, c.want, c.requests)
		}
	}
	if _, err := a.prices(f.call(), "MBG.DEX", "2026-1-1"); err == nil {
		t.Error("a day that is not YYYY-MM-DD")
	}
}

// TestSplitsRecorded: IBM from "" reports the recorded splits, oldest first, after two requests.
func TestSplitsRecorded(t *testing.T) {
	f := &fake{answer: files(map[string]string{"IBM full": "daily-ibm-compact.json", "SPLITS IBM": "splits-ibm.json"})}
	h, err := f.alphaVantage(t).prices(f.call(), "IBM", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := "1999-05-27 2:1, 2021-11-04 1.046:1"; splitsText(h.Splits) != want {
		t.Errorf("splits %s, want %s", splitsText(h.Splits), want)
	}
	want := []string{"function=TIME_SERIES_DAILY&outputsize=full&symbol=IBM", "function=SPLITS&symbol=IBM"}
	if len(f.requests) != 2 || !reflect.DeepEqual(f.requests, want) || f.takes != 2 {
		t.Errorf("%d takes, requests %v; want %v", f.takes, f.requests, want)
	}
}

// TestDailyWithoutJump: a daily run with no jump asks only for the daily series, and reports an empty split list.
func TestDailyWithoutJump(t *testing.T) {
	f := &fake{answer: files(map[string]string{"IBM compact": "crafted-daily-no-jump.json"})}
	a := f.alphaVantage(t)
	a.now = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	p, core := sdktest.New(t, func(p *sdk.Plugin) { registerWith(p, a) })
	core.Settings = map[string]string{"apiKey": key, "keySource": "rapidapi"}
	h, err := p.History("alphavantage", "IBM", "2026-11-20")
	if err != nil {
		t.Fatal(err)
	}
	if h.Splits == nil || len(*h.Splits) != 0 {
		t.Errorf("splits %v, want an empty list reported", h.Splits)
	}
	if want := "2026-11-20 105"; prices(h.Quotes) != want {
		t.Errorf("quotes %s, want %s", prices(h.Quotes), want)
	}
	if want := []string{"function=TIME_SERIES_DAILY&outputsize=compact&symbol=IBM"}; !reflect.DeepEqual(f.requests, want) {
		t.Errorf("requests %v, want %v", f.requests, want)
	}
}

// TestJumpAsksSplits: a crafted compact series that jumps 10:1 asks SPLITS; from 2024-06-10 the earlier quote is not
// answered, and the split from 2024-06-10 on is reported (the unreadable entries and the earlier split are left out).
func TestJumpAsksSplits(t *testing.T) {
	f := &fake{answer: files(map[string]string{"IBM compact": "crafted-daily-jump-10-for-1.json", "SPLITS IBM": "crafted-splits-10-for-1.json"})}
	a := f.alphaVantage(t)
	a.now = func() time.Time { return time.Date(2024, 6, 11, 12, 0, 0, 0, time.UTC) }
	h, err := a.prices(f.call(), "IBM", "2024-06-10")
	if err != nil {
		t.Fatal(err)
	}
	if want := "2024-06-10 121.79"; prices(h.Quotes) != want {
		t.Errorf("quotes %s, want %s", prices(h.Quotes), want)
	}
	if want := "2024-06-10 10:1"; splitsText(h.Splits) != want {
		t.Errorf("splits %s, want %s", splitsText(h.Splits), want)
	}
	want := []string{"function=TIME_SERIES_DAILY&outputsize=compact&symbol=IBM", "function=SPLITS&symbol=IBM"}
	if !reflect.DeepEqual(f.requests, want) {
		t.Errorf("requests %v, want %v", f.requests, want)
	}
}

// TestJumpThreshold: a jump of exactly 15% asks SPLITS; 14.99% does not.
func TestJumpThreshold(t *testing.T) {
	for _, c := range []struct {
		name, file string
		asks       bool
	}{
		{"exactly 15%", "crafted-daily-jump-15.json", true},
		{"14.99%", "crafted-daily-jump-1499.json", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := map[string]string{"IBM compact": c.file}
			if c.asks {
				m["SPLITS IBM"] = "splits-ibm.json"
			}
			f := &fake{answer: files(m)}
			h, err := f.alphaVantage(t).prices(f.call(), "IBM", "2026-11-20")
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"function=TIME_SERIES_DAILY&outputsize=compact&symbol=IBM"}
			if c.asks {
				want = append(want, "function=SPLITS&symbol=IBM")
			}
			if !reflect.DeepEqual(f.requests, want) {
				t.Errorf("requests %v, want %v", f.requests, want)
			}
			if h.Splits == nil || len(h.Splits) != 0 {
				t.Errorf("splits %v, want an empty list reported", h.Splits)
			}
		})
	}
}

// TestSplitsThrottled: a throttled SPLITS throttles the whole answer.
func TestSplitsThrottled(t *testing.T) {
	f := &fake{answer: func(q map[string][]string) (string, int) {
		if len(q["function"]) > 0 && q["function"][0] == "SPLITS" {
			return "crafted-note-per-minute.json", 200
		}
		return "daily-ibm-compact.json", 200
	}}
	h, err := f.alphaVantage(t).prices(f.call(), "IBM", "")
	if err == nil || !strings.HasPrefix(err.Error(), "Alpha Vantage is throttling requests: ") ||
		!strings.HasSuffix(err.Error(), " (until "+saturday.Add(time.Minute).Format(time.RFC3339)+")") {
		t.Errorf("splits throttled: %v", err)
	}
	if h.Quotes != nil || h.Splits != nil {
		t.Errorf("answered %+v", h)
	}
	if want := []string{"function=TIME_SERIES_DAILY&outputsize=full&symbol=IBM", "function=SPLITS&symbol=IBM"}; !reflect.DeepEqual(f.requests, want) {
		t.Errorf("requests %v, want %v", f.requests, want)
	}
}

// TestSplitsRefused: a SPLITS refused as premium, an Error Message, or no data answers the prices with an empty list;
// any other error is returned.
func TestSplitsRefused(t *testing.T) {
	for _, c := range []struct {
		name, file string
		status     int
		wantErr    bool
	}{
		{"premium", "crafted-information-full-premium.json", 200, false},
		{"error message", "crafted-error-message.json", 200, false},
		{"no data", "crafted-splits-no-data.json", 200, false},
		{"500", "", 500, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fake{answer: func(q map[string][]string) (string, int) {
				if len(q["function"]) > 0 && q["function"][0] == "SPLITS" {
					return c.file, c.status
				}
				return "daily-ibm-compact.json", 200
			}}
			h, err := f.alphaVantage(t).prices(f.call(), "IBM", "")
			if c.wantErr {
				if err == nil || !strings.Contains(err.Error(), "Alpha Vantage answered 500") {
					t.Errorf("error %v, want the 500", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if h.Splits == nil || len(h.Splits) != 0 {
				t.Errorf("splits %v, want an empty list", h.Splits)
			}
			if len(h.Quotes) == 0 {
				t.Error("no prices answered")
			}
		})
	}
}

// TestFullIsPremium: a key without full output gets the last 100 days, asked again as compact.
func TestFullIsPremium(t *testing.T) {
	for _, source := range []string{"alphavantage", "rapidapi"} {
		f := &fake{settings: map[string]string{"keySource": source}, answer: files(map[string]string{
			"IBM full": "crafted-information-full-premium.json", "IBM compact": "daily-ibm-compact.json", "SPLITS IBM": "splits-ibm.json"})}
		h, err := f.alphaVantage(t).prices(f.call(), "IBM", "")
		if want := "2026-07-02 289.52, 2026-07-06 299.52, …, 2026-11-18 228.53, 2026-11-19 223.88, 2026-11-20 224.44"; err != nil ||
			prices(h.Quotes) != want || len(h.Quotes) != 100 || f.takes != 3 {
			t.Errorf("%s: %s, %v, %d quotes after %d takes; want %s", source, prices(h.Quotes), err, len(h.Quotes), f.takes, want)
		}
	}
	f := &fake{answer: files(map[string]string{"IBM full": "crafted-information-full-premium.json",
		"IBM compact": "crafted-information-full-premium.json"})}
	if _, err := f.alphaVantage(t).prices(f.call(), "IBM", ""); err == nil || strings.Contains(err.Error(), "throttl") {
		t.Errorf("compact refused too: %v", err)
	}
}

func TestThrottled(t *testing.T) {
	minute := " (until " + saturday.Add(time.Minute).Format(time.RFC3339) + ")"
	hour := " (until " + saturday.Add(time.Hour).Format(time.RFC3339) + ")"
	for _, c := range []struct {
		file   string
		status int
		until  string
	}{
		{"crafted-note-per-minute.json", 200, minute},
		{"crafted-information-per-day.json", 200, hour},
		{"crafted-rapidapi-message.json", 200, minute},
		{"crafted-rapidapi-message.json", 429, minute},
		{"crafted-rapidapi-quota.json", 429, hour},
	} {
		f := &fake{answer: func(map[string][]string) (string, int) { return c.file, c.status }}
		a := f.alphaVantage(t)
		_, err := a.prices(f.call(), "MBG.DEX", "")
		if err == nil || !strings.HasPrefix(err.Error(), "Alpha Vantage is throttling requests: ") || !strings.HasSuffix(err.Error(), c.until) ||
			strings.Contains(err.Error(), key) {
			t.Errorf("%s %d: history %v", c.file, c.status, err)
		}
		if _, err := a.search(f.call(), "VWCE"); err == nil || !strings.HasSuffix(err.Error(), c.until) {
			t.Errorf("%s %d: search %v", c.file, c.status, err)
		}
		if _, ok, err := a.code(f.call(), sdk.Instrument{Symbol: "VWCE", Exchange: "XETR", Currency: "EUR"}); ok || err == nil {
			t.Errorf("%s %d: code %v, %v", c.file, c.status, ok, err)
		}
	}
	// The key in a note is not repeated.
	f := &fake{answer: func(map[string][]string) (string, int) { return "crafted-information-per-day.json", 200 }}
	if _, err := f.alphaVantage(t).prices(f.call(), "MBG.DEX", ""); err == nil || !strings.Contains(err.Error(), "detected your API key as <key> and") {
		t.Errorf("the key: %v", err)
	}
	// With Retry-After.
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer s.Close()
	a := &alphaVantage{s.URL, s.URL, s.Client(), func() time.Time { return saturday }}
	if _, err := a.prices((&fake{}).call(), "MBG.DEX", ""); err == nil ||
		!strings.HasSuffix(err.Error(), saturday.Add(2*time.Minute).Format(time.RFC3339)+")") {
		t.Errorf("Retry-After: %v", err)
	}
}

// TestRefused: answers that are not throttling are errors, so that the core asks the next provider.
func TestRefused(t *testing.T) {
	for _, c := range []struct {
		file   string
		status int
		want   string
	}{
		{"demo-key.json", 200, "Alpha Vantage refuses the key: The **demo** API key is for demo purposes only."},
		{"crafted-rapidapi-not-subscribed.json", 403, "Alpha Vantage refuses the key (403 Forbidden): You are not subscribed to this API."},
		{"crafted-rapidapi-not-subscribed.json", 200, "Alpha Vantage refuses the key: You are not subscribed to this API."},
		{"crafted-error-message.json", 200, "Alpha Vantage: Invalid API call."},
		{"", 500, "Alpha Vantage answered 500 Internal Server Error: "},
		{"daily-ibm-compact.json", 200, `Alpha Vantage's answer has no "bestMatches"`},
	} {
		f := &fake{answer: func(map[string][]string) (string, int) { return c.file, c.status }}
		_, err := f.alphaVantage(t).search(f.call(), "VWCE")
		if err == nil || !strings.HasPrefix(err.Error(), c.want) || strings.Contains(err.Error(), "throttl") {
			t.Errorf("%s %d: %v", c.file, c.status, err)
		}
	}
}

func TestSettings(t *testing.T) {
	f := &fake{answer: func(map[string][]string) (string, int) { return "", 500 }}
	a := f.alphaVantage(t)
	unset := f.call()
	unset.setting = func(string) (string, error) { return "", nil }
	if _, err := a.search(unset, "VWCE"); err == nil || err.Error() != "Alpha Vantage's API key is not set" {
		t.Errorf("no key: %v", err)
	}
	f.settings = map[string]string{"keySource": "yahoo"}
	if _, err := a.search(f.call(), "VWCE"); err == nil || !strings.Contains(err.Error(), "rapidapi or alphavantage") {
		t.Errorf("keySource yahoo: %v", err)
	}
	if f.takes != 0 || len(f.requests) != 0 {
		t.Errorf("%d takes, sent %v", f.takes, f.requests)
	}
	// Direct: the key in the query, never in an error.
	f.settings = map[string]string{"keySource": " AlphaVantage "}
	f.answer = func(map[string][]string) (string, int) { return "", 404 }
	if _, err := a.search(f.call(), "VWCE"); err == nil || len(f.requests) != 1 {
		t.Errorf("direct: %v, %v", err, f.requests)
	}
	a.direct = "http://127.0.0.1:1"
	if _, err := a.search(f.call(), "VWCE"); err == nil || strings.Contains(err.Error(), key) {
		t.Errorf("unreachable: %v", err)
	}
}

func TestLimitReached(t *testing.T) {
	f := &fake{answer: func(map[string][]string) (string, int) { return "", 500 }}
	a := f.alphaVantage(t)
	retryAt := saturday.Add(42 * time.Second)
	refused := f.call()
	refused.take = func() (bool, time.Time, error) { return false, retryAt, nil }
	want := "Alpha Vantage's request limit is reached (until " + retryAt.Format(time.RFC3339) + ")"
	if _, err := a.prices(refused, "MBG.DEX", ""); err == nil || err.Error() != want {
		t.Errorf("history: %v", err)
	}
	if _, err := a.search(refused, "VWCE"); err == nil || err.Error() != want {
		t.Errorf("search: %v", err)
	}
	if len(f.requests) != 0 {
		t.Errorf("sent %v", f.requests)
	}
}
