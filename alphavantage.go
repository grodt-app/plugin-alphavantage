package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/grodt-app/grodt/sdk"
)

// listing is an exchange as Alpha Vantage names it: the suffix of its symbols, and the region SYMBOL_SEARCH gives.
type listing struct{ suffix, region string }

// exchanges maps a MIC (ISO 10383) to Alpha Vantage's suffix and region for that exchange. A listing on an exchange
// not in it is not found and not served; so are US listings, whose symbols and region do not say the exchange.
var exchanges = map[string]listing{
	"XETR": {".DEX", "XETRA"},           // XETRA; the region from a published answer, not seen live
	"XFRA": {".FRK", "Frankfurt"},       // Frankfurt
	"XLON": {".LON", "United Kingdom"},  // London
	"XTSE": {".TRT", "Toronto"},         // Toronto Stock Exchange
	"XTSX": {".TRV", "Toronto Venture"}, // TSX Venture; the region not seen
	"XBOM": {".BSE", "India/Bombay"},    // BSE, Mumbai
	"XSHG": {".SHH", "Shanghai"},        // Shanghai
	"XSHE": {".SHZ", "Shenzhen"},        // Shenzhen; the region not seen
}

// exchange is the MIC of Alpha Vantage's symbol on its region, and the ticker without the suffix: ok is false when
// the pair is not in exchanges.
func exchange(symbol, region string) (mic, ticker string, ok bool) {
	for mic, l := range exchanges {
		if t, found := strings.CutSuffix(symbol, l.suffix); found && t != "" && region == l.region {
			return mic, t, true
		}
	}
	return "", "", false
}

// mainUnit is Alpha Vantage's currency code c in its main unit, and how many places its prices move left into it:
// London quotes many listings in pence (GBX). ok is false for what is not a currency's code.
func mainUnit(c string) (code string, shift int32, ok bool) {
	if c == "GBX" {
		return "GBP", 2, true
	}
	return c, 0, len(c) == 3 && strings.ToUpper(c) == c
}

// baseURL replaces both hosts when set at link time (-ldflags "-X main.baseURL=http://..."), only to run a build
// against recorded answers (README). No setting can change it.
var baseURL string

const rapidHost = "alpha-vantage.p.rapidapi.com"

// alphaVantage is the client of Alpha Vantage, used directly or through RapidAPI.
type alphaVantage struct {
	direct, rapid string // the hosts' base URLs, replaced in tests
	client        *http.Client
	now           func() time.Time
}

func newAlphaVantage() *alphaVantage {
	a := &alphaVantage{"https://www.alphavantage.co", "https://" + rapidHost, &http.Client{Timeout: 50 * time.Second}, time.Now}
	if baseURL != "" {
		a.direct, a.rapid = baseURL, baseURL
	}
	return a
}

// call is what a request needs of the core's call: its context, a limit token before each request, and the settings.
type call struct {
	context.Context
	take    func() (ok bool, retryAt time.Time, err error)
	setting func(key string) (string, error)
}

// errFullIsPremium is Alpha Vantage's answer that outputsize=full needs a premium key.
var errFullIsPremium = errors.New("Alpha Vantage's full output needs a premium key")

// errRefusedMessage is Alpha Vantage's Error Message answer; errMissingField, a 200 answer with neither the wanted
// field nor a note.
var (
	errRefusedMessage = errors.New("Alpha Vantage")
	errMissingField   = errors.New("Alpha Vantage's answer has no")
)

