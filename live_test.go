package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/grodt-app/grodt/sdk"
)

// TestLive asks the real Alpha Vantage, with four requests, or five when full output is premium: run by hand with
// ALPHAVANTAGE_KEY (and ALPHAVANTAGE_KEY_SOURCE=alphavantage for a direct key) set (README), never in CI.
func TestLive(t *testing.T) {
	if os.Getenv("ALPHAVANTAGE_KEY") == "" {
		t.Skip("set ALPHAVANTAGE_KEY to ask the real Alpha Vantage")
	}
	settings := map[string]string{"apiKey": os.Getenv("ALPHAVANTAGE_KEY"), "keySource": os.Getenv("ALPHAVANTAGE_KEY_SOURCE")}
	c := call{context.Background(), func() (bool, time.Time, error) { return true, time.Time{}, nil },
		func(k string) (string, error) { return settings[k], nil }}
	a := newAlphaVantage()
	found, err := a.search(c, "VWCE")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("search VWCE: %+v", found)
	want := sdk.Candidate{Symbol: "VWCE", Exchange: "XETR", Currency: "EUR", Code: "VWCE.DEX"}
	ok := false
	for _, f := range found {
		f.Name = ""
		ok = ok || f == want
	}
	if !ok {
		t.Errorf("no %+v", want)
	}
	time.Sleep(15 * time.Second) // within 5 a minute, and a direct free key's 1 a second
	code, ok, err := a.code(c, sdk.Instrument{Symbol: "VWCE", Exchange: "XETR", Currency: "EUR"})
	if err != nil || !ok || code != "VWCE.DEX" {
		t.Fatalf("code: %q, %v, %v", code, ok, err)
	}
	time.Sleep(15 * time.Second)
	// All of it: full output, or the last 100 days when the key is not allowed it, and SPLITS.
	h, err := a.prices(c, code, "")
	if err != nil || len(h.Quotes) < 60 {
		t.Fatalf("prices: %d quotes, %v", len(h.Quotes), err)
	}
	t.Logf("history of %s: %d days, %s; splits: %s", code, len(h.Quotes), prices(h.Quotes), splitsText(h.Splits))
}