// get takes a limit token, then asks Alpha Vantage's query with q and decodes its answer, which must have the key
// want. A refused token, a 429 and a 200 that carries a note instead of data are sdk.Throttled; the note that full
// output is premium is errFullIsPremium; one about the key is an error. The key never appears in what it returns.
func (a *alphaVantage) get(c call, q url.Values, want string, out any) error {
	key, err := c.setting("apiKey")
	if err != nil {
		return err
	}
	source, err := c.setting("keySource")
	if err != nil {
		return err
	}
	key, source = strings.TrimSpace(key), strings.ToLower(strings.TrimSpace(source))
	if key == "" {
		return errors.New("Alpha Vantage's API key is not set")
	}
	rapid := source == "" || source == "rapidapi"
	if !rapid && source != "alphavantage" {
		return fmt.Errorf("the setting \"Key from\" is %q: it must be rapidapi or alphavantage", source)
	}
	ok, retryAt, err := c.take()
	if err != nil {
		return err
	}
	if !ok {
		return sdk.Throttled(retryAt, "Alpha Vantage's request limit is reached")
	}
	base := a.rapid
	if !rapid {
		base = a.direct
		q.Set("apikey", key)
	}
	req, err := http.NewRequestWithContext(c, http.MethodGet, base+"/query?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	if rapid {
		req.Header.Set("X-RapidAPI-Key", key)
		req.Header.Set("X-RapidAPI-Host", rapidHost)
	}
	req.Header.Set("User-Agent", "grodt-plugin-alphavantage/1")
	res, err := a.client.Do(req)
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		// Without the URL, which carries a direct key.
		return fmt.Errorf("Alpha Vantage cannot be reached: %w", ue.Err)
	} else if err != nil {
		return err
	}
	defer res.Body.Close()
	hide := strings.NewReplacer(key, "<key>")
	// shortcut: 32 MB is decades of daily bars; a longer answer fails, raise it if one ever does.
	body, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("Alpha Vantage's answer cannot be read: %w", err)
	}
	var fields map[string]json.RawMessage
	jsonErr := json.Unmarshal(body, &fields)
	var note string
	for _, k := range []string{"Note", "Information", "message", "Error Message"} {
		if s := ""; json.Unmarshal(fields[k], &s) == nil && s != "" {
			note = hide.Replace(s)
			break
		}
	}
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		wait := a.wait(note)
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
			wait = time.Duration(s) * time.Second
		}
		return sdk.Throttled(a.now().Add(wait), "Alpha Vantage is throttling requests: "+cut(note))
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return fmt.Errorf("Alpha Vantage refuses the key (%s): %s", res.Status, cut(note))
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("Alpha Vantage answered %s: %s", res.Status, cut(hide.Replace(strings.TrimSpace(string(body)))))
	case jsonErr != nil:
		return fmt.Errorf("Alpha Vantage's answer cannot be read: %w", jsonErr)
	case fields[want] != nil:
		if err := json.Unmarshal(fields[want], out); err != nil {
			return fmt.Errorf("Alpha Vantage's answer cannot be read: %w", err)
		}
		return nil
	case fields["Error Message"] != nil:
		return fmt.Errorf("%w: %s", errRefusedMessage, cut(note))
	case note == "":
		return fmt.Errorf("%w %q", errMissingField, want)
	}
	lower := strings.ToLower(note)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(lower, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("rate limit", "frequency", "per minute", "per second", "per day", "sparingly", "quota"):
	case has("outputsize", "premium feature"):
		return errFullIsPremium
	case has("api key", "apikey", "subscribed"):
		return errors.New("Alpha Vantage refuses the key: " + cut(note))
	}
	return sdk.Throttled(a.now().Add(a.wait(note)), "Alpha Vantage is throttling requests: "+cut(note))
}

// wait is how long to wait after the throttling note: a minute for a limit per minute or second, else an hour.
func (a *alphaVantage) wait(note string) time.Duration {
	if l := strings.ToLower(note); strings.Contains(l, "minute") || strings.Contains(l, "second") {
		return time.Minute
	}
	return time.Hour
}

// cut is s cut to 200 bytes, for a message.
func cut(s string) string {
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

// match is one of SYMBOL_SEARCH's bestMatches.
type match struct {
	Symbol   string `json:"1. symbol"`
	Name     string `json:"2. name"`
	Type     string `json:"3. type"`
	Region   string `json:"4. region"`
	Currency string `json:"8. currency"`
}

// symbolSearch is SYMBOL_SEARCH for keywords: one request.
func (a *alphaVantage) symbolSearch(c call, keywords string) ([]match, error) {
	var found []match
	err := a.get(c, url.Values{"function": {"SYMBOL_SEARCH"}, "keywords": {keywords}}, "bestMatches", &found)
	return found, err
}

// search is SYMBOL_SEARCH for query, each equity or ETF on an exchange of exchanges in a currency: one request.
func (a *alphaVantage) search(c call, query string) ([]sdk.Candidate, error) {
	found, err := a.symbolSearch(c, query)
	if err != nil {
		return nil, err
	}
	var out []sdk.Candidate
	for _, m := range found {
		mic, ticker, ok := exchange(m.Symbol, m.Region)
		currency, _, isCurrency := mainUnit(m.Currency)
		if ok && isCurrency && (m.Type == "Equity" || m.Type == "ETF") {
			out = append(out, sdk.Candidate{Symbol: ticker, Exchange: mic, Currency: currency, Name: m.Name, Code: m.Symbol})
		}
	}
	return out, nil
}

// code is Alpha Vantage's symbol for i, the ticker and the suffix of its exchange, once SYMBOL_SEARCH finds that symbol
// in the exchange's region and the same currency: one request. ok is false when it does not.
func (a *alphaVantage) code(c call, i sdk.Instrument) (string, bool, error) {
	l, ok := exchanges[i.Exchange]
	if !ok {
		return "", false, nil
	}
	code := i.Symbol + l.suffix
	found, err := a.symbolSearch(c, code)
	if err != nil {
		return "", false, err
	}
	for _, m := range found {
		currency, _, _ := mainUnit(m.Currency)
		if m.Symbol == code && m.Region == l.region && currency == i.Currency {
			return code, true, nil
		}
	}
	return "", false, nil
}

// rawSplit is one of SPLITS's data entries.
type rawSplit struct {
	Date   string `json:"effective_date"`
	Factor string `json:"split_factor"`
}

// splits is the splits of code from Alpha Vantage's SPLITS: one request. Entries without a readable day or factor are
// skipped.
func (a *alphaVantage) splits(c call, code string) ([]sdk.Split, error) {
	var raw []rawSplit
	if err := a.get(c, url.Values{"function": {"SPLITS"}, "symbol": {code}}, "data", &raw); err != nil {
		return nil, err
	}
	out := []sdk.Split{}
	for _, r := range raw {
		if _, err := time.Parse(time.DateOnly, r.Date); err != nil {
			continue
		}
		factor, err := decimal.NewFromString(r.Factor)
		if err != nil || !factor.IsPositive() {
			continue
		}
		new, old := sdk.SplitFactor(factor)
		out = append(out, sdk.Split{Date: r.Date, New: new, Old: old})
	}
	return out, nil
}

// waitSecond waits a second, or ends with c's error when it is cancelled.
func waitSecond(c call) error {
	select {
	case <-c.Done():
		return c.Err()
	case <-time.After(time.Second):
		return nil
	}
}

// prices is the daily closes of code from the day from (YYYY-MM-DD, "" for all Alpha Vantage has) and its splits from
// that day on: TIME_SERIES_DAILY with full output, or compact (the last 100 trading days) when from is within the last
// 100 days or the key is not allowed full output. One request; two when full is refused; one more for a London
// listing, for its currency; one more for SPLITS when from is empty or two consecutive closes of the answer differ by
// 15% or more of the earlier and the later day is on or after from (the earlier may be before). SPLITS is asked a
// second after the last request.
func (a *alphaVantage) prices(c call, code, from string) (sdk.PriceHistory, error) {
	if from != "" {
		if _, err := time.Parse(time.DateOnly, from); err != nil {
			return sdk.PriceHistory{}, err
		}
	}
	// 100 trading days span more than 100 days.
	size := "full"
	if from != "" && from >= a.now().AddDate(0, 0, -100).Format(time.DateOnly) {
		size = "compact"
	}
	var series map[string]struct {
		Close string `json:"4. close"`
	}
	q := func(size string) url.Values {
		return url.Values{"function": {"TIME_SERIES_DAILY"}, "symbol": {code}, "outputsize": {size}}
	}
	err := a.get(c, q(size), "Time Series (Daily)", &series)
	if errors.Is(err, errFullIsPremium) {
		// shortcut: each full history asks for full first, one request lost per new equity on a free direct key.
		// A second apart, as a free direct key allows one request a second.
		if err := waitSecond(c); err != nil {
			return sdk.PriceHistory{}, err
		}
		err = a.get(c, q("compact"), "Time Series (Daily)", &series)
	}
	if errors.Is(err, errFullIsPremium) {
		return sdk.PriceHistory{}, fmt.Errorf("Alpha Vantage refuses compact output for %s too", code)
	} else if err != nil {
		return sdk.PriceHistory{}, err
	}
	shift := int32(0)
	if strings.HasSuffix(code, exchanges["XLON"].suffix) {
		if shift, err = a.londonShift(c, code); err != nil {
			return sdk.PriceHistory{}, err
		}
	}
	dates := make([]string, 0, len(series))
	for d := range series {
		dates = append(dates, d)
	}
	slices.Sort(dates)
	// shortcut: a day still trading is kept as its close if Alpha Vantage sends it; the core's prices job runs after
	// the markets close, so this needs market hours only if that changes.
	quotes := []sdk.Quote{}
	jump := false
	previous := decimal.Zero
	for i, d := range dates {
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			return sdk.PriceHistory{}, fmt.Errorf("Alpha Vantage sent the day %q for %s", d, code)
		}
		price, err := decimal.NewFromString(series[d].Close)
		if err != nil {
			return sdk.PriceHistory{}, fmt.Errorf("Alpha Vantage's close of %s on %s is %q: %w", code, d, series[d].Close, err)
		}
		if i > 0 && d >= from && price.Sub(previous).Abs().Mul(decimal.New(100, 0)).GreaterThanOrEqual(previous.Abs().Mul(decimal.New(15, 0))) {
			jump = true
		}
		previous = price
		if d < from {
			continue
		}
		quotes = append(quotes, sdk.Quote{Date: d, Price: price.Shift(-shift)})
	}
	splits := []sdk.Split{}
	if from == "" || jump {
		if err := waitSecond(c); err != nil {
			return sdk.PriceHistory{}, err
		}
		found, err := a.splits(c, code)
		if err != nil {
			if !errors.Is(err, errFullIsPremium) && !errors.Is(err, errRefusedMessage) && !errors.Is(err, errMissingField) {
				return sdk.PriceHistory{}, err
			}
		} else {
			for _, s := range found {
				if s.Date >= from {
					splits = append(splits, s)
				}
			}
			slices.SortFunc(splits, func(a, b sdk.Split) int { return strings.Compare(a.Date, b.Date) })
		}
	}
	return sdk.PriceHistory{Quotes: quotes, Splits: splits}, nil
}

// londonShift is how many places the prices of the London listing code move left into its currency's main unit, from
// SYMBOL_SEARCH's currency: TIME_SERIES_DAILY does not say whether they are in pence.
func (a *alphaVantage) londonShift(c call, code string) (int32, error) {
	found, err := a.symbolSearch(c, code)
	if err != nil {
		return 0, err
	}
	for _, m := range found {
		if _, shift, ok := mainUnit(m.Currency); ok && m.Symbol == code {
			return shift, nil
		}
	}
	return 0, fmt.Errorf("Alpha Vantage's search does not find %s, so its currency is not known", code)
}
